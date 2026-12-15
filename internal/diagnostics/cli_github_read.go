package diagnostics

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/git"
)

// runRepoGitHubList implements `cuan repo prs` and `cuan repo issues`. Both
// read through the saved Cuan GitHub connection (Owner API outside a task
// session, bound task capability inside one); no token flag exists and no
// ambient gh/GITHUB_TOKEN credential is ever used.
func runRepoGitHubList(kind string, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("repo "+kind, flag.ContinueOnError)
	fs.SetOutput(errOut)
	pathFlag := fs.String("path", "", "Target repository directory (default: current working directory)")
	repoFlag := fs.String("repo", "", "GitHub repository as owner/repo (default: origin remote of --path)")
	jsonFlag := fs.Bool("json", false, "Output structured JSON response")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	targetDir := strings.TrimSpace(*pathFlag)
	if targetDir == "" {
		targetDir, _ = os.Getwd()
	}

	ownerName, repoName, resolveErr := resolveGitHubRepoTarget(targetDir, strings.TrimSpace(*repoFlag))
	if resolveErr != nil && !boundTaskSession() {
		if *jsonFlag {
			enc, _ := json.MarshalIndent(map[string]any{"error": resolveErr.Error()}, "", "  ")
			fmt.Fprintln(out, string(enc))
		} else {
			fmt.Fprintf(errOut, "GitHub listing failed: %v\n", resolveErr)
		}
		return 1
	}
	// In a bound task session the server fixes the repository to the task's
	// project, so a local remote that cannot be parsed is not fatal there.

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	client := GetCuanClient()
	var result any
	var listErr error
	if kind == "prs" {
		result, listErr = client.ListGitHubPullRequests(ctx, ownerName, repoName)
	} else {
		result, listErr = client.ListGitHubIssues(ctx, ownerName, repoName)
	}
	if listErr != nil {
		if *jsonFlag {
			enc, _ := json.MarshalIndent(map[string]any{"error": listErr.Error()}, "", "  ")
			fmt.Fprintln(out, string(enc))
		} else {
			fmt.Fprintf(errOut, "GitHub listing failed: %v\n", listErr)
		}
		return 1
	}

	if *jsonFlag {
		enc, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			fmt.Fprintf(errOut, "JSON Marshal Error: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, string(enc))
		return 0
	}

	printGitHubListHuman(out, kind, result)
	return 0
}

type repoGitHubCloseSpec struct {
	subcommand   string
	label        string
	numberDesc   string
	allowComment bool
	execute      func(ctx context.Context, owner, repo string, number int, comment string) (map[string]any, error)
}

func runRepoGitHubClosePR(args []string, out, errOut io.Writer) int {
	return runRepoGitHubClose(repoGitHubCloseSpec{
		subcommand: "close-pr",
		label:      "PR",
		numberDesc: "Open pull request number to close",
		execute: func(ctx context.Context, owner, repo string, number int, _ string) (map[string]any, error) {
			return GetCuanClient().CloseGitHubPullRequest(ctx, owner, repo, number)
		},
	}, args, out, errOut)
}

func runRepoGitHubCloseIssue(args []string, out, errOut io.Writer) int {
	return runRepoGitHubClose(repoGitHubCloseSpec{
		subcommand:   "close-issue",
		label:        "issue",
		numberDesc:   "Open issue number to close",
		allowComment: true,
		execute: func(ctx context.Context, owner, repo string, number int, comment string) (map[string]any, error) {
			return GetCuanClient().CloseGitHubIssue(ctx, owner, repo, number, comment)
		},
	}, args, out, errOut)
}

func runRepoGitHubClose(spec repoGitHubCloseSpec, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("repo "+spec.subcommand, flag.ContinueOnError)
	fs.SetOutput(errOut)
	pathFlag := fs.String("path", "", "Target repository directory (default: current working directory)")
	repoFlag := fs.String("repo", "", "GitHub repository as owner/repo (default: origin remote of --path)")
	numberFlag := fs.Int("number", 0, spec.numberDesc)
	var commentFlag *string
	if spec.allowComment {
		commentFlag = fs.String("comment", "", "Optional closing comment posted before closing")
	}
	jsonFlag := fs.Bool("json", false, "Output structured JSON response")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *numberFlag < 1 {
		fmt.Fprintf(errOut, "cuan repo %s requires --number <number>\n", spec.subcommand)
		return 2
	}
	if err := taskSessionOwnerWriteError(); err != nil {
		fmt.Fprintf(errOut, "Close %s denied: %v\n", spec.label, err)
		return 1
	}
	targetDir := strings.TrimSpace(*pathFlag)
	if targetDir == "" {
		targetDir, _ = os.Getwd()
	}
	ownerName, repoName, resolveErr := resolveGitHubRepoTarget(targetDir, strings.TrimSpace(*repoFlag))
	if resolveErr != nil {
		fmt.Fprintf(errOut, "Close %s failed: %v\n", spec.label, resolveErr)
		return 1
	}

	comment := ""
	if commentFlag != nil {
		comment = *commentFlag
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	res, err := spec.execute(ctx, ownerName, repoName, *numberFlag, comment)
	if err != nil {
		if *jsonFlag {
			enc, _ := json.MarshalIndent(map[string]any{"error": err.Error()}, "", "  ")
			fmt.Fprintln(out, string(enc))
		} else {
			fmt.Fprintf(errOut, "Close %s failed: %v\n", spec.label, err)
		}
		return 1
	}
	if *jsonFlag {
		enc, _ := json.MarshalIndent(res, "", "  ")
		fmt.Fprintln(out, string(enc))
		return 0
	}
	fmt.Fprintf(out, "Closed %s #%d in %s/%s\n", spec.label, *numberFlag, ownerName, repoName)
	return 0
}

// resolveGitHubRepoTarget determines owner/repo from an explicit --repo value
// or the origin remote of the target directory. Host gh configuration and
// environment credentials are never consulted.
func resolveGitHubRepoTarget(targetDir, repoFlag string) (string, string, error) {
	if repoFlag != "" {
		return git.ParseGitHubURL(repoFlag)
	}
	remote, err := exec.Command("git", "-C", targetDir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", "", fmt.Errorf("could not determine the GitHub repository from %s (pass --repo owner/repo)", targetDir)
	}
	raw := strings.TrimSpace(string(remote))
	// Normalise the scp-style SSH form git@github.com:owner/repo(.git) into
	// the owner/repo shorthand the shared URL parser understands.
	if strings.HasPrefix(raw, "git@github.com:") {
		raw = strings.TrimSuffix(strings.TrimPrefix(raw, "git@github.com:"), ".git")
	}
	ownerName, repoName, err := git.ParseGitHubURL(raw)
	if err != nil {
		return "", "", fmt.Errorf("origin remote %q is not a GitHub repository (pass --repo owner/repo)", raw)
	}
	return ownerName, repoName, nil
}

func printGitHubListHuman(out io.Writer, kind string, result any) {
	switch v := result.(type) {
	case *GitHubPullRequestsResult:
		fmt.Fprintf(out, "Open pull requests in %s (%d):\n", v.Repository, v.Count)
		for _, pr := range v.PullRequests {
			labels := ""
			if len(pr.Labels) > 0 {
				labels = fmt.Sprintf(" [%s]", strings.Join(pr.Labels, ", "))
			}
			state := "ready"
			if pr.Draft {
				state = "draft"
			}
			mergeable := "unknown"
			if pr.Mergeable != nil {
				if *pr.Mergeable {
					mergeable = "yes"
				} else {
					mergeable = "no"
				}
			}
			fmt.Fprintf(out, "  #%d%s %s (%s → %s) %s · mergeable: %s · @%s · updated %s\n",
				pr.Number, labels, pr.Title, pr.HeadRef, pr.BaseRef, state, mergeable, pr.Author,
				pr.UpdatedAt.Format("2006-01-02"))
		}
	case *GitHubIssuesResult:
		fmt.Fprintf(out, "Open issues in %s (%d):\n", v.Repository, v.Count)
		now := time.Now()
		for _, issue := range v.Issues {
			labels := ""
			if len(issue.Labels) > 0 {
				labels = fmt.Sprintf(" [%s]", strings.Join(issue.Labels, ", "))
			}
			fmt.Fprintf(out, "  #%d%s %s · @%s · opened %s (%s) · %d comments (updated %s)\n",
				issue.Number, labels, issue.Title, issue.Author, issueAge(issue.CreatedAt, now),
				issue.CreatedAt.Format("2006-01-02"), issue.Comments, issue.UpdatedAt.Format("2006-01-02"))
		}
	}
}

func issueAge(created, now time.Time) string {
	days := int(now.Sub(created).Hours() / 24)
	if days <= 0 {
		return "today"
	}
	if days == 1 {
		return "1d ago"
	}
	return fmt.Sprintf("%dd ago", days)
}

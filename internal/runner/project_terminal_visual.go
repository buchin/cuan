package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/browserruntime"
	gitpkg "github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

// ProjectTerminalVisualEvidence identifies the exact content rendered by the
// verifier. The candidate commit exists only in its disposable checkout.
type ProjectTerminalVisualEvidence struct {
	BaseCommit string                   `json:"base_commit"`
	Tree       string                   `json:"tree_sha"`
	Artifacts  string                   `json:"artifacts_dir"`
	Result     *task.VisualVerification `json:"verification"`
}

// VerifyProjectTerminalVisual uses the runner's fixed visual recipe and receipt
// parser on a private copy. The source terminal checkout is only read.
func VerifyProjectTerminalVisual(ctx context.Context, source string, request task.ProjectTerminalVisualRequest) (*ProjectTerminalVisualEvidence, error) {
	browser := browserruntime.InstalledEnvironment()
	if len(browser) == 0 {
		return nil, errors.New("Cuan's installed browser runtime is unavailable")
	}
	sandbox := "/opt/cuan/runtime/bwrap"
	if _, err := os.Stat(sandbox); err != nil {
		sandbox = "/usr/bin/bwrap"
	}
	if _, err := os.Stat(sandbox); err != nil {
		return nil, errors.New("the visual verifier's isolation runtime is unavailable")
	}
	storage, err := os.MkdirTemp("", "cuan-terminal-visual-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(storage)
	root, baseCommit, sourceCommit, tree, err := prepareProjectTerminalVisualSnapshot(ctx, source, storage, request.Files, request.BaseBranch, request.BaseCommit)
	if err != nil {
		return nil, err
	}
	recipe, err := VisualRecipeAt(root, sourceCommit)
	if err != nil || recipe == nil {
		return nil, errors.New("this snapshot has no valid registered visual verifier")
	}
	if err := prepareInspectionDependencies(ctx, root); err != nil {
		return nil, err
	}
	baseline, err := repositoryFingerprint(ctx, root)
	if err != nil {
		return nil, err
	}
	artifacts, err := os.MkdirTemp("", "cuan-terminal-screenshots-")
	if err != nil {
		return nil, err
	}
	browser["CUAN_UI_CHANGED_FILES"] = strings.Join(request.Files, ",")
	receipt, err := runNativeVisualVerificationWithLauncher(ctx, visualVerificationRequest{
		Root:        root,
		Artifacts:   artifacts,
		Baseline:    baseline,
		Recipe:      recipe,
		Environment: browser,
		Launch: func(ctx context.Context, dir string, env []string, script, output string) verificationResult {
			return runLoopbackVisualVerifier(ctx, sandbox, dir, env, script, output)
		},
	})
	if err != nil {
		tail := nativeVisualFailureTail(artifacts)
		if len(tail) > 5 {
			tail = tail[len(tail)-5:]
		}
		return nil, fmt.Errorf("%w; diagnostic directory: %s\n%s", err, artifacts, strings.Join(tail, "\n"))
	}
	final, err := repositoryFingerprint(ctx, root)
	if err != nil || final != baseline {
		return nil, errors.New("the visual verifier changed its source snapshot")
	}
	if err := requireTerminalVisualCaptures(receipt, request.RequiredCaptures); err != nil {
		return nil, fmt.Errorf("%w; artifact directory: %s", err, artifacts)
	}
	return &ProjectTerminalVisualEvidence{BaseCommit: baseCommit, Tree: tree, Artifacts: artifacts, Result: receipt}, nil
}

func requireTerminalVisualCaptures(receipt *task.VisualVerification, expected []task.TerminalRequiredCapture) error {
	for _, want := range expected {
		found := false
		for _, actual := range receipt.Captures {
			if actual.Path == "native-visual/"+want.Path && actual.Width == want.Width {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("visual fixture did not produce %s at %d px", want.Path, want.Width)
		}
	}
	return nil
}

// prepareProjectTerminalVisualSnapshot seals only the requested differences
// against HEAD. Its temporary Git index, refs and commit are owned by the copy.
func prepareProjectTerminalVisualSnapshot(ctx context.Context, source, storage string, files []string, baseBranch, exactCommit string) (root, base, commit, tree string, err error) {
	var before, baseCommit string
	var observed []byte
	if exactCommit != "" || baseBranch != "" {
		ref := "refs/remotes/origin/" + baseBranch
		if baseBranch == "" || strings.HasPrefix(baseBranch, "-") || !gitpkg.IsCommitHash(exactCommit) {
			return "", "", "", "", errors.New("use the branch and full SHA from fetch_project_branch")
		}
		if _, err := fingerprintGit(ctx, source, "check-ref-format", ref); err != nil {
			return "", "", "", "", errors.New("invalid remote tracking branch")
		}
		observed, err = fingerprintGit(ctx, source, "rev-parse", "--verify", ref+"^{commit}")
		if err != nil || strings.TrimSpace(string(observed)) != exactCommit {
			return "", "", "", "", errors.New("the fetched branch does not match the requested commit; fetch it again")
		}
		baseCommit = exactCommit
	} else {
		before, err = repositoryFingerprint(ctx, source)
		if err != nil {
			return "", "", "", "", err
		}
		observed, err = fingerprintGit(ctx, source, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return "", "", "", "", err
		}
		baseCommit = strings.TrimSpace(string(observed))
	}
	root = filepath.Join(storage, "candidate")
	git := func(dir string, input []byte, args ...string) error {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + storage, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
		cmd.Stdin = bytes.NewReader(input)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("visual snapshot Git %s failed: %w", args[0], err)
		}
		return nil
	}
	sourceURL := (&url.URL{Scheme: "file", Path: source}).String()
	// Fetch the pinned object from the local repository, without consulting a
	// remote URL, including other refs, or switching the source worktree.
	if err := os.Mkdir(root, 0700); err != nil {
		return "", "", "", "", err
	}
	objectFormat := "sha1"
	if len(baseCommit) == 64 {
		objectFormat = "sha256"
	}
	if err := git(root, nil, "init", "--quiet", "--object-format="+objectFormat); err != nil {
		return "", "", "", "", err
	}
	if err := git(root, nil, "fetch", "--quiet", "--depth=1", "--no-tags", "--", sourceURL, baseCommit); err != nil {
		return "", "", "", "", err
	}
	if err := git(root, nil, "checkout", "--quiet", "--detach", baseCommit); err != nil {
		return "", "", "", "", err
	}
	if exactCommit != "" {
		treeBytes, err := fingerprintGit(ctx, root, "rev-parse", "HEAD^{tree}")
		if err != nil {
			return "", "", "", "", err
		}
		return root, baseCommit, baseCommit, strings.TrimSpace(string(treeBytes)), nil
	}
	diffArgs := append([]string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--binary", baseCommit, "--"}, files...)
	patch, err := fingerprintGit(ctx, source, diffArgs...)
	if err != nil {
		return "", "", "", "", err
	}
	if len(patch) > 0 {
		if err := git(root, patch, "apply", "--index", "--binary"); err != nil {
			return "", "", "", "", err
		}
	}
	if err := copyTerminalVisualNewFiles(ctx, source, root, files); err != nil {
		return "", "", "", "", err
	}
	after, err := repositoryFingerprint(ctx, source)
	if err != nil || before != after {
		return "", "", "", "", errors.New("terminal files changed while taking the visual snapshot; request a fresh capture")
	}
	if err := git(root, nil, "-c", "user.name=Cuan Visual Verifier", "-c", "user.email=visual-verifier@cuan.invalid", "commit", "--quiet", "--allow-empty", "-m", "Private visual verification snapshot"); err != nil {
		return "", "", "", "", err
	}
	sourceCommit, err := fingerprintGit(ctx, root, "rev-parse", "HEAD")
	if err != nil {
		return "", "", "", "", err
	}
	treeBytes, err := fingerprintGit(ctx, root, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", "", "", "", err
	}
	return root, baseCommit, strings.TrimSpace(string(sourceCommit)), strings.TrimSpace(string(treeBytes)), nil
}

func copyTerminalVisualNewFiles(ctx context.Context, source, snapshot string, files []string) error {
	args := append([]string{"--literal-pathspecs", "ls-files", "--others", "--exclude-standard", "-z", "--"}, files...)
	raw, err := fingerprintGit(ctx, source, args...)
	if err != nil {
		return err
	}
	from, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := os.OpenRoot(snapshot)
	if err != nil {
		return err
	}
	defer to.Close()
	var total int64
	for _, name := range strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00") {
		if name == "" {
			continue
		}
		info, err := from.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 || total+info.Size() > 8<<20 {
			return errors.New("new visual snapshot files must be regular files within the size limit")
		}
		total += info.Size()
		data, err := from.ReadFile(name)
		if err != nil || int64(len(data)) != info.Size() {
			return errors.New("new snapshot file could not be read consistently")
		}
		dir := "."
		for _, part := range strings.Split(filepath.Dir(name), string(filepath.Separator)) {
			dir = filepath.Join(dir, part)
			entry, err := to.Lstat(dir)
			switch {
			case os.IsNotExist(err):
				if err := to.Mkdir(dir, 0700); err != nil {
					return err
				}
			case err != nil || !entry.IsDir():
				return errors.New("visual snapshot file has a non-directory parent")
			}
		}
		output, err := to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()&0755)
		if err != nil {
			return err
		}
		_, writeErr := output.Write(data)
		if err := errors.Join(writeErr, output.Close()); err != nil {
			return err
		}
		if _, err := fingerprintGit(ctx, snapshot, "--literal-pathspecs", "add", "--", name); err != nil {
			return err
		}
	}
	return nil
}

func runLoopbackVisualVerifier(ctx context.Context, sandbox, root string, env []string, script, output string) verificationResult {
	args := []string{"--die-with-parent", "--new-session", "--unshare-all", "--cap-drop", "ALL", "--clearenv", "--proc", "/proc", "--remount-ro", "/proc", "--dev", "/dev", "--tmpfs", "/tmp"}
	for _, path := range []string{"/usr", "/bin", "/lib", "/lib64", "/etc/fonts", "/etc/ld.so.cache"} {
		if _, err := os.Stat(path); err == nil {
			args = append(args, "--ro-bind", path, path)
		}
	}
	// The candidate is disposable. Allow the recipe to write ignored build
	// output while protecting its index and checking its source after capture.
	args = append(args, "--bind", root, "/candidate", "--ro-bind", filepath.Join(root, ".git"), "/candidate/.git",
		"--bind", output, "/captures", "--dir", "/tmp/visual-home",
		"--setenv", "HOME", "/tmp/visual-home", "--setenv", "PATH", "/usr/local/bin:/usr/bin:/bin", "--setenv", "CI", "1", "--setenv", "NO_COLOR", "1")
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "CUAN_BROWSER_MODULE", "PLAYWRIGHT_BROWSERS_PATH":
			args = append(args, "--ro-bind", value, value, "--setenv", key, value)
		case "CUAN_UI_CHANGED_FILES":
			args = append(args, "--setenv", key, value)
		}
	}
	args = append(args, "--chdir", "/candidate", "--", filepath.Join("/candidate", filepath.Base(filepath.Dir(script)), filepath.Base(script)), "/captures")
	return runProjectVerifierCommandEnvironment(ctx, root, []string{"PATH=/usr/bin:/bin"}, sandbox, args...)
}

func RunProjectTerminalVisualWorker(input io.Reader, out, errOut io.Writer) int {
	var request task.ProjectTerminalVisualRequest
	raw, err := io.ReadAll(io.LimitReader(input, (64<<10)+1))
	if err != nil || len(raw) > 64<<10 {
		fmt.Fprintln(errOut, "invalid visual snapshot request")
		return 2
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		// A persistent MCP process from the previous release still sends
		// only filenames until its terminal is reattached.
		err = json.Unmarshal(trimmed, &request.Files)
	} else {
		decoder := json.NewDecoder(bytes.NewReader(trimmed))
		decoder.DisallowUnknownFields()
		err = decoder.Decode(&request)
		if err == nil && decoder.Decode(new(any)) != io.EOF {
			err = errors.New("trailing visual snapshot input")
		}
	}
	if err != nil || len(request.Files) == 0 || len(request.Files) > 80 || len(request.RequiredCaptures) > 8 {
		fmt.Fprintln(errOut, "invalid visual snapshot paths")
		return 2
	}
	for _, path := range request.Files {
		if path == "." || !filepath.IsLocal(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\r\n,\x00") {
			fmt.Fprintln(errOut, "invalid visual snapshot path")
			return 2
		}
		for _, element := range strings.Split(path, string(filepath.Separator)) {
			if strings.EqualFold(element, ".git") {
				fmt.Fprintln(errOut, "visual snapshot paths cannot include Git metadata")
				return 2
			}
		}
	}
	for _, capture := range request.RequiredCaptures {
		if !filepath.IsLocal(capture.Path) || filepath.ToSlash(filepath.Clean(capture.Path)) != capture.Path || filepath.Ext(capture.Path) != ".png" || capture.Width <= 0 || capture.Width > 4096 {
			fmt.Fprintln(errOut, "invalid required screenshot path or width")
			return 2
		}
	}
	source, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(errOut, "visual source directory unavailable")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	result, err := VerifyProjectTerminalVisual(ctx, source, request)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		fmt.Fprintln(errOut, "could not deliver visual verification receipt")
		return 1
	}
	return 0
}

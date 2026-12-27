package server

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/executionpolicy"
)

// storeBrainHandoff parks one assembled handoff summary for the next spawn
// of the given terminal session key. Only one summary is kept per session:
// a newer switch supersedes an unconsumed older one.
func (s *Server) storeBrainHandoff(sessionKey, summary string) {
	if s == nil || strings.TrimSpace(sessionKey) == "" || strings.TrimSpace(summary) == "" {
		return
	}
	s.brainHandoffs.Store(sessionKey, summary)
}

// peekBrainHandoff returns the pending summary without consuming it (the
// explicit launch path clears it only after a successful spawn).
func (s *Server) peekBrainHandoff(sessionKey string) string {
	if s == nil {
		return ""
	}
	if v, ok := s.brainHandoffs.Load(sessionKey); ok {
		summary, _ := v.(string)
		return summary
	}
	return ""
}

// takeBrainHandoff consumes the pending summary (attach-spawned worker path).
func (s *Server) takeBrainHandoff(sessionKey string) string {
	if s == nil {
		return ""
	}
	if v, ok := s.brainHandoffs.LoadAndDelete(sessionKey); ok {
		summary, _ := v.(string)
		return summary
	}
	return ""
}

func (s *Server) clearBrainHandoff(sessionKey string) {
	if s != nil {
		s.brainHandoffs.Delete(sessionKey)
	}
}

type brainHandoffInputs struct {
	previousLabel     string
	previousModel     string
	taskTitle         string
	taskInstructions  string
	branch            string
	gitStatusLines    []string
	recentCommits     string
	sessionLogExcerpt string
}

// buildBrainHandoffSummaryText renders the server-assembled handoff prompt.
// Everything in it is material the server already holds (retained attempt
// log tail, git status, task instructions) — never a summary requested from
// the outgoing brain, which at 1% quota may be unable to answer.
func buildBrainHandoffSummaryText(in brainHandoffInputs) string {
	var b strings.Builder
	b.WriteString("[Handoff sesi terminal Cuan]\n")
	b.WriteString("Kamu menggantikan brain sebelumnya")
	if in.previousLabel != "" || in.previousModel != "" {
		b.WriteString(" (" + strings.Join(nonEmptyStrings(in.previousLabel, in.previousModel), " · ") + ")")
	}
	b.WriteString(" pada terminal ini. Workdir dan branch tidak berubah; semua pekerjaan di disk — termasuk perubahan yang belum commit — utuh seperti yang ditinggalkan brain sebelumnya.\n")
	b.WriteString("Lanjutkan pekerjaan dari ringkasan berikut. Verifikasi kondisi disk sendiri (git status, file terkait) sebelum mengubah apa pun, dan jangan ulangi pekerjaan yang sudah tercatat selesai.\n")
	if strings.TrimSpace(in.taskTitle) != "" || strings.TrimSpace(in.taskInstructions) != "" {
		b.WriteString("\n## Task yang sedang dikerjakan\n")
		if strings.TrimSpace(in.taskTitle) != "" {
			b.WriteString(strings.TrimSpace(in.taskTitle) + "\n")
		}
		if strings.TrimSpace(in.taskInstructions) != "" {
			b.WriteString(truncateRunesHead(strings.TrimSpace(in.taskInstructions), 600) + "\n")
		}
	}
	b.WriteString("\n## Kondisi workspace (git)\n")
	if strings.TrimSpace(in.branch) != "" {
		b.WriteString("Branch: " + strings.TrimSpace(in.branch) + "\n")
	}
	if strings.TrimSpace(in.recentCommits) != "" {
		b.WriteString("Commit terakhir:\n" + strings.TrimSpace(in.recentCommits) + "\n")
	}
	if len(in.gitStatusLines) == 0 {
		b.WriteString("Status: bersih (tidak ada perubahan belum commit).\n")
	} else {
		b.WriteString("Perubahan belum commit:\n")
		for _, line := range in.gitStatusLines {
			b.WriteString(line + "\n")
		}
	}
	if strings.TrimSpace(in.sessionLogExcerpt) != "" {
		b.WriteString("\n## Jejak sesi terakhir (log attempt, sudah teredaksi)\n")
		b.WriteString(strings.TrimSpace(in.sessionLogExcerpt) + "\n")
	}
	b.WriteString("\nCatatan: ringkasan ini dirakit otomatis Cuan dari log terminal + status git, bukan ingatan penuh sesi sebelumnya — nuansa percakapan bisa hilang di tengah jalan.\n")
	return b.String()
}

func nonEmptyStrings(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}

func truncateRunesHead(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func truncateRunesTail(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return "…" + string(r[len(r)-max:])
}

// buildBrainHandoffSummary gathers the outgoing session's material: the
// retained attempt log tail and live git context of the SAME workdir the
// replacement brain will open in. Degrades to context-only when no attempt
// log exists (attach-spawned worker sessions never create one).
func (s *Server) buildBrainHandoffSummary(ctx context.Context, projID, taskID, workDir string, previous *projectTerminalBrainInfo) string {
	in := brainHandoffInputs{}
	if previous != nil {
		in.previousLabel = previous.AccountLabel
		in.previousModel = previous.ModelID
	}

	attemptID := ""
	if taskID != "" && s.terminalManager != nil {
		if hist := s.terminalManager.GetTaskHistory(taskID); len(hist) > 0 {
			attemptID = hist[len(hist)-1].AttemptID
		}
	}
	if taskID != "" && s.taskSvc != nil {
		if detail, err := s.taskSvc.GetTaskDetail(ctx, taskID); err == nil && detail != nil {
			in.taskTitle = detail.Title
			in.taskInstructions = executionpolicy.NormalizeManagedInstructions(detail.Instructions)
			if attemptID == "" && detail.LatestAttempt != nil {
				attemptID = detail.LatestAttempt.ID
			}
		}
	}
	if attemptID != "" && s.taskSvc != nil {
		if logs, err := s.taskSvc.GetAttemptLogs(ctx, attemptID, 0, 1000); err == nil {
			lines := make([]string, 0, len(logs))
			for _, rec := range logs {
				if rec == nil {
					continue
				}
				if line := strings.TrimSpace(rec.Line); line != "" {
					lines = append(lines, line)
				}
			}
			if len(lines) > 60 {
				lines = lines[len(lines)-60:]
			}
			in.sessionLogExcerpt = truncateRunesTail(strings.Join(lines, "\n"), 3500)
		}
	}
	if strings.TrimSpace(workDir) != "" {
		in.branch = runGitText(ctx, workDir, "branch", "--show-current")
		in.recentCommits = runGitText(ctx, workDir, "log", "--oneline", "-3")
		status := runGitText(ctx, workDir, "status", "--porcelain")
		if status != "" {
			lines := strings.Split(status, "\n")
			if len(lines) > 40 {
				in.gitStatusLines = append(lines[:40], fmt.Sprintf("… dan %d file lain", len(lines)-40))
			} else {
				in.gitStatusLines = lines
			}
		}
	}
	return buildBrainHandoffSummaryText(in)
}

func runGitText(ctx context.Context, workDir string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", workDir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/buchin/cuan/internal/agent"
)

type inboxCLIInvocationRequest struct {
	NormHarness       string
	System            string
	AttachmentPaths   []string
	SnapshotReview    bool
	AnalysisRecovery  bool
	FormatRepair      bool
	ReconcileRetry    bool
	PostDone          bool
	Coordinator       bool
	DirectCoordinator bool
	AnswerOnly        bool
	CodexSnapshotTurn bool
	ChatSession       string
	Workspace         string
	SelectedModel     string
}

type inboxCLIInvocation struct {
	Binary   string
	Args     []string
	AgyStdin string
	System   string
	Path     string
	Err      error
	Cleanup  func()
}

func (s *Server) buildInboxCLIInvocation(ctx context.Context, req inboxCLIInvocationRequest) inboxCLIInvocation {
	normHarness := req.NormHarness
	system := req.System
	attachmentPaths := req.AttachmentPaths
	snapshotReview := req.SnapshotReview
	analysisRecovery := req.AnalysisRecovery
	formatRepair := req.FormatRepair
	reconcileRetry := req.ReconcileRetry
	postDone := req.PostDone
	coordinator := req.Coordinator
	directCoordinator := req.DirectCoordinator
	answerOnly := req.AnswerOnly
	codexSnapshotTurn := req.CodexSnapshotTurn
	chatSession := req.ChatSession
	workspace := req.Workspace
	selectedModel := req.SelectedModel
	cleanup := func() {}

	binary := "agy"
	var args []string
	var agyStdin string
	const agyMaxArgPromptBytes = 100 * 1024
	// Attachments are evidence, not prose. Name each file so a harness with a
	// file tool can read it; the harness-specific flags below grant access.
	if len(attachmentPaths) > 0 {
		system += "\n\nDelivered attachment files (read-only evidence; never modify them):\n" + strings.Join(attachmentPaths, "\n")
	}
	// The CommandCode CLI has no --json-schema flag, so the transport contract
	// only exists when it is written into the prompt. Without it the model
	// guesses field names and every review/repair reply is rejected as an
	// invalid envelope even though the model answered.
	if normHarness == "commandcode" {
		appendSchema := func(schema string) {
			if !strings.Contains(system, schema) {
				system += "\n\nReturn exactly one JSON object matching this JSON schema:\n" + schema
			}
		}
		switch {
		case snapshotReview:
			appendSchema(inboxReviewEvaluationSchema)
		case analysisRecovery:
			schema := inboxDeniedToolRecoverySchema
			if formatRepair {
				schema = inboxAnalysisRecoverySchema
			}
			appendSchema(schema)
		case reconcileRetry:
			appendSchema(inboxRetryReconcileTransportSchema)
		case postDone:
			appendSchema(inboxPostDoneSchema)
		case coordinator && formatRepair:
			appendSchema(inboxCoordinatorSchema)
		case coordinator && !formatRepair && !snapshotReview:
			system += "\n\nFinal output contract: return ONLY a single raw JSON object with exact keys \"reply\", \"topic_title\", and \"action\" (no markdown code fence, no prose before or after)."
		}
	}
	switch normHarness {
	case "claude":
		binary = "claude"
		allowedClaudeTools := "Read,Glob,Grep"
		if chatSession != "" {
			allowedClaudeTools = "Read,Glob,Grep,mcp__cuan-owner-inbox__*"
		}
		if len(system) > agyMaxArgPromptBytes {
			args = []string{"-p", "--permission-mode", "plan", "--allowedTools", allowedClaudeTools, "--tools", "Read,Glob,Grep", "--output-format", "text"}
			agyStdin = system
		} else {
			args = []string{"-p", "--permission-mode", "plan", "--allowedTools", allowedClaudeTools, "--tools", "Read,Glob,Grep", "--output-format", "text", system}
		}
	case "codex":
		binary = "codex"
		args = []string{"exec", "--ignore-user-config", "--ephemeral", "--sandbox", "read-only", "--skip-git-repo-check", "-c", `approval_policy="never"`}
		args = append(args, agent.CodexFileAuthArgs()...)
		args = append(args, agent.CodexModelArgs(selectedModel)...)
		if codexSnapshotTurn {
			args = append(args, "-c", "features.shell_tool=false", "-c", "features.view_image=false", "-c", "features.apps=false", "-c", `web_search="disabled"`)
			if snapshotReview && len(attachmentPaths) > 0 {
				system += "\nThe delivered images are attached directly to this Codex turn. Evaluate those inputs without opening local files. If an expected image is missing, report that gap."
			}
		}
		agyStdin = system
	case "", "agy", "antigravity":
		timeout := "900s"
		if v := os.Getenv("INBOX_CLI_TIMEOUT"); v != "" {
			timeout = v
		}
		if directCoordinator || snapshotReview {
			timeout = strconv.FormatFloat(inboxToolFreeBudget(ctx).Seconds(), 'f', -1, 64) + "s"
		}
		if formatRepair {
			// Let the native formatter stop cleanly before the outer 45s cap.
			timeout = "40s"
		}
		promptArg := []string{"-p", system}
		if len(system) > agyMaxArgPromptBytes {
			// Linux MAX_ARG_STRLEN caps any single argv string at 128 KiB (E2BIG).
			// Stream oversized prompts via stdin using stream-json input format.
			if encoded, err := json.Marshal(map[string]any{
				"event":   "user",
				"message": map[string]string{"content": system},
			}); err == nil {
				agyStdin = string(encoded) + "\n"
				promptArg = []string{"-p=", "--input-format", "stream-json"}
			}
		}
		args = append(append([]string{}, promptArg...), "--print-timeout", timeout, "--sandbox", "--disable-slash-commands", "--output-format", "stream-json")
		if workspace != "" && !directCoordinator && !formatRepair && !snapshotReview {
			args = append(args, "--add-dir", workspace)
		}
		if answerOnly {
			args = append(append([]string{}, promptArg...), "--print-timeout", "45s", "--sandbox", "--disable-slash-commands", "--output-format", "stream-json")
		}
		if snapshotReview {
			args = append(args, "--json-schema", inboxReviewEvaluationSchema)
		} else if analysisRecovery {
			schema := inboxDeniedToolRecoverySchema
			if formatRepair {
				schema = inboxAnalysisRecoverySchema
			}
			args = append(args, "--json-schema", schema)
		} else if reconcileRetry {
			args = append(args, "--json-schema", inboxRetryReconcileTransportSchema)
		} else if postDone && !analysisRecovery {
			args = append(args, "--json-schema", inboxPostDoneSchema)
		} else if coordinator && formatRepair {
			args = append(args, "--json-schema", inboxCoordinatorSchema)
		}
		// Never pin a model here. A pinned id is a promise about a catalog this
		// build cannot see: the id that used to be hardcoded was later dropped by
		// the installed CLI, so every such turn died with "invalid model selection"
		// before inference ran. An empty --model (Auto) is the only choice that
		// survives a release, and the provider's own default is what runs.
		if model, _ := ctx.Value(inboxModelKey{}).(string); agent.IsTextModel(model) {
			args = append(args, "--model", model)
		}
	case "commandcode":
		binary = "commandcode"
		if len(system) > agyMaxArgPromptBytes {
			args = []string{"-p", "--output-format", "text", "--permission-mode", "plan", "--trust", "--no-session"}
			agyStdin = system
		} else {
			args = []string{"-p", system, "--output-format", "text", "--permission-mode", "plan", "--trust", "--no-session"}
		}
		if chatSession != "" {
			args = append(args, "--tools-all")
		}
		if model, _ := ctx.Value(inboxModelKey{}).(string); model != "" && model != "commandcode-default" && model != "default" {
			args = append(args, "-m", model)
		}
	case "grok":
		binary = "grok"
		args = []string{"--prompt", system}
		if model, _ := ctx.Value(inboxModelKey{}).(string); model != "" && model != "default" {
			args = append(args, "-m", model)
		}
	case "opencode":
		// OpenCode v2 takes the message as an argument to `run` and rejects
		// --model/--add-dir (verified on v1.19.6 and v2.4.3). The brain's model
		// and endpoint come from its profile via OPENCODE_CONFIG, not argv.
		// --standalone keeps every turn on a private server: inbox turns run
		// in parallel against one brain HOME, and the shared background
		// service they otherwise attach to fails its port-ensure race as a
		// dead provider turn ("Is port N in use?").
		binary = "opencode"
		if len(system) > agyMaxArgPromptBytes {
			if promptFile, pfErr := os.CreateTemp("", "cuan-opencode-prompt-*.txt"); pfErr == nil {
				_, writeErr := promptFile.WriteString(system)
				_ = promptFile.Close()
				if writeErr == nil {
					promptPath := promptFile.Name()
					prevCleanup := cleanup
					cleanup = func() {
						_ = os.Remove(promptPath)
						prevCleanup()
					}
					args = []string{"run", "--standalone", "--file", promptPath, "Read and follow all instructions and context in the attached prompt file completely."}
				} else {
					_ = os.Remove(promptFile.Name())
					args = []string{"run", "--standalone", system}
				}
			} else {
				args = []string{"run", "--standalone", system}
			}
		} else {
			args = []string{"run", "--standalone", system}
		}
	default:
		binary = normHarness
	}
	if (snapshotReview || directCoordinator) && len(attachmentPaths) > 0 && binary == "claude" {
		args = []string{"-p", "--tools", "Read", "--allowedTools", "Read", "--output-format", "text", system}
	} else if (answerOnly || snapshotReview || directCoordinator || formatRepair) && binary == "claude" {
		args = []string{"-p", "--tools", "", "--output-format", "text", system}
	}
	addedAttachmentDirs := map[string]bool{}
	for _, file := range attachmentPaths {
		if binary == "codex" {
			ext := strings.ToLower(filepath.Ext(file))
			if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" || ext == ".webp" {
				args = append(args, "--image", file)
			}
		} else if !formatRepair && (binary == "claude" || binary == "agy" || binary == "commandcode") {
			// Only these CLIs accept --add-dir. Expose each attachment's
			// directory (never the project workspace) so a sandboxed CLI can
			// inspect user attachments; a CLI without the flag exits on it.
			dir := filepath.Dir(file)
			if !addedAttachmentDirs[dir] {
				addedAttachmentDirs[dir] = true
				args = append(args, "--add-dir", dir)
			}
		}
	}
	var path string
	var err error
	if binary == agent.HarnessCodex {
		path = agent.ResolveHarnessExecutable(binary)
	} else {
		path, err = exec.LookPath(binary)
	}
	if err != nil {
		if binary == "agy" {
			for _, candidate := range []string{
				"/home/dev/.local/bin/agy",
				"/home/ubuntu/.local/bin/agy",
				"/usr/local/bin/agy",
			} {
				if _, e := os.Stat(candidate); e == nil {
					path = candidate
					err = nil
					break
				}
			}
		} else if binary == "commandcode" {
			for _, candidate := range []string{
				"/home/dev/.local/bin/commandcode",
				"/home/ubuntu/.local/bin/commandcode",
				"/usr/local/bin/commandcode",
			} {
				if _, e := os.Stat(candidate); e == nil {
					path = candidate
					err = nil
					break
				}
			}
		} else if binary == "opencode" {
			for _, candidate := range []string{
				"/home/dev/.opencode/bin/opencode",
				"/home/ubuntu/.opencode/bin/opencode",
				"/home/dev/.local/bin/opencode",
				"/home/ubuntu/.local/bin/opencode",
				"/usr/local/bin/opencode",
			} {
				if _, e := os.Stat(candidate); e == nil {
					path = candidate
					err = nil
					break
				}
			}
		} else if binary == "claude" {
			for _, candidate := range []string{
				"/home/dev/.local/bin/claude",
				"/home/ubuntu/.local/bin/claude",
				"/usr/local/bin/claude",
			} {
				if _, e := os.Stat(candidate); e == nil {
					path = candidate
					err = nil
					break
				}
			}
		} else if binary == "grok" {
			for _, candidate := range []string{
				"/home/dev/.local/bin/grok",
				"/home/ubuntu/.local/bin/grok",
				"/usr/local/bin/grok",
			} {
				if _, e := os.Stat(candidate); e == nil {
					path = candidate
					err = nil
					break
				}
			}
		}
	}

	return inboxCLIInvocation{
		Binary:   binary,
		Args:     args,
		AgyStdin: agyStdin,
		System:   system,
		Path:     path,
		Err:      err,
		Cleanup:  cleanup,
	}
}

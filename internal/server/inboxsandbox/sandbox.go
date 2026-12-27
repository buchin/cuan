package inboxsandbox

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/buchin/cuan/internal/diagnostics"
	"github.com/buchin/cuan/internal/server/runtimeprov"
)

// ChatSessionPath is the fixed read-only mount path for chat session metadata inside the sandbox.
const ChatSessionPath = "/cuan-inbox-chat.json"

const (
	PublicWebMCPConfig = "{\"mcpServers\":{\"cuan-inspect\":{\"command\":\"/cuan-public-web-mcp\",\"args\":[\"mcp\",\"--public-web\"]}}}\n"
	ChatMCPConfig      = "{\"mcpServers\":{\"cuan-inspect\":{\"command\":\"/cuan-public-web-mcp\",\"args\":[\"mcp\",\"--inbox-chat\",\"" + ChatSessionPath + "\"]}}}\n"
	EmptyMCPConfig     = "{\"mcpServers\":{}}\n"
)

// Args builds an allowlisted filesystem rather than binding the host
// root. The selected provider must read its own authentication profile; other
// accounts, service configuration and host process metadata are not mounted.
// /proc belongs to the new PID namespace; AGY needs /proc/self/exe and
// optional nested browser namespaces need their own child UID/GID maps.
func Args(binary, home, workspace string, attachments []string, crmSnapshots ...string) ([]string, error) {
	crmSnapshot := ""
	if len(crmSnapshots) == 1 {
		crmSnapshot = crmSnapshots[0]
	}
	return ArgsWithChat(binary, home, workspace, attachments, crmSnapshot, "")
}

// ArgsWithChat builds sandbox arguments with optional CRM snapshot and chat session mounts.
func ArgsWithChat(binary, home, workspace string, attachments []string, crmSnapshot, chatSession string) ([]string, error) {
	return ArgsWithMode(binary, home, workspace, attachments, crmSnapshot, chatSession, false)
}

// ArgsWithMode builds sandbox arguments with optional MCP boundary suppression.
func ArgsWithMode(binary, home, workspace string, attachments []string, crmSnapshot, chatSession string, disableMCP bool) ([]string, error) {
	absolute := func(path string) (string, error) {
		p, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(p)
	}
	binary, err := absolute(binary)
	if err != nil {
		return nil, err
	}
	home, err = absolute(home)
	if err != nil {
		return nil, err
	}
	args := []string{"--die-with-parent", "--new-session", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--cap-drop", "ALL", "--clearenv"}
	mounted := make(map[string]bool)
	bindRO := func(src, dst string) {
		if mounted[dst] {
			return
		}
		mounted[dst] = true
		args = append(args, "--ro-bind", src, dst)
	}
	for _, path := range []string{"/usr", "/bin", "/lib", "/lib64", "/usr/local/bin", "/opt/cuan/bin", "/opt/cuan/current", "/opt/cuan/releases"} {
		if _, err := os.Stat(path); err == nil {
			bindRO(path, path)
		}
	}
	for _, path := range []string{"/etc/ssl", "/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf", "/etc/passwd", "/etc/group", "/etc/localtime"} {
		if _, err := os.Stat(path); err == nil {
			bindRO(path, path)
		}
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", home)
	// Keep token refresh and provider state persistent without exposing the rest of
	// the service HOME (database settings, SSH keys, other account profiles).
	profile := filepath.Join(home, ".gemini", "antigravity-cli")
	if info, err := os.Stat(profile); err == nil && info.IsDir() {
		resolved, e := absolute(profile)
		if e != nil || resolved != profile {
			return nil, fmt.Errorf("provider profile must not be a symlink")
		}
		args = append(args, "--bind", profile, profile)
	}
	// Mount .gemini/config so Antigravity can discover global mcp_config.json
	geminiConfig := filepath.Join(home, ".gemini", "config")
	if info, err := os.Stat(geminiConfig); err == nil && info.IsDir() {
		if resolved, e := absolute(geminiConfig); e == nil && resolved == geminiConfig {
			bindRO(geminiConfig, geminiConfig)
		}
	}
	// Mount user local bin so installed agent CLI tools (e.g. cuan on ~/.local/bin) are accessible
	userLocalBin := filepath.Join(home, ".local", "bin")
	if info, err := os.Stat(userLocalBin); err == nil && info.IsDir() {
		if resolved, e := absolute(userLocalBin); e == nil {
			bindRO(resolved, userLocalBin)
		}
	}
	// Mount cuan binary directory if located outside standard paths
	if cuanPath, err := exec.LookPath("cuan"); err == nil {
		if resolved, e := absolute(cuanPath); e == nil {
			cuanDir := filepath.Dir(resolved)
			if cuanDir != "/" && cuanDir != "/usr" && cuanDir != "/bin" {
				if info, err := os.Stat(cuanDir); err == nil && info.IsDir() {
					bindRO(cuanDir, cuanDir)
				}
			}
		}
	}
	// Pin the native MCP executable independently of provider PATH or profile.
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	executable, err = absolute(executable)
	if err != nil {
		return nil, err
	}
	bindRO(executable, "/cuan-public-web-mcp")
	// Mount local PostgreSQL socket if available
	for _, sockDir := range []string{"/run/postgresql", "/var/run/postgresql"} {
		if info, err := os.Stat(sockDir); err == nil && info.IsDir() {
			if resolved, e := absolute(sockDir); e == nil {
				bindRO(resolved, sockDir)
				break
			}
		}
	}
	cwd := home
	if workspace != "" {
		workspace, err = absolute(workspace)
		if err != nil {
			return nil, err
		}
		protectedPaths := []string{home, profile, "/usr", "/bin", "/lib", "/etc", "/proc", "/dev"}
		for _, rawProtected := range protectedPaths {
			protected, pErr := absolute(rawProtected)
			if pErr != nil {
				protected = rawProtected
			}
			if workspace == "/" || workspace == protected || workspace == rawProtected || strings.HasPrefix(protected, workspace+"/") || strings.HasPrefix(rawProtected, workspace+"/") || strings.HasPrefix(workspace, profile+"/") || (protected != home && (strings.HasPrefix(workspace, protected+"/") || strings.HasPrefix(workspace, rawProtected+"/"))) {
				return nil, fmt.Errorf("project workspace overlaps protected paths")
			}
		}
		args = append(args, "--ro-bind", workspace, workspace)
		cwd = workspace
	}
	for _, path := range attachments {
		path, err = absolute(path)
		if err != nil {
			return nil, err
		}
		info, e := os.Stat(path)
		if e != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("attachment is not a regular file")
		}
		args = append(args, "--ro-bind", path, path)
	}
	// Chat consumes owner-scoped backend snapshots and emits validated coordinator
	// actions. Keep provider auth and settings mounted, and overlay MCP
	// discovery files so the provider cannot inherit account/workspace MCP connections.
	hasCRM := crmSnapshot != ""
	if hasCRM {
		info, e := os.Lstat(crmSnapshot)
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return nil, fmt.Errorf("CRM snapshot must be a private regular file")
		}
		path, e := absolute(crmSnapshot)
		if e != nil {
			return nil, fmt.Errorf("CRM snapshot must be a private regular file")
		}
		resolvedInfo, e := os.Lstat(path)
		if e != nil || !resolvedInfo.Mode().IsRegular() || resolvedInfo.Mode().Perm()&0077 != 0 {
			return nil, fmt.Errorf("CRM snapshot must be a private regular file")
		}
		bindRO(path, "/cuan-inbox-crm.json")
	}
	hasChat := chatSession != ""
	if hasChat {
		info, e := os.Lstat(chatSession)
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return nil, fmt.Errorf("chat session must be a private regular file")
		}
		path, e := absolute(chatSession)
		if e != nil {
			return nil, fmt.Errorf("chat session must be a private regular file")
		}
		resolvedInfo, e := os.Lstat(path)
		if e != nil || !resolvedInfo.Mode().IsRegular() || resolvedInfo.Mode().Perm()&0077 != 0 {
			return nil, fmt.Errorf("chat session must be a private regular file")
		}
		bindRO(path, ChatSessionPath)
		args = append(args, "--setenv", diagnostics.InboxChatSessionFileEnv, ChatSessionPath)
	}
	var mcpFile string
	if disableMCP && !hasChat && !hasCRM {
		mcpFile, err = PrepareEmptyMCPBoundary(home)
	} else if hasChat {
		mcpFile, err = PrepareChatMCPBoundary(home)
	} else {
		mcpFile, err = PrepareMCPBoundary(home, hasCRM)
	}
	if err != nil {
		return nil, err
	}
	browserMounts, err := PrepareBrowserMounts(home, mcpFile)
	if err != nil {
		return nil, err
	}
	if len(browserMounts) == 0 {
		args = append(args, "--remount-ro", "/proc")
	} else {
		// This proc belongs to the private PID namespace, never the host PID tree.
		// Nested Bubblewrap must write its child userns maps; keep kernel control
		// surfaces read-only while preserving that namespace-local setup operation.
		for _, path := range []string{"/proc/sys", "/proc/sysrq-trigger", "/proc/irq", "/proc/bus", "/proc/fs"} {
			if _, err := os.Stat(path); err == nil || runtime.GOOS != "linux" || runtimeprov.IsIsolatedTestEnv() {
				bindRO(path, path)
			}
		}
	}
	args = append(args, browserMounts...)
	mcpTargets := []string{
		filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		filepath.Join(home, ".gemini", "antigravity-cli", "mcp_config.json"),
		filepath.Join(home, ".config", "antigravity", "mcp_config.json"),
	}
	if workspace != "" {
		for _, target := range []string{filepath.Join(workspace, ".gemini", "config", "mcp_config.json"), filepath.Join(workspace, ".agents", "mcp_config.json")} {
			if _, e := os.Lstat(target); e == nil {
				mcpTargets = append(mcpTargets, target)
			} else if !os.IsNotExist(e) {
				return nil, e
			}
		}
	}
	for _, target := range mcpTargets {
		args = append(args, "--ro-bind", mcpFile, target)
	}
	// A standalone AGY binary can live under the service's otherwise hidden HOME.
	args = append(args, "--ro-bind", binary, binary, "--chdir", cwd)
	return args, nil
}

// Command wraps a provider command in bwrap with allowlisted mounts and env.
func Command(binary string, args, env []string, home, workspace string, attachments []string, crmSnapshots ...string) (string, []string, error) {
	crmSnapshot := ""
	if len(crmSnapshots) == 1 {
		crmSnapshot = crmSnapshots[0]
	}
	return CommandWithChat(binary, args, env, home, workspace, attachments, crmSnapshot, "")
}

// CommandWithChat wraps a provider command with optional CRM snapshot and chat session mounts.
func CommandWithChat(binary string, args, env []string, home, workspace string, attachments []string, crmSnapshot, chatSession string) (string, []string, error) {
	return CommandWithMode(binary, args, env, home, workspace, attachments, crmSnapshot, chatSession, false)
}

// CommandOptions configures a sandboxed external CLI command invocation so
// callers cannot transpose string or slice arguments.
type CommandOptions struct {
	Binary      string
	Args        []string
	Env         []string
	Home        string
	Workspace   string
	Attachments []string
	CRMSnapshot string
	ChatSession string
	DisableMCP  bool
}

// CommandWithMode wraps a provider command with optional MCP boundary suppression.
func CommandWithMode(binary string, args, env []string, home, workspace string, attachments []string, crmSnapshot, chatSession string, disableMCP bool) (string, []string, error) {
	return CommandWithOptions(CommandOptions{
		Binary:      binary,
		Args:        args,
		Env:         env,
		Home:        home,
		Workspace:   workspace,
		Attachments: attachments,
		CRMSnapshot: crmSnapshot,
		ChatSession: chatSession,
		DisableMCP:  disableMCP,
	})
}

// CommandWithOptions wraps a provider command using structured options.
func CommandWithOptions(opts CommandOptions) (string, []string, error) {
	binary, err := filepath.EvalSymlinks(opts.Binary)
	if err != nil {
		return "", nil, err
	}
	wrapper, err := exec.LookPath("bwrap")
	if err != nil {
		if !runtimeprov.IsIsolatedTestEnv() {
			if cand := runtimeprov.FindCandidateSandbox(); cand != "" {
				wrapper = cand
				err = nil
			}
		}
	}
	if err != nil {
		return "", nil, fmt.Errorf("external chat sandbox unavailable")
	}
	mounts, err := ArgsWithMode(binary, opts.Home, opts.Workspace, opts.Attachments, opts.CRMSnapshot, opts.ChatSession, opts.DisableMCP)
	if err != nil {
		return "", nil, err
	}
	for _, entry := range opts.Env {
		key, value, ok := strings.Cut(entry, "=")
		if ok && key != "TMPDIR" && key != "LD_LIBRARY_PATH" && key != "CUAN_CHAT_BROWSER_MANIFEST" && key != diagnostics.InboxChatSessionFileEnv {
			mounts = append(mounts, "--setenv", key, value)
		}
	}
	mounts = append(mounts, "--setenv", "TMPDIR", "/tmp", "--", binary)
	return wrapper, append(mounts, opts.Args...), nil
}

// PrepareEmptyMCPBoundary creates a private empty MCP config boundary.
func PrepareEmptyMCPBoundary(home string) (string, error) {
	return WriteMCPBoundary(home, ".cuan-chat-sandbox-empty-v1", EmptyMCPConfig)
}

// PrepareChatMCPBoundary creates a private inbox chat MCP config boundary.
func PrepareChatMCPBoundary(home string) (string, error) {
	return WriteMCPBoundary(home, ".cuan-chat-sandbox-chat-v1", ChatMCPConfig)
}

// PrepareMCPBoundary creates a private public-web or CRM MCP config boundary.
func PrepareMCPBoundary(home string, crm ...bool) (string, error) {
	directory := ".cuan-chat-sandbox-public-web-v1"
	config := PublicWebMCPConfig
	if len(crm) == 1 && crm[0] {
		directory = ".cuan-chat-sandbox-crm-v1"
		config = `{"mcpServers":{"cuan-inspect":{"command":"/cuan-public-web-mcp","args":["mcp","--inbox-crm","/cuan-inbox-crm.json"]}}}` + "\n"
	}
	return WriteMCPBoundary(home, directory, config)
}

// WriteMCPBoundary writes an immutable private mcp_config.json under home/directory.
func WriteMCPBoundary(home, directory, config string) (string, error) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.Mkdir(directory, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	info, err := root.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("chat MCP boundary directory must be private")
	}
	path := filepath.Join(directory, "mcp_config.json")
	if err := WriteNativeRuntimeFile(root, path, []byte(config), 0600); err != nil {
		return "", err
	}
	return filepath.Join(home, path), nil
}

// FindTrueBinary returns a path to an executable "true" command suitable for sandbox probes across platforms.
func FindTrueBinary() string {
	for _, cand := range []string{"/usr/bin/true", "/bin/true"} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	if p, err := exec.LookPath("true"); err == nil {
		return p
	}
	return "/bin/true"
}

// WriteNativeRuntimeFile writes an immutable file under root without following symlinks.
func WriteNativeRuntimeFile(root *os.Root, path string, data []byte, mode os.FileMode) error {
	file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode)
	if os.IsExist(err) {
		file, err = root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != mode || info.Size() != int64(len(data)) {
			return errors.New("saved native runtime file changed")
		}
		saved := make([]byte, len(data))
		if _, err := file.ReadAt(saved, 0); err != nil {
			return err
		}
		if !bytes.Equal(saved, data) {
			return errors.New("saved native runtime binding changed")
		}
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

package server

import "github.com/buchin/cuan/internal/server/inboxsandbox"

const inboxSandboxChatSessionPath = inboxsandbox.ChatSessionPath

func inboxSandboxArgs(binary, home, workspace string, attachments []string, crmSnapshots ...string) ([]string, error) {
	return inboxsandbox.Args(binary, home, workspace, attachments, crmSnapshots...)
}

func inboxSandboxArgsWithChat(binary, home, workspace string, attachments []string, crmSnapshot, chatSession string) ([]string, error) {
	return inboxsandbox.ArgsWithChat(binary, home, workspace, attachments, crmSnapshot, chatSession)
}

func sandboxInboxCommandWithMode(binary string, args, env []string, home, workspace string, attachments []string, crmSnapshot, chatSession string, disableMCP bool) (string, []string, error) {
	return inboxsandbox.CommandWithMode(binary, args, env, home, workspace, attachments, crmSnapshot, chatSession, disableMCP)
}

func prepareInboxChatMCPBoundary(home string) (string, error) {
	return inboxsandbox.PrepareChatMCPBoundary(home)
}

func prepareInboxMCPBoundary(home string, crm ...bool) (string, error) {
	return inboxsandbox.PrepareMCPBoundary(home, crm...)
}

func findTrueBinary() string {
	return inboxsandbox.FindTrueBinary()
}

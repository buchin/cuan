package server

import "github.com/buchin/cuan/internal/server/inboxsandbox"

const inboxSandboxChatSessionPath = inboxsandbox.ChatSessionPath

func inboxSandboxArgs(binary, home, workspace string, attachments []string, crmSnapshots ...string) ([]string, error) {
	return inboxsandbox.Args(binary, home, workspace, attachments, crmSnapshots...)
}

func inboxSandboxArgsWithChat(binary, home, workspace string, attachments []string, crmSnapshot, chatSession string) ([]string, error) {
	return inboxsandbox.ArgsWithChat(binary, home, workspace, attachments, crmSnapshot, chatSession)
}

type inboxSandboxCommandOptions = inboxsandbox.CommandOptions

func sandboxInboxCommand(opts inboxSandboxCommandOptions) (string, []string, error) {
	return inboxsandbox.CommandWithOptions(opts)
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

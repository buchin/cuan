package server

import "github.com/buchin/cuan/internal/server/inboxmcp"

func prepareInboxNonAgyMCPOverlay(binary, home, chatSession string, env, args []string) (func(), []string, []string, error) {
	return inboxmcp.PrepareNonAgyOverlay(binary, home, chatSession, env, args)
}

func upsertEnvVar(env []string, key, value string) []string {
	return inboxmcp.UpsertEnvVar(env, key, value)
}

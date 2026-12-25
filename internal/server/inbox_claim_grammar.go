package server

import "github.com/buchin/cuan/internal/server/inboxresponse"

func claimsTaskDelegatedWithoutAction(reply string) bool {
	return inboxresponse.ClaimsTaskDelegatedWithoutAction(reply)
}

func splitClaimClauses(reply string) []string {
	return inboxresponse.SplitClaimClauses(reply)
}

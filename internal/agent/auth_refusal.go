package agent

import "regexp"

// authRefusalPattern matches provider sign-in, token-revocation, and session-expiry
// errors emitted when credentials are no longer valid. Callers only apply it
// to failed runs without work output so normal conversation/code text is never
// misclassified as a broken brain.
var authRefusalPattern = regexp.MustCompile(`(?i)refresh token (?:was )?(?:revoked|expired|invalid)|access token could not be refreshed|token has been expired or revoked|please log out and sign in again|please (?:sign|log) in again|\bre-?authenticate\b|\binvalid_grant\b|authentication required|\bnot logged in\b|401 unauthorized|unauthorized \(code 401\)|http 401`)

// IsAuthRefusal reports whether raw provider output indicates revoked or
// expired authentication requiring a fresh sign-in.
func IsAuthRefusal(raw string) bool {
	return authRefusalPattern.MatchString(raw)
}

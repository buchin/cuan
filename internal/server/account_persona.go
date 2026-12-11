package server

import "strings"

// accountPersonaSuffix derives the distinguishing runtime persona suffix from
// an account id: "byok_<provider>_<slug>" yields the slug so two brains of one
// provider stay distinct; anything else ("acct_<hex>", bare "byok_<provider>")
// carries no distinguishing label and yields "".
func accountPersonaSuffix(accountID string) string {
	if !strings.HasPrefix(accountID, "byok_") {
		return ""
	}
	rest := strings.TrimPrefix(accountID, "byok_")
	if idx := strings.IndexByte(rest, '_'); idx >= 0 && idx+1 < len(rest) {
		return rest[idx+1:]
	}
	return ""
}

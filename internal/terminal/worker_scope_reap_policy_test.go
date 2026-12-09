package terminal

import "testing"

// Only the host's production supervisor may kill unclaimed worker scopes. Both
// refusals matter: a process inside a worker scope is work, and a test binary is
// never the supervisor. The second one is what stops `go test` from a plain
// shell from reaping live production workers, because a plain shell has an empty
// current scope.
func TestScopeReapingAllowedPolicy(t *testing.T) {
	for _, tc := range []struct {
		name         string
		currentScope string
		testBinary   bool
		want         bool
	}{
		{"production supervisor", "", false, true},
		{"inside a worker scope", "cuan-task-att_x.scope", false, false},
		{"test binary in a plain shell", "", true, false},
		{"test binary inside a worker scope", "cuan-task-att_x.scope", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := scopeReapingAllowed(tc.currentScope, tc.testBinary); got != tc.want {
				t.Fatalf("scopeReapingAllowed(%q, %t) = %t, want %t", tc.currentScope, tc.testBinary, got, tc.want)
			}
		})
	}
}

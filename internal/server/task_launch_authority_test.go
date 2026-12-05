package server

import (
	"testing"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

// Publication authority is provenance, not wording. Generated execution copy
// such as "do not deploy" in a coordinator correction or an owner-turn
// continuation must never become an owner ban on the approved scope.
func TestPublicationAuthorityFollowsProvenanceNotWording(t *testing.T) {
	generated := "Native checks failed. Do not commit, publish or deploy. Reproduce the failing check."
	ownerTurnCopy := "Lanjutkan review/investigasi untuk task yang sama. Jangan deploy dulu."
	typedEnvelope := readOnlyLaunchScope + task.VerificationIntentMarker + "{}"

	for _, tc := range []struct {
		name     string
		typed    bool
		revision string
		want     string
	}{
		{"generated correction has no authority", false, generated, ""},
		{"owner-turn continuation is still generated copy", false, ownerTurnCopy, ""},
		{"legacy plain owner ban is not authority for new launches", false, "Do not deploy this result.", ""},
		{"typed envelope keeps its own scope", true, typedEnvelope, typedEnvelope},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := publicationAuthorityFor(tc.typed, tc.revision)
			if got == nil {
				t.Fatal("authority must be explicit, not nil")
			}
			if *got != tc.want {
				t.Fatalf("authority %q want %q", *got, tc.want)
			}
		})
	}
}

// A verification turn is system-authored read-only scope, not reviewer copy.
// It must keep its own restrictive authority even when the task's approved scope
// allows publication, and must be recognized so it is never wrapped with a
// writable owner continuation.
func TestSystemReadOnlyEnvelopeKeepsReadOnlyAuthority(t *testing.T) {
	revision := verificationReviewRevision("The reviewer suggests deploying immediately.")
	if !isTypedSystemLaunchRevision(revision) {
		t.Fatal("system read-only envelope was treated as generated copy")
	}
	authority := publicationAuthorityFor(isTypedSystemLaunchRevision(revision), revision)
	if authority == nil || *authority != revision {
		t.Fatalf("system read-only envelope lost its scope: %#v", authority)
	}
	if policy := executionpolicy.FromInstructions(*authority); !policy.ReadOnlyRepository || !policy.DenyPush || !policy.DenyDeploy {
		t.Fatalf("recorded authority is not read-only: %+v", policy)
	}
}

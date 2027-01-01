package prompt

import (
	"strings"
	"testing"
)

func TestEmbeddedSoulsAreConciseAndComplete(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		required []string
		maxBytes int
	}{
		{
			name:     "sm",
			body:     SMSoul(),
			required: []string{"Scrum Master", "dod_checklist", "not_applicable", "superseded"},
			maxBytes: 1500,
		},
		{
			name:     "dev",
			body:     DevSoul(),
			required: []string{"Role: developer.", "CUAN_UI_AREAS=<area>", "pre-existing test failure", "task report --state review"},
			maxBytes: 1500,
		},
		{
			name:     "verifier",
			body:     VerifierSoul(),
			required: []string{"Role: independent verifier.", "instead of rebuilding the snapshot solely because the containing merge commit SHA differs", "post-release telemetry"},
			maxBytes: 1500,
		},
		{
			name:     "repair",
			body:     RepairSoul(),
			required: []string{"Role: developer (same-attempt native-check repair round).", "pre-existing test failure", "task report --state review"},
			maxBytes: 1200,
		},
		{
			name:     "dev_targeted_checks",
			body:     DevTargetedChecks(),
			required: []string{"targeted tests", "pre-existing test failure", "Never suppress, skip, or bypass"},
			maxBytes: 700,
		},
		{
			name:     "review_evaluation",
			body:     ReviewEvaluationInstruction(),
			required: []string{"never use Spanish", "canonical task-completion delivery", "decision"},
		},
		{
			name:     "scrum_rules",
			body:     EmbeddedScrumRules,
			required: []string{"Agentic Scrum Rules", "PO", "RCA"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.body == "" {
				t.Fatalf("%s soul is empty", tc.name)
			}
			if tc.maxBytes > 0 && len(tc.body) > tc.maxBytes {
				t.Fatalf("%s soul grew too large: %d bytes > %d", tc.name, len(tc.body), tc.maxBytes)
			}
			for _, sub := range tc.required {
				if !strings.Contains(tc.body, sub) {
					t.Fatalf("%s soul missing %q", tc.name, sub)
				}
			}
		})
	}
}

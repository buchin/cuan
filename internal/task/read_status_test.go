package task

import "testing"

func TestEffectiveStatusKeepsReviewSeparateFromFailedAttempt(t *testing.T) {
	tests := []struct {
		name, status, attempt, launch, want string
	}{
		{name: "review wins over finished failed attempt", status: "review", attempt: "failed", want: "review"},
		{name: "review wins over interrupted attempt", status: "review", attempt: "interrupted", want: "review"},
		{name: "blocked task stays blocked", status: "blocked", attempt: "failed", want: "blocked"},
		{name: "failed task stays blocked", status: "failed", attempt: "failed", want: "blocked"},
		{name: "active recovery still queues", status: "review", attempt: "failed", launch: "queued", want: "queued"},
		{name: "accepted completion still wins", status: "done", attempt: "failed", want: "done"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EffectiveStatus(tt.status, tt.attempt, tt.launch); got != tt.want {
				t.Fatalf("EffectiveStatus(%q, %q, %q) = %q, want %q", tt.status, tt.attempt, tt.launch, got, tt.want)
			}
		})
	}
}

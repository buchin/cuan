package server

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestInboxCLIBudgetConstantsAndContexts(t *testing.T) {
	if inboxFormatRepairBudget != 45*time.Second || inboxSlowFreeRepairThreshold != inboxFormatRepairBudget {
		t.Fatalf("format repair budgets = (%s, %s), want 45s", inboxFormatRepairBudget, inboxSlowFreeRepairThreshold)
	}

	parent, cancelParent := context.WithTimeout(context.Background(), time.Second)
	defer cancelParent()
	format, cancelFormat := inboxFormatRepairContext(parent)
	defer cancelFormat()
	formatDeadline, _ := format.Deadline()
	parentDeadline, _ := parent.Deadline()
	if !formatDeadline.Equal(parentDeadline) {
		t.Fatalf("format context renewed parent deadline: got %s, want %s", formatDeadline, parentDeadline)
	}

	for _, tc := range []struct {
		name string
		ctx  context.Context
		want time.Duration
	}{
		{name: "direct default", ctx: context.Background(), want: 120 * time.Second},
		{name: "work route", ctx: context.WithValue(context.Background(), inboxWorkRouteKey{}, true), want: 35 * time.Second},
		{name: "terminal inspection returns to direct", ctx: context.WithValue(context.WithValue(context.Background(), inboxWorkRouteKey{}, true), inboxTerminalInspectionKey{}, true), want: 120 * time.Second},
		{name: "review", ctx: context.WithValue(context.Background(), inboxTaskReviewKey{}, true), want: 4 * time.Minute},
		{name: "customer reply uses direct budget", ctx: context.WithValue(context.WithValue(context.Background(), inboxTaskReviewKey{}, true), inboxCustomerReplyKey{}, true), want: 120 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("INBOX_CLI_DIRECT_RECOVERY_TIMEOUT", "")
			t.Setenv("INBOX_DIRECT_RECOVERY_TIMEOUT", "")
			t.Setenv("INBOX_REVIEW_TIMEOUT", "")
			if got := inboxToolFreeBudget(tc.ctx); got != tc.want {
				t.Fatalf("budget = %s, want %s", got, tc.want)
			}
		})
	}

	t.Setenv("INBOX_CLI_DIRECT_RECOVERY_TIMEOUT", "17s")
	t.Setenv("INBOX_DIRECT_RECOVERY_TIMEOUT", "23s")
	if got := inboxDirectReplyBudget(); got != 17*time.Second {
		t.Fatalf("primary direct override = %s, want 17s", got)
	}
	t.Setenv("INBOX_CLI_DIRECT_RECOVERY_TIMEOUT", "invalid")
	if got := inboxDirectReplyBudget(); got != 23*time.Second {
		t.Fatalf("fallback direct override = %s, want 23s", got)
	}
	for _, value := range []string{"", "0s", "-1s", "invalid"} {
		t.Setenv("INBOX_CLI_DIRECT_RECOVERY_TIMEOUT", value)
		t.Setenv("INBOX_DIRECT_RECOVERY_TIMEOUT", value)
		if got := inboxDirectReplyBudget(); got != 120*time.Second {
			t.Errorf("direct override %q = %s, want 120s", value, got)
		}
	}

	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{value: "180s", want: 180 * time.Second},
		{value: "", want: 4 * time.Minute},
		{value: "0s", want: 4 * time.Minute},
		{value: "-1s", want: 4 * time.Minute},
		{value: "invalid", want: 4 * time.Minute},
		{value: "241s", want: 4 * time.Minute},
		{value: "1h", want: 4 * time.Minute},
	} {
		t.Run("review override "+tc.value, func(t *testing.T) {
			t.Setenv("INBOX_REVIEW_TIMEOUT", tc.value)
			if got := inboxReviewReplyBudget(); got != tc.want {
				t.Fatalf("review budget = %s, want %s", got, tc.want)
			}
		})
	}

	t.Setenv("INBOX_CLI_DIRECT_RECOVERY_TIMEOUT", "17s")
	t.Setenv("INBOX_REVIEW_TIMEOUT", "180s")
	review, stop := inboxToolFreeContext(context.WithValue(context.Background(), inboxTaskReviewKey{}, true))
	reviewDeadline, ok := review.Deadline()
	stop()
	if !ok || time.Until(reviewDeadline) < 184*time.Second || time.Until(reviewDeadline) > 185*time.Second {
		t.Fatalf("review tool-free context deadline allowance = %s, want 185s", time.Until(reviewDeadline))
	}
	direct, stopDirect := inboxToolFreeContext(context.Background())
	directDeadline, ok := direct.Deadline()
	stopDirect()
	if !ok || time.Until(directDeadline) < 21*time.Second || time.Until(directDeadline) > 22*time.Second {
		t.Fatalf("direct tool-free context deadline allowance = %s, want 22s", time.Until(directDeadline))
	}
}

func TestInboxCLIBudgetReviewRetryInstruction(t *testing.T) {
	for _, tc := range []struct {
		name            string
		imagesAvailable bool
		want            string
	}{
		{name: "images available", imagesAvailable: true, want: "Inspect the delivered images now"},
		{name: "text only", imagesAvailable: false, want: "judging the supplied evidence as instructed above"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := reviewRetryInstruction(tc.imagesAvailable)
			if !strings.Contains(got, tc.want) || !strings.Contains(got, "Do not announce a future step.") {
				t.Fatalf("retry instruction = %q, missing %q or terminal instruction", got, tc.want)
			}
		})
	}
}

func TestInboxReadOnlyBudgetHelpers(t *testing.T) {
	for _, tc := range []struct {
		name         string
		args         [4]bool
		wantReadOnly bool
	}{
		{name: "direct", args: [4]bool{true, false, false, false}, wantReadOnly: true},
		{name: "format repair", args: [4]bool{false, true, false, false}, wantReadOnly: true},
		{name: "tool free review", args: [4]bool{false, false, true, false}, wantReadOnly: true},
		{name: "Codex snapshot", args: [4]bool{false, false, false, true}, wantReadOnly: true},
		{name: "mutating turn", args: [4]bool{}, wantReadOnly: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := inboxReadOnlyAttempt(tc.args[0], tc.args[1], tc.args[2], tc.args[3]); got != tc.wantReadOnly {
				t.Fatalf("read-only = %t, want %t", got, tc.wantReadOnly)
			}
		})
	}

	for _, tc := range []struct {
		name        string
		review      bool
		attachments int
		want        string
	}{
		{name: "attachment-free review", review: true, want: inboxReviewProviderWaiting},
		{name: "review with attachment", review: true, attachments: 1, want: inboxProviderCapacityWait},
		{name: "non-review", want: inboxProviderCapacityWait},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := readOnlyStageTimeoutSentinel(tc.review, tc.attachments); got != tc.want {
				t.Fatalf("timeout sentinel = %q, want %q", got, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name        string
		readOnly    bool
		parentAlive bool
		overflow    bool
		stage       bool
		diagnostic  string
		review      bool
		attachments int
		want        string
		wantOK      bool
	}{
		{name: "ordinary timeout", readOnly: true, parentAlive: true, diagnostic: "provider timeout", want: inboxProviderCapacityWait, wantOK: true},
		{name: "stage deadline review", readOnly: true, parentAlive: true, stage: true, review: true, want: inboxReviewProviderWaiting, wantOK: true},
		{name: "stage deadline attachment", readOnly: true, parentAlive: true, stage: true, review: true, attachments: 1, want: inboxProviderCapacityWait, wantOK: true},
		{name: "quota diagnostic", readOnly: true, parentAlive: true, diagnostic: "usage limit request timed out", wantOK: false},
		{name: "stage deadline incidental quota words", readOnly: true, parentAlive: true, stage: true, diagnostic: "checking quota metadata", want: inboxProviderCapacityWait, wantOK: true},
		{name: "stage deadline explicit quota", readOnly: true, parentAlive: true, stage: true, diagnostic: "HTTP 429", wantOK: false},
		{name: "stage deadline resource exhausted", readOnly: true, parentAlive: true, stage: true, diagnostic: "RESOURCE_EXHAUSTED", wantOK: false},
		{name: "stage deadline status code", readOnly: true, parentAlive: true, stage: true, diagnostic: "status code 429", wantOK: false},
		{name: "no timeout", readOnly: true, parentAlive: true, diagnostic: "provider failed", wantOK: false},
		{name: "mutating attempt", parentAlive: true, diagnostic: "provider timeout", wantOK: false},
		{name: "parent ended", readOnly: true, diagnostic: "provider timeout", wantOK: false},
		{name: "overflow", readOnly: true, parentAlive: true, overflow: true, diagnostic: "provider timeout", wantOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := inboxReadOnlyTimeoutFailure(tc.readOnly, tc.parentAlive, tc.overflow, tc.stage, tc.diagnostic, tc.review, tc.attachments)
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("timeout result = (%q, %t), want (%q, %t)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestBoundedInboxOutput(t *testing.T) {
	const maxOutput = 1024 * 1024
	firstCalls := 0
	output := &boundedInboxOutput{first: func() { firstCalls++ }}
	for _, part := range []string{"hello", " ", "world"} {
		if n, err := output.Write([]byte(part)); err != nil || n != len(part) {
			t.Fatalf("Write(%q) = (%d, %v), want (%d, nil)", part, n, err, len(part))
		}
	}
	if got := output.String(); got != "hello world" || firstCalls != 1 || output.overflow {
		t.Fatalf("normal output = (%q, first calls %d, overflow %t)", got, firstCalls, output.overflow)
	}
	if n, err := output.Write([]byte(strings.Repeat("x", maxOutput))); err != nil || n != maxOutput {
		t.Fatalf("overflow write = (%d, %v), want (%d, nil)", n, err, maxOutput)
	}
	if got := output.String(); len(got) != maxOutput || !output.overflow || firstCalls != 1 {
		t.Fatalf("bounded output length=%d overflow=%t first calls=%d", len(got), output.overflow, firstCalls)
	}
	if n, err := output.Write([]byte("y")); err != nil || n != 1 {
		t.Fatalf("post-limit write = (%d, %v), want (1, nil)", n, err)
	}
	if len(output.String()) != maxOutput || !output.overflow || firstCalls != 1 {
		t.Fatalf("post-limit state length=%d overflow=%t first calls=%d", len(output.String()), output.overflow, firstCalls)
	}
}

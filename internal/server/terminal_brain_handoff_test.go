package server

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTerminalBrainHandoffStorePeekTakeClear(t *testing.T) {
	// Nil receiver must safely no-op / return empty.
	var nilSrv *Server
	nilSrv.storeBrainHandoff("sess", "ringkasan")
	if got := nilSrv.peekBrainHandoff("sess"); got != "" {
		t.Fatalf("nil peek = %q, want empty", got)
	}
	if got := nilSrv.takeBrainHandoff("sess"); got != "" {
		t.Fatalf("nil take = %q, want empty", got)
	}
	nilSrv.clearBrainHandoff("sess")

	srv := &Server{}
	// Blank key or summary must be ignored.
	srv.storeBrainHandoff("   ", "ringkasan")
	srv.storeBrainHandoff("sess", "   ")
	if got := srv.peekBrainHandoff("sess"); got != "" {
		t.Fatalf("blank store unexpectedly stored %q", got)
	}

	// Normal store -> peek -> supersede -> take -> consumed -> clear.
	srv.storeBrainHandoff("sess", "pertama")
	if got := srv.peekBrainHandoff("sess"); got != "pertama" {
		t.Fatalf("peek = %q, want pertama", got)
	}
	srv.storeBrainHandoff("sess", "pengganti")
	if got := srv.peekBrainHandoff("sess"); got != "pengganti" {
		t.Fatalf("peek after supersede = %q, want pengganti", got)
	}
	if got := srv.takeBrainHandoff("sess"); got != "pengganti" {
		t.Fatalf("take = %q, want pengganti", got)
	}
	if got := srv.takeBrainHandoff("sess"); got != "" {
		t.Fatalf("second take = %q, want empty", got)
	}

	srv.storeBrainHandoff("sess", "akan dihapus")
	srv.clearBrainHandoff("sess")
	if got := srv.peekBrainHandoff("sess"); got != "" {
		t.Fatalf("peek after clear = %q, want empty", got)
	}
}

func TestTerminalBrainHandoffTruncateRunes(t *testing.T) {
	input := "halo🔥世界🚀ok"

	// Within limit: returned verbatim.
	if got := truncateRunesHead(input, utf8.RuneCountInString(input)); got != input {
		t.Fatalf("truncateRunesHead exact = %q, want %q", got, input)
	}
	if got := truncateRunesTail(input, utf8.RuneCountInString(input)); got != input {
		t.Fatalf("truncateRunesTail exact = %q, want %q", got, input)
	}

	// Shorter limit: cuts strictly on UTF-8 rune boundaries and adds ellipsis.
	gotHead := truncateRunesHead(input, 5)
	if !utf8.ValidString(gotHead) {
		t.Fatalf("truncateRunesHead produced invalid UTF-8: %q", gotHead)
	}
	if gotHead != "halo🔥…" {
		t.Fatalf("truncateRunesHead(5) = %q, want %q", gotHead, "halo🔥…")
	}

	gotTail := truncateRunesTail(input, 5)
	if !utf8.ValidString(gotTail) {
		t.Fatalf("truncateRunesTail produced invalid UTF-8: %q", gotTail)
	}
	if gotTail != "…世界🚀ok" {
		t.Fatalf("truncateRunesTail(5) = %q, want %q", gotTail, "…世界🚀ok")
	}
}

func TestTerminalBrainHandoffNonEmptyStrings(t *testing.T) {
	got := nonEmptyStrings("", "   ", "  alpha  ", "\t", "beta\n", "gamma")
	want := []string{"alpha", "beta", "gamma"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("nonEmptyStrings = %#v, want %#v", got, want)
	}

	empty := nonEmptyStrings("", "  ", "\n\t")
	if len(empty) != 0 {
		t.Fatalf("nonEmptyStrings(all blank) = %#v, want empty slice", empty)
	}
}

func TestTerminalBrainHandoffSummaryText(t *testing.T) {
	// Only previousModel set: no stray separator dot.
	onlyModel := buildBrainHandoffSummaryText(brainHandoffInputs{
		previousModel: "gemini-2.5-pro",
		branch:        "dev",
		recentCommits: "abc1234 refactor: extract handoff",
	})
	if !strings.Contains(onlyModel, "(gemini-2.5-pro)") {
		t.Fatalf("expected single model without separator:\n%s", onlyModel)
	}
	if strings.Contains(onlyModel, "## Task yang sedang dikerjakan") {
		t.Fatalf("empty task section should be omitted:\n%s", onlyModel)
	}
	if !strings.Contains(onlyModel, "Status: bersih") {
		t.Fatalf("expected clean git status:\n%s", onlyModel)
	}

	// Full inputs including multi-byte UTF-8 instructions over 600 runes.
	longInstr := strings.Repeat("🚀", 620)
	full := buildBrainHandoffSummaryText(brainHandoffInputs{
		previousLabel:     "Brain A",
		previousModel:     "model-x",
		taskTitle:         "Ekstrak brain handoff",
		taskInstructions:  longInstr,
		branch:            "dev",
		gitStatusLines:    []string{"M  internal/server/terminal_handlers.go", "?? internal/server/terminal_brain_handoff.go"},
		recentCommits:     "291dc5a2 baseline",
		sessionLogExcerpt: "step selesai",
	})
	for _, want := range []string{
		"[Handoff sesi terminal Cuan]",
		"(Brain A · model-x)",
		"## Task yang sedang dikerjakan",
		"Ekstrak brain handoff",
		strings.Repeat("🚀", 600) + "…",
		"Branch: dev",
		"Commit terakhir:\n291dc5a2 baseline",
		"Perubahan belum commit:",
		"M  internal/server/terminal_handlers.go",
		"## Jejak sesi terakhir (log attempt, sudah teredaksi)",
		"step selesai",
	} {
		if !strings.Contains(full, want) {
			t.Fatalf("full summary missing %q:\n%s", want, full)
		}
	}
	if strings.Contains(full, strings.Repeat("🚀", 601)) {
		t.Fatal("expected UTF-8 taskInstructions to be truncated at 600 runes")
	}
	if !utf8.ValidString(full) {
		t.Fatal("full summary contains invalid UTF-8")
	}
}

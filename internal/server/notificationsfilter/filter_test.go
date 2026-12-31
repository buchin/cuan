package notificationsfilter

import (
	"strings"
	"testing"
)

func TestHumanizeTaskTitle(t *testing.T) {
	if got := HumanizeTaskTitle("fix(backend): Perbaiki login di frontend"); got != "Perbaiki login" {
		t.Fatalf("unexpected title: %q", got)
	}
	if got := HumanizeTaskTitle("feat: Tambah mode gelap (DoD)"); got != "Tambah mode gelap" {
		t.Fatalf("unexpected title: %q", got)
	}
}

func TestIsIntermediateRunnerMessage(t *testing.T) {
	if !IsIntermediateRunnerMessage("@cuan", "hello") {
		t.Fatal("expected @cuan to be intermediate")
	}
	if !IsIntermediateRunnerMessage("Cuan", "Queued [View work](/tasks/123)") {
		t.Fatal("expected message with task link to be intermediate")
	}
	if IsIntermediateRunnerMessage("Budi", "Halo, ada promo?") {
		t.Fatal("customer message must not be filtered")
	}
}

func TestCleanSnippet(t *testing.T) {
	got := CleanSnippet("Lihat <b>[dokumentasi](https://example.com)</b> sekarang")
	if got != "Lihat dokumentasi sekarang" {
		t.Fatalf("unexpected snippet: %q", got)
	}
	if len([]rune(CleanSnippet(strings.Repeat("a", 200)))) > 100 {
		t.Fatal("snippet exceeded 100 runes")
	}
}

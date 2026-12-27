package server

import (
	"strings"
	"testing"
)

func TestCustomerReplyDraftSeparatesInternalReportAndLinks(t *testing.T) {
	raw := "Internal verified report.\n\n```cuan-customer-reply\n{\"draft\":\"Terima kasih sudah menunggu.\\nKami sedang memeriksa kendalanya. [Task internal](/tasks/private-task)\"}\n```\n\n[Tinjau rincian pekerjaan](/tasks/private-task)\n\n**Next steps:**\nKeep monitoring."
	report, draft := splitCustomerReplyDraft(raw)
	if draft != "Terima kasih sudah menunggu.\nKami sedang memeriksa kendalanya." {
		t.Fatal(draft)
	}
	if strings.Contains(report, "Terima kasih") || !strings.Contains(report, "/tasks/private-task") || !strings.Contains(report, "Keep monitoring") {
		t.Fatal(report)
	}
	prose := "Ordinary customer message with **Draf Balasan:** prose."
	if report, draft := splitCustomerReplyDraft(prose); report != prose || draft != "" {
		t.Fatalf("expected prose without structured block not to be parsed: report=%q draft=%q", report, draft)
	}
}

func TestCoordinatorCustomerReplyPreservesParagraphsWithoutSending(t *testing.T) {
	draft := "Halo sob, boleh cek status domainnya sudah Approved?\n\nSekalian info format iklan yang dipakai ya."
	out, err := decodeInboxCoordinatorResponse(coordinatorJSON("", "customer_reply", customerReplyPayload{Draft: draft}))
	if err != nil {
		t.Fatal(err)
	}
	note, got := splitCustomerReplyDraft(out)
	if note != "" || got != draft {
		t.Fatal("draft lost or repeated", note, got)
	}
	for _, payload := range []any{customerReplyPayload{}, map[string]any{"draft": "Halo", "send": true}} {
		if _, err := decodeInboxCoordinatorResponse(coordinatorJSON("", "customer_reply", payload)); err == nil {
			t.Fatal("invalid draft action accepted")
		}
	}
	if _, err := decodeInboxCoordinatorResponseForMode(coordinatorJSON("", "customer_reply", customerReplyPayload{Draft: draft}), true); err == nil {
		t.Fatal("analysis-only recovery gained an action")
	}
}

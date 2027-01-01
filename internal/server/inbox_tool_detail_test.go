package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxtool"
)

func TestInboxToolDetailRetainsUsefulEvidenceAndRedactsBeforeBounding(t *testing.T) {
	t.Setenv("COMMAND_CODE_API_KEY", "fixture-provider-credential")
	r := newInboxToolDetailRecorder("/workspace/project")
	r.Observe(2, "view_file", map[string]json.RawMessage{"parameters": json.RawMessage(`{"AbsolutePath":"/workspace/project/README.md","token":"short"}`)})
	r.Observe(2, "view_file", map[string]json.RawMessage{"output": json.RawMessage(`"# Project guide\nfixture-provider-credential\npassword=private-value\nUseful verification result"`), "error": json.RawMessage(`{"message":"File not found","authorization":"private-header"}`)})
	body := r.Body(2)
	for _, want := range []string{"README.md", "Project guide", "Useful verification result", "File not found", "[REDACTED]"} {
		if !strings.Contains(body, want) {
			t.Fatal("lost diagnostic", want, body)
		}
	}
	for _, forbidden := range []string{"/workspace/project", "fixture-provider-credential", "private-value", "private-header", `"short"`} {
		if strings.Contains(body, forbidden) {
			t.Fatal("private diagnostic", forbidden)
		}
	}
	r.Observe(3, "read_file", map[string]json.RawMessage{"output": json.RawMessage(`"{\"api_key\":\"nested-credential\",\"message\":\"Verification failed\"}"`)})
	if strings.Contains(r.Body(3), "nested-credential") || !strings.Contains(r.Body(3), "Verification failed") {
		t.Fatal("embedded JSON redaction failed")
	}
	r.Observe(5, "get_project", map[string]json.RawMessage{"output": json.RawMessage(`{"variables":[{"key":"PROVIDER_SECRET","value":"row-credential"}]}`)})
	if strings.Contains(r.Body(5), "row-credential") {
		t.Fatal("labelled environment value leaked")
	}
	r.Observe(4, "read_file", map[string]json.RawMessage{"output": json.RawMessage(`"` + strings.Repeat("界", 2100) + `"`)})
	if !strings.Contains(r.Body(4), "[Excerpt truncated]") || len([]rune(r.Body(4))) > 2050 {
		t.Fatal("excerpt not bounded")
	}
}

func TestInboxToolDetailWithholdsSensitiveFilesAndNonToolContent(t *testing.T) {
	r := newInboxToolDetailRecorder("/workspace")
	r.Observe(1, "read_file", map[string]json.RawMessage{"parameters": json.RawMessage(`{"path":"/workspace/.env.production"}`), "output": json.RawMessage(`"arbitrary unlabelled credential"`)})
	if strings.Contains(r.Body(1), "arbitrary") || !strings.Contains(r.Body(1), "Sensitive file contents not retained") {
		t.Fatal("sensitive file archived")
	}
	if strings.Contains(r.Body(1), ".env.production") {
		t.Fatal("sensitive reference exposed")
	}
	for _, tool := range []string{"finish", "cuan/finish", "cuan:finish", "unknown-tool"} {
		r.Observe(2, tool, map[string]json.RawMessage{"output": json.RawMessage(`"PRIVATE_REPLY"`)})
		if r.Body(2) != "" {
			t.Fatal("non-inspection detail archived", tool)
		}
	}
	for i := 3; i < 100; i++ {
		r.Observe(i, "read_file", map[string]json.RawMessage{"output": json.RawMessage(`"bounded"`)})
	}
	if len(r.Steps) != 24 {
		t.Fatal("unbounded diagnostic steps", len(r.Steps))
	}
}

func TestInboxHistoricalToolDetailsHideProviderReferencesWithoutChangingSource(t *testing.T) {
	text := "Tool #4 · Read file activity ended.\n\nInput\n/home/runtime/.gemini/brain/session/transcript.jsonl\n\nOutput\nmetadata"
	if got := inboxtool.VisibleToolText("runtime_tool_finished", text); strings.Contains(got, ".gemini") || !strings.Contains(got, "withheld") {
		t.Fatal("historical reference visible", got)
	}
	if got := inboxtool.VisibleToolText("provider", text); got != text {
		t.Fatal("unrelated step changed")
	}
	source := []db.InboxRequest{{State: "completed", Steps: []db.InboxStep{{Kind: "runtime_tool_finished", Text: text}}}}
	visible := inboxRecoveryRequests(source)
	if source[0].Steps[0].Text != text || strings.Contains(visible[0].Steps[0].Text, ".gemini") || visible[0].State != "completed" {
		t.Fatal("projection changed source or failed to withhold reference")
	}
}

func TestInboxOwnerProjectionOmitsEncryptedMCPContinuationState(t *testing.T) {
	checkpoint := db.InboxStep{Seq: 7, Kind: inboxMCPTaskCheckpointKind, Text: inboxMCPTaskCheckpointPrefix + "encrypted-provider-handle", At: time.Now()}
	steps := []db.InboxStep{{Seq: 6, Kind: "provider", Text: "Tool is still working."}, checkpoint}
	visible := visibleInboxSteps(steps)
	if len(visible) != 1 || visible[0].Kind != "provider" {
		t.Fatalf("owner projection retained internal checkpoint: %+v", visible)
	}
	request := db.InboxRequest{State: "running", Steps: steps}
	projection := inboxRecoveryRequests([]db.InboxRequest{request})
	if len(projection) != 1 || len(projection[0].Steps) != 1 || projection[0].Steps[0].Text != "Tool is still working." {
		t.Fatalf("request summary exposed encrypted task state: %+v", projection)
	}
}

func TestInboxToolDetailUsesExistingOwnerTimelineWithoutReasoning(t *testing.T) {
	var trace []string
	s := &inboxRuntimeStream{Details: newInboxToolDetailRecorder("/workspace"), Step: func(k, v string) { trace = append(trace, k+":"+v) }}
	s.Write([]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"PRIVATE_REASONING"}}` + "\n"))
	s.Write([]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"parameters":{"path":"/workspace/README.md"}}}}` + "\n"))
	s.Write([]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ERROR","step_type":"tool","tool_name":"read_file","tool_info":{"error":"File not found"}}}` + "\n"))
	joined := strings.Join(trace, "\n")
	if strings.Contains(joined, "PRIVATE_REASONING") || !strings.Contains(joined, "\n\nInput\n") || !strings.Contains(joined, "Error\nFile not found") {
		t.Fatal("missing safe owner detail", joined)
	}
}

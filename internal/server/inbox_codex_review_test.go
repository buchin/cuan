package server

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// Exercise the installed Codex CLI against an offline Responses fixture. The
// provider emits a verdict; only Cuan's attempt-bound gate may accept it.
func TestCodexNativeInboxReviewUsesAcceptanceGate(t *testing.T) {
	binary, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("native Codex CLI is not installed")
	}
	for _, confirmed := range []bool{true, false} {
		t.Run(fmt.Sprintf("runner_evidence_%t", confirmed), func(t *testing.T) {
			s, detail, review := stalledReviewFixture(t, "queued")
			t.Setenv("PATH", filepath.Dir(binary)+string(os.PathListSeparator)+os.Getenv("PATH"))
			ctx := context.Background()
			detail.ExecutionCategory = task.ExecutionCategoryReadOnly
			if confirmed {
				seedReadOnlyReviewEvidence(t, s, detail)
			} else if err := s.taskSvc.Store().UpdateTask(ctx, &detail.Task); err != nil {
				t.Fatal(err)
			}
			snapshot, ok := s.inboxTaskReviewPrompt(ctx, review)
			if !ok {
				t.Fatal("review request did not resolve to its saved task")
			}
			source := t.TempDir()
			const guidance = "FIXTURE_REVIEW_GUIDANCE_ONLY"
			if err := os.WriteFile(filepath.Join(source, "AGENTS.md"), []byte(guidance), 0600); err != nil {
				t.Fatal(err)
			}
			var attachments []string
			if confirmed {
				imagePath := filepath.Join(t.TempDir(), "delivered.png")
				file, err := os.Create(imagePath)
				if err != nil {
					t.Fatal(err)
				}
				err = png.Encode(file, image.NewRGBA(image.Rect(0, 0, 4, 4)))
				if closeErr := file.Close(); err != nil || closeErr != nil {
					t.Fatalf("could not save the delivered fixture image: %v %v", err, closeErr)
				}
				attachments = append(attachments, imagePath)
			}
			var requests atomic.Int64
			var restricted atomic.Bool
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/responses" {
					http.NotFound(w, r)
					return
				}
				var request struct {
					Model string
					Input json.RawMessage
					Tools []struct {
						Name string
						Type string
					}
				}
				if r.Header.Get("Authorization") != "Bearer fixture-review-key" || json.NewDecoder(r.Body).Decode(&request) != nil || request.Model != "gpt-5" {
					http.Error(w, "fixture requires the selected account and model", http.StatusUnauthorized)
					return
				}
				requests.Add(1)
				verdict := "Unexpected probe instead of the requested review"
				if strings.Contains(string(request.Input), detail.CompleteNote) && strings.Contains(string(request.Input), guidance) {
					hasImage := strings.Contains(string(request.Input), `"type":"input_image"`)
					restricted.Store(hasImage == confirmed)
					for _, tool := range request.Tools {
						name := tool.Type + " " + tool.Name
						if strings.Contains(name, "shell") || strings.Contains(name, "exec_command") || strings.Contains(name, "view_image") || strings.Contains(name, "web_search") || strings.Contains(name, "cuan") {
							restricted.Store(false)
						}
					}
					verdict = `{"decision":"pass","explanation":"The supplied findings cover the approved comparison.","revision":""}`
				}
				sendCodexFixtureVerdict(w, verdict)
			}))
			defer endpoint.Close()

			account, err := agent.EnsureBYOKProviderAccountWithCredential(review.OwnerID, agent.HarnessCodex, "Fixture Codex", "gpt-5", endpoint.URL+"/v1", "fixture-review-key")
			if err != nil {
				t.Fatal(err)
			}
			account.EncryptedAPIKey, err = agent.EncryptCredential("fixture-review-key")
			if err != nil {
				t.Fatal(err)
			}
			account.BaseURL = endpoint.URL + "/v1"
			if err := agent.SaveProviderAccountCredential(account); err != nil {
				t.Fatal(err)
			}
			allowMeteredBrainForTest(t, review.OwnerID, account.ID)
			registered := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy"}
			inference := context.WithValue(ctx, inboxTaskReviewKey{}, true)
			inference = context.WithValue(inference, inboxTaskReviewDetailKey{}, detail)
			verdict, failure := s.executeInboxWithFailover(inference, review.OwnerID, registered, snapshot, "", source, false, nil, attachments...)
			if failure != "" || verdict == "" || requests.Load() != 1 || !restricted.Load() {
				t.Fatalf("Codex did not judge the approved snapshot in isolation: requests=%d restricted=%v verdict=%s failure=%s", requests.Load(), restricted.Load(), verdict, failure)
			}
			s.applyInboxReviewEvaluation(ctx, review, verdict)
			result, err := s.taskSvc.GetTaskDetail(ctx, detail.ID)
			if err != nil {
				t.Fatal(err)
			}
			if done := result.Status == task.TaskStatusDone; done != confirmed {
				t.Fatalf("Codex review yielded status %q with runner evidence=%v", result.Status, confirmed)
			}
		})
	}
}

func sendCodexFixtureVerdict(w http.ResponseWriter, verdict string) {
	w.Header().Set("Content-Type", "text/event-stream")
	itemID := "msg_" + db.GenerateUUID()
	responseID := "resp_" + db.GenerateUUID()
	part := map[string]any{"type": "output_text", "text": verdict, "annotations": []string{}}
	item := map[string]any{
		"id": itemID, "type": "message", "role": "assistant", "status": "completed",
		"content": []any{part},
	}
	response := map[string]any{
		"id": responseID, "object": "response", "model": "gpt-5",
		"status": "completed", "output": []any{item},
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 10, "total_tokens": 20},
	}
	created := map[string]any{"id": responseID, "object": "response", "model": "gpt-5", "status": "in_progress", "output": []any{}}
	for _, event := range []map[string]any{
		{"type": "response.created", "response": created},
		{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"id": itemID, "type": "message", "role": "assistant", "status": "in_progress", "content": []any{}}},
		{"type": "response.output_text.delta", "item_id": itemID, "output_index": 0, "content_index": 0, "delta": verdict},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": response},
	} {
		payload, _ := json.Marshal(event)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], payload)
	}
}

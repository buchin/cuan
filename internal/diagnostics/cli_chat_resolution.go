package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/taskcli"
)

const chatResolveHelp = "Resolve one Inbox room and preserve its messages, or check its current archived status with verify_only (CLI: --verify-only). Inbox coordinators use the current turn's session and need Owner approval for the exact room UUID. Bound tasks use the local or HTTPS task API issued by Cuan and need the UUID in their Owner-approved plan (resolve_room_ids). Owners can resolve directly. New messages and unfinished work block resolution."

type conversationResolutionReceipt struct {
	ID         string     `json:"id"`
	Resolved   *bool      `json:"resolved"`
	ResolvedAt *time.Time `json:"resolved_at"`
}

func runChatResolution(ctx context.Context, command string, args []string, out, errOut io.Writer) int {
	if command == "resolve" && len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(out, "Usage: cuan chat resolve <room-id> [--verify-only]")
		fmt.Fprintln(out, chatResolveHelp)
		return 0
	}
	verifyOnly := command == "resolve" && len(args) == 2 && args[1] == "--verify-only"
	if (!verifyOnly && len(args) != 1) || !db.IsValidUUID(args[0]) {
		fmt.Fprintf(errOut, "Usage: cuan chat %s <room-id>\n", command)
		return 2
	}
	var client *CuanClient
	if path := os.Getenv(InboxChatSessionFileEnv); path != "" && !boundTaskSession() {
		session, err := loadInboxChatSession(path)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		roomID, requestID, inboxTurn := auth.InboxTurnSessionBinding(strings.TrimSpace(session.AuthToken))
		if !inboxTurn || roomID != session.RoomID || requestID != session.RequestID {
			fmt.Fprintln(errOut, "chat session unavailable")
			return 1
		}
		client = newPinnedCuanClient(session.APIURL, session.AuthToken)
	}
	receipt, err := setInboxConversationResolution(ctx, args[0], command == "resolve", verifyOnly, client)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if err := json.NewEncoder(out).Encode(receipt); err != nil {
		fmt.Fprintln(errOut, "Could not write the resolution receipt. Inspect the same conversation before retrying.")
		return 1
	}
	return 0
}

// CLI and MCP share the same transport selection and receipt validation.
func setInboxConversationResolution(ctx context.Context, roomID string, resolved bool, verifyOnly bool, client *CuanClient) (conversationResolutionReceipt, error) {
	var receipt conversationResolutionReceipt
	roomID = strings.ToLower(strings.TrimSpace(roomID))
	if !db.IsValidUUID(roomID) {
		return receipt, errors.New("a valid conversation UUID is required")
	}
	path := "/conversations/" + url.PathEscape(roomID) + "/resolution"
	payload := map[string]any{"resolved": resolved}
	unconfirmed := errors.New("status change was not confirmed; inspect the same conversation before retrying")
	if verifyOnly {
		payload = map[string]any{"verify_only": true}
		unconfirmed = errors.New("could not verify conversation status")
	}
	var status int
	var body []byte
	if boundTaskSession() {
		if !resolved {
			return receipt, taskSessionOwnerWriteError()
		}
		capData, err := readTaskSessionCapability()
		if err != nil {
			return receipt, err
		}
		api, err := url.Parse(capData.API)
		if err != nil || !taskcli.ValidTaskAgentAPIURL(api) {
			return receipt, errors.New("resolution requires a loopback API or an HTTPS task-agent endpoint")
		}
		status, body, err = doTaskSessionChatRequest(ctx, capData, http.MethodPatch, path, payload)
		if err != nil {
			return receipt, unconfirmed
		}
	} else {
		if client == nil {
			client = GetCuanClient()
		}
		if !client.IsConfigured() {
			return receipt, errors.New("configure the Cuan connection first")
		}
		_, _, inboxTurn := auth.InboxTurnSessionBinding(client.AuthToken)
		if resolved && !inboxTurn && !verifyOnly {
			observed, err := client.observeResolutionCutoff(ctx, roomID)
			if err != nil {
				return receipt, err
			}
			payload["observed_at"] = observed
		}
		response, err := client.doRequest(ctx, http.MethodPatch, "/api/v1/chat"+path, payload)
		if err != nil {
			return receipt, unconfirmed
		}
		defer response.Body.Close()
		status = response.StatusCode
		body, err = io.ReadAll(io.LimitReader(response.Body, 65536))
		if err != nil {
			return receipt, unconfirmed
		}
	}
	if status != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
			return receipt, errors.New(failure.Error)
		}
		return receipt, unconfirmed
	}
	if json.Unmarshal(body, &receipt) != nil || receipt.ID != roomID || receipt.Resolved == nil ||
		(!verifyOnly && *receipt.Resolved != resolved) || (*receipt.Resolved && (receipt.ResolvedAt == nil || receipt.ResolvedAt.IsZero())) {
		return conversationResolutionReceipt{}, unconfirmed
	}
	return receipt, nil
}

func (c *CuanClient) observeResolutionCutoff(ctx context.Context, roomID string) (time.Time, error) {
	response, err := c.doRequest(ctx, http.MethodGet, "/api/v1/chat/contacts?view=list", nil)
	if err != nil {
		return time.Time{}, errors.New("could not observe conversation status; nothing was resolved")
	}
	defer response.Body.Close()
	var data struct {
		Contacts []struct {
			ID         string    `json:"conversation_id"`
			ObservedAt time.Time `json:"resolution_observed_at"`
		} `json:"contacts"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&data) != nil {
		return time.Time{}, errors.New("could not observe conversation status; nothing was resolved")
	}
	for _, contact := range data.Contacts {
		if contact.ID == roomID && !contact.ObservedAt.IsZero() {
			return contact.ObservedAt, nil
		}
	}
	return time.Time{}, errors.New("conversation observation unavailable; nothing was resolved")
}

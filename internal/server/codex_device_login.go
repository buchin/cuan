package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/go-chi/chi/v5"
)

type codexDeviceStatus struct {
	ID              string    `json:"id"`
	State           string    `json:"state"`
	UserCode        string    `json:"user_code,omitempty"`
	VerificationURL string    `json:"verification_url,omitempty"`
	AccountID       string    `json:"account_id,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
	Error           string    `json:"error,omitempty"`
}

type codexDeviceJob struct {
	mu     sync.Mutex
	status codexDeviceStatus
	cancel context.CancelFunc
	// reconnectAccountID is the existing Codex subscription account this
	// sign-in refreshes in place. Empty means a brand-new account, which is
	// what the Add-brain flow creates.
	reconnectAccountID string
}

func codexDevicePending(state string) bool {
	return state == "starting" || state == "awaiting_authorization"
}

func (s *Server) handleCodexDeviceLogin(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// A reconnect targets one existing account: the fresh sign-in replaces
	// that account's credential instead of minting a duplicate brain. The
	// body is optional so the Add-brain flow keeps posting an empty start.
	reconnectTarget := ""
	if r.Method == http.MethodPost && chi.URLParam(r, "loginID") == "" && r.Body != nil {
		var start struct {
			AccountID string `json:"account_id"`
		}
		body, readErr := io.ReadAll(io.LimitReader(r.Body, 4<<10))
		if readErr != nil {
			respondJSONError(w, http.StatusBadRequest, "Could not read the sign-in request.")
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &start); err != nil {
				respondJSONError(w, http.StatusBadRequest, "Could not read the sign-in request.")
				return
			}
		}
		reconnectTarget = strings.TrimSpace(start.AccountID)
		if reconnectTarget != "" {
			acct, acctErr := agent.GetProviderAccount(owner, reconnectTarget)
			if acctErr != nil || acct == nil || acct.Legacy || !acct.IsCodexSubscription() {
				respondJSONError(w, http.StatusNotFound, "This Codex account is no longer available.")
				return
			}
			if acct.State != "login_required" && acct.State != "unavailable" {
				respondJSONError(w, http.StatusConflict, "This Codex account is still signed in. Use Check connection instead.")
				return
			}
		}
	}
	s.codexDeviceMu.Lock()
	job := s.codexDeviceJobs[owner]
	if r.Method == http.MethodPost && chi.URLParam(r, "loginID") == "" {
		now := time.Now()
		for id, candidate := range s.codexDeviceJobs {
			candidate.mu.Lock()
			expired := now.After(candidate.status.ExpiresAt.Add(5 * time.Minute))
			candidate.mu.Unlock()
			if expired {
				delete(s.codexDeviceJobs, id)
			}
		}
		if job != nil {
			job.mu.Lock()
			if codexDevicePending(job.status.State) {
				stale := now.After(job.status.ExpiresAt)
				if !stale && job.reconnectAccountID == reconnectTarget {
					status := job.status
					job.mu.Unlock()
					s.codexDeviceMu.Unlock()
					respondJSON(w, http.StatusOK, status)
					return
				}
				// Starting a sign-in is an explicit owner action aimed at a
				// specific outcome. An unfinished sign-in for a different
				// target (or one past its expiry) must not hold the owner's
				// single sign-in slot hostage: the reconnect panel cannot
				// even display that job, so a hard conflict stranded the
				// owner until the job aged out. Cancel it and let the new
				// sign-in take the slot.
				job.status.State = "cancelled"
				job.status.UserCode = ""
				job.cancel()
			}
			job.mu.Unlock()
		}
		if len(s.codexDeviceJobs) >= 100 && job == nil {
			s.codexDeviceMu.Unlock()
			respondJSONError(w, 429, "Too many Codex sign-ins. Try again later.")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		status := codexDeviceStatus{ID: db.GenerateUUID(), State: "starting", ExpiresAt: now.Add(15 * time.Minute), AccountID: reconnectTarget}
		job = &codexDeviceJob{status: status, cancel: cancel, reconnectAccountID: reconnectTarget}
		if s.codexDeviceJobs == nil {
			s.codexDeviceJobs = make(map[string]*codexDeviceJob)
		}
		s.codexDeviceJobs[owner] = job
		s.codexDeviceMu.Unlock()
		go runCodexDeviceJob(ctx, owner, job)
		respondJSON(w, http.StatusOK, status)
		return
	}
	s.codexDeviceMu.Unlock()
	if job == nil {
		respondJSONError(w, http.StatusNotFound, "Start a Codex sign-in from Settings.")
		return
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	if id := chi.URLParam(r, "loginID"); id != "" && job.status.ID != id {
		respondJSONError(w, http.StatusNotFound, "This sign-in is no longer active.")
		return
	}
	if r.Method == http.MethodPost && codexDevicePending(job.status.State) {
		job.status.State = "cancelled"
		job.status.UserCode = ""
		job.cancel()
	}
	respondJSON(w, http.StatusOK, job.status)
}

func runCodexDeviceJob(ctx context.Context, owner string, job *codexDeviceJob) {
	defer job.cancel()
	err := agent.RunCodexDeviceLogin(ctx, func(code string) {
		job.mu.Lock()
		defer job.mu.Unlock()
		if ctx.Err() == nil && codexDevicePending(job.status.State) {
			job.status.UserCode = code
			job.status.VerificationURL = agent.CodexDeviceVerificationURL
			job.status.State = "awaiting_authorization"
		}
	}, func(auth []byte) error {
		job.mu.Lock()
		defer job.mu.Unlock()
		if ctx.Err() != nil || !codexDevicePending(job.status.State) {
			return context.Canceled
		}
		var account *agent.ProviderAccount
		var err error
		if job.reconnectAccountID != "" {
			account, err = agent.ReplaceCodexSubscription(owner, job.reconnectAccountID, auth)
		} else {
			account, err = agent.SaveCodexSubscription(owner, auth)
		}
		if err != nil {
			return errors.New("Could not protect the Codex sign-in. Try again.")
		}
		job.status.State = "connected"
		job.status.AccountID = account.ID
		job.status.UserCode = ""
		return nil
	})
	if err != nil {
		job.mu.Lock()
		defer job.mu.Unlock()
		if !codexDevicePending(job.status.State) {
			return
		}
		job.status.State = "failed"
		job.status.Error = err.Error()
		job.status.UserCode = ""
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			job.status.State = "expired"
			job.status.Error = "Codex sign-in expired. Start again."
		}
	}
}

func (s *Server) cancelCodexDeviceJobs() {
	s.codexDeviceMu.Lock()
	defer s.codexDeviceMu.Unlock()
	for _, job := range s.codexDeviceJobs {
		job.mu.Lock()
		if codexDevicePending(job.status.State) {
			job.status.State = "cancelled"
			job.status.UserCode = ""
			job.cancel()
		}
		job.mu.Unlock()
	}
}

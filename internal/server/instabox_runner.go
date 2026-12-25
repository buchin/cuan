package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
)

const instaboxAPI = "https://api.instabox.sh/v1"

var (
	instaboxMachineID = regexp.MustCompile(`^m_[a-z0-9]{10,64}$`)
	errInstaboxBusy   = errors.New("runner busy")
	errInstaboxState  = errors.New("unsupported machine state")
	errInstaboxKey    = errors.New("Instabox management key unavailable")
)

type instaboxMachine struct {
	Name        string `json:"name"`
	State       string `json:"state"`
	OperationID string `json:"operationId"`
	Suspendable *bool  `json:"suspendable"`
}

type instaboxRunnerStatus struct {
	Configured bool   `json:"configured"`
	Name       string `json:"name,omitempty"`
	State      string `json:"state,omitempty"`
	Changing   bool   `json:"changing,omitempty"`
	Runner     string `json:"runner,omitempty"`
	CanPause   bool   `json:"can_pause,omitempty"`
	CanWake    bool   `json:"can_wake,omitempty"`
}

type instaboxAPIError struct {
	status int
	code   string
}

func (e *instaboxAPIError) Error() string { return "Instabox rejected the request" }

type instaboxClient struct {
	base, key string
	client    *http.Client
}

func (c instaboxClient) request(ctx context.Context, method, path string, result any) error {
	return c.requestJSON(ctx, method, path, nil, result)
}

func (c instaboxClient) requestJSON(ctx context.Context, method, path string, payload, result any) error {
	var bodyReader io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.key)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodPost {
		req.Header.Set("Idempotency-Key", db.GenerateUUID())
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body := io.LimitReader(resp.Body, 1<<20)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if result == nil {
			return nil
		}
		return json.NewDecoder(body).Decode(result)
	}
	var rejected struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.NewDecoder(body).Decode(&rejected); err != nil {
		return &instaboxAPIError{status: resp.StatusCode}
	}
	return &instaboxAPIError{status: resp.StatusCode, code: rejected.Error.Code}
}

func (c instaboxClient) machine(ctx context.Context, path string) (instaboxMachine, error) {
	var machine instaboxMachine
	err := c.request(ctx, http.MethodGet, path, &machine)
	return machine, err
}

func (s *Server) instaboxLifecycleConfigured() bool {
	return s.db != nil && s.cfg.PreferredCodeRunnerID != "" && instaboxMachineID.MatchString(s.cfg.InstaboxMachineID)
}

func (s *Server) instaboxLifecycleClient(ctx context.Context) (instaboxClient, error) {
	settings, err := s.GetInstaboxSettings(ctx)
	if err != nil {
		return instaboxClient{}, err
	}
	endpoint, err := url.Parse(settings.EndpointURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host != "api.instabox.sh" ||
		endpoint.User != nil || !strings.HasPrefix(settings.APIKey, "ibk_") {
		return instaboxClient{}, errInstaboxKey
	}
	return instaboxClient{base: instaboxAPI, key: settings.APIKey, client: &http.Client{
		Timeout: 6 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

func (s *Server) handleInstaboxRunner(w http.ResponseWriter, r *http.Request) {
	if !s.instaboxLifecycleConfigured() {
		respondJSON(w, http.StatusOK, instaboxRunnerStatus{})
		return
	}
	client, err := s.instaboxLifecycleClient(r.Context())
	if err != nil {
		writeInstaboxRunnerError(w, err)
		return
	}
	machine, err := client.machine(r.Context(), "/machines/"+s.cfg.InstaboxMachineID)
	if err != nil {
		writeInstaboxRunnerError(w, err)
		return
	}
	info, err := s.runnerSvc.GetRunner(r.Context(), s.cfg.PreferredCodeRunnerID)
	if err != nil && !errors.Is(err, runner.ErrRunnerNotFound) {
		writeInstaboxRunnerError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, describeInstaboxRunner(machine, info))
}

func describeInstaboxRunner(m instaboxMachine, info *runner.RunnerInfo) instaboxRunnerStatus {
	result := instaboxRunnerStatus{Configured: true, Name: m.Name, State: m.State, Runner: "offline",
		Changing: m.OperationID != "" || m.State == "starting" || m.State == "suspending" || m.State == "resuming" || m.State == "stopping"}
	if info != nil {
		switch {
		case info.ClaimsPaused:
			result.Runner = "paused"
		case time.Since(info.LastHeartbeatAt) <= 30*time.Second:
			result.Runner = info.Status
		}
	}
	result.CanPause = !result.Changing && m.State == "running" && result.Runner == "idle" && (m.Suspendable == nil || *m.Suspendable)
	result.CanWake = !result.Changing && (m.State == "suspended" || m.State == "stopped" || (m.State == "running" && result.Runner == "paused"))
	return result
}

func (s *Server) handleInstaboxRunnerAction(w http.ResponseWriter, r *http.Request) {
	action := chi.URLParam(r, "action")
	if !s.instaboxLifecycleConfigured() || (action != "pause" && action != "wake") {
		respondJSONError(w, http.StatusNotFound, "Kontrol runner Instabox belum tersedia.")
		return
	}
	client, err := s.instaboxLifecycleClient(r.Context())
	if err != nil {
		writeInstaboxRunnerError(w, err)
		return
	}
	// Finish updating local claim admission if the browser disconnects after
	// the provider may already have accepted the operation.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 16*time.Second)
	defer cancel()
	path := "/machines/" + s.cfg.InstaboxMachineID
	err = runner.NewDBStore(s.db).UpdateClaimPause(ctx, s.cfg.PreferredCodeRunnerID, func(paused, busy bool) (bool, error) {
		return changeInstaboxRunner(ctx, client, path, action, paused, busy)
	})
	if err != nil {
		writeInstaboxRunnerError(w, err)
		return
	}
	respondJSON(w, http.StatusAccepted, map[string]any{"accepted": true})
}

func (s *Server) handleInstaboxRunnerExec(w http.ResponseWriter, r *http.Request) {
	if !s.instaboxLifecycleConfigured() {
		respondJSONError(w, http.StatusNotFound, "Kontrol runner Instabox belum tersedia.")
		return
	}
	var body struct {
		Cmd string `json:"cmd"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body); err != nil {
		respondJSONError(w, http.StatusBadRequest, "Format perintah tidak valid.")
		return
	}
	cmd := strings.TrimSpace(body.Cmd)
	if cmd == "" || len(cmd) > 16*1024 {
		respondJSONError(w, http.StatusBadRequest, "Perintah wajib diisi (maks 16 KiB).")
		return
	}
	client, err := s.instaboxLifecycleClient(r.Context())
	if err != nil {
		writeInstaboxRunnerError(w, err)
		return
	}
	client.client = &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	var result map[string]any
	if err := client.requestJSON(ctx, http.MethodPost, "/machines/"+s.cfg.InstaboxMachineID+"/exec", map[string]string{"cmd": cmd}, &result); err != nil {
		writeInstaboxRunnerError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, result)
}

func changeInstaboxRunner(ctx context.Context, client instaboxClient, path, action string, paused, busy bool) (bool, error) {
	if action == "pause" && busy {
		return paused, errInstaboxBusy
	}
	machine, err := client.machine(ctx, path)
	if err != nil {
		return paused, err
	}
	if machine.OperationID != "" {
		return paused, errInstaboxState
	}
	if action == "pause" {
		if machine.State == "suspended" {
			return true, nil
		}
		if machine.State != "running" || (machine.Suspendable != nil && !*machine.Suspendable) {
			return paused, errInstaboxState
		}
		// Retain the claim fence even when a lost HTTP response leaves the
		// provider's decision unknown. Wake can safely clear it.
		err := client.request(ctx, http.MethodPost, path+"/suspend", nil)
		var rejected *instaboxAPIError
		if errors.As(err, &rejected) && rejected.status >= 400 && rejected.status < 500 && rejected.code != "operation_conflict" {
			return paused, err
		}
		return true, err
	}
	switch machine.State {
	case "running":
		return false, nil
	case "suspended", "stopped":
		method := "resume"
		if machine.State == "stopped" {
			method = "start"
		}
		err := client.request(ctx, http.MethodPost, path+"/"+method, nil)
		return paused && err != nil, err
	default:
		return paused, errInstaboxState
	}
}

func writeInstaboxRunnerError(w http.ResponseWriter, err error) {
	status, message := http.StatusBadGateway, "Status sandbox Instabox belum bisa dikonfirmasi. Cek status untuk mencoba lagi."
	var upstream *instaboxAPIError
	switch {
	case errors.Is(err, errInstaboxBusy), errors.Is(err, runner.ErrRunnerClaimLocked):
		status, message = http.StatusConflict, "Runner sedang mengambil atau menjalankan pekerjaan. Coba lagi saat idle."
	case errors.Is(err, errInstaboxState):
		status, message = http.StatusConflict, "Sandbox belum siap untuk tindakan ini. Cek status dan coba lagi."
	case errors.Is(err, runner.ErrRunnerNotFound):
		status, message = http.StatusConflict, "Runner belum pernah terhubung ke Cuan."
	case errors.Is(err, errInstaboxKey):
		status, message = http.StatusBadRequest, "Simpan kunci API Instabox untuk mengelola sandbox."
	case errors.As(err, &upstream):
		switch {
		case upstream.code == "machine_cooldown":
			status, message = http.StatusConflict, "Instabox sedang dalam masa tunggu. Coba bangunkan lagi nanti."
		case upstream.status == http.StatusUnauthorized || upstream.status == http.StatusForbidden:
			status, message = http.StatusBadRequest, "Periksa kunci API Instabox dan izin baca serta kelola mesin."
		case upstream.status == http.StatusNotFound:
			status, message = http.StatusNotFound, "Sandbox yang dikonfigurasi tidak ditemukan di akun Instabox ini."
		}
	}
	respondJSONError(w, status, message)
}

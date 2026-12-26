package runner

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

// A detached worker task owns its attempt but historically did not own its
// server lease. The supervisor's heartbeat is what carried ActiveAttemptIDs
// into RenewLeaseWithActivity, and the detached worker only ever wrote its
// local registry heartbeat file. Survival across a deploy therefore relied on
// the replacement supervisor adopting the worker by PID and renewing the lease
// inside the lease window. When adoption missed that window the server recorded
// "Runner heartbeat lost and lease expired" while the agent was still working
// (production: exit 137 attempts finishing seconds after a release switch).
//
// Keeping the lease alive from the worker itself removes that dependency. The
// worker still does not extend its own execution deadline: the deadline is a
// policy ceiling the supervisor owns, and a worker that granted itself more
// time would be able to outrun it. Only the lease is renewed, so the attempt is
// never declared dead while its process is genuinely alive.
func (r *Runner) startOwnLeaseKeepAlive(ctx context.Context, attemptID string) func() {
	return r.startOwnLeaseKeepAliveWithSignal(ctx, attemptID, nil)
}

// startOwnLeaseKeepAliveWithSignal runs the self-renewal loop until stop is
// called. onCancel receives the attempt id when the server asks for it to stop,
// so a worker without a supervisor can still honour a cancellation directive.
func (r *Runner) startOwnLeaseKeepAliveWithSignal(ctx context.Context, attemptID string, onCancel func(string)) func() {
	if r == nil || attemptID == "" || r.baseURL == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() {
		defer close(done)
		ticker := time.NewTicker(heartbeatInterval)
		defer ticker.Stop()

		// Report immediately: a worker that just started is inside the lease
		// window its claim established, but an adopted or orphaned worker may
		// already be close to expiry.
		r.sendOwnLeaseHeartbeat(loopCtx, attemptID, onCancel)
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				r.sendOwnLeaseHeartbeat(loopCtx, attemptID, onCancel)
			}
		}
	}()

	return func() {
		cancel()
		<-done
	}
}

// sendOwnLeaseHeartbeat renews exactly this attempt's lease. It carries only the
// worker's own attempt id so it can never renew or cancel a sibling attempt that
// belongs to another process.
func (r *Runner) sendOwnLeaseHeartbeat(ctx context.Context, attemptID string, onCancel func(string)) {
	hbCtx, cancel := context.WithTimeout(ctx, r.heartbeatDeadline())
	defer cancel()

	resp, err := r.doRequest(hbCtx, http.MethodPost, "/api/v1/runner/heartbeat", HeartbeatRequest{
		RunnerID:         r.cfg.RunnerID,
		CurrentAttemptID: attemptID,
		ActiveAttemptIDs: []string{attemptID},
	})
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// A rejected heartbeat renews nothing. Log it so lease loss is visible
		// rather than dying silently with exit 137.
		log.Printf("[Worker %s] own-lease heartbeat rejected for attempt %s: HTTP %d", r.cfg.RunnerID, attemptID, resp.StatusCode)
		return
	}

	var out HeartbeatResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return
	}
	if onCancel == nil {
		return
	}
	for _, id := range out.CanceledAttemptIDs {
		if id == attemptID {
			onCancel(id)
			return
		}
	}
	if out.ShouldCancel {
		onCancel(attemptID)
	}
}

package runner

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

func (r *Runner) publishRemoteTerminalWatch(ctx context.Context, session *terminal.Session, item *task.Task, attempt *task.TaskAttempt) {
	endpoint, err := url.Parse(r.baseURL + "/api/v1/runner/attempts/" + url.PathEscape(attempt.ID) + "/terminal-watch")
	if err != nil {
		return
	}
	switch endpoint.Scheme {
	case "https":
		endpoint.Scheme = "wss"
	case "http":
		endpoint.Scheme = "ws"
	default:
		return
	}
	query := endpoint.Query()
	query.Set("task_id", item.ID)
	query.Set("runner_id", r.cfg.RunnerID)
	endpoint.RawQuery = query.Encode()
	header := http.Header{"X-Runner-Token": []string{r.cfg.RunnerToken}}
	delay := 2 * time.Second
	for {
		started := time.Now()
		_ = terminal.PublishRemoteWatch(ctx, endpoint.String(), header, session)
		if time.Since(started) >= 15*time.Second {
			delay = 2 * time.Second
		}
		retry := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			retry.Stop()
			return
		case <-retry.C:
			delay = min(2*delay, 20*time.Second)
		}
	}
}

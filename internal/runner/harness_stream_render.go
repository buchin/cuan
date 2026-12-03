package runner

import (
	"encoding/json"
	"strings"
)

// renderHarnessStreamLine turns one NDJSON line from a harness event stream into
// terminal text a human can follow.
//
// CommandCode's `--output-format json` emits one event per line:
//
//	{"type":"event","event":{"type":"run_start","sessionId":"..."}}
//	{"type":"event","event":{"type":"model_request_start","model":"..."}}
//	{"type":"event","event":{"type":"text_delta","delta":"probe-ok"}}
//	{"type":"event","event":{"type":"turn_end","turnNumber":1}}
//	{"type":"result","subtype":"success","durationMs":1624,"finalText":"probe-ok"}
//
// Printing these verbatim would put raw JSON in the terminal. Anything this
// function cannot classify is still shown, because losing harness output is worse
// than showing it unpolished.
func renderHarnessStreamLine(line string) (rendered string, streamedText bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return "", false
	}
	if !strings.HasPrefix(trimmed, "{") {
		// Non-JSON chatter from the CLI (warnings, install notices) is already
		// readable; pass it through untouched.
		return trimmed, false
	}
	var envelope struct {
		Type   string          `json:"type"`
		Event  json.RawMessage `json:"event"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(trimmed), &envelope); err != nil {
		return "> " + trimmed, false
	}

	switch envelope.Type {
	case "result":
		// The final line restates the whole answer, which the deltas already
		// streamed. Suppress it so the terminal does not print everything twice.
		return "", false
	case "event":
		var event struct {
			Type      string `json:"type"`
			Delta     string `json:"delta"`
			Model     string `json:"model"`
			Turn      int    `json:"turnNumber"`
			HadTools  bool   `json:"hadToolCalls"`
			StopCause string `json:"stopReason"`
		}
		if err := json.Unmarshal(envelope.Event, &event); err != nil {
			return "> " + strings.TrimSpace(string(envelope.Event)), false
		}
		switch event.Type {
		case "text_delta":
			if event.Delta == "" {
				return "", false
			}
			return event.Delta, true
		case "model_request_start":
			if event.Model == "" {
				return "", false
			}
			return "model: " + event.Model, false
		case "turn_start":
			return "\n— turn " + itoa(event.Turn) + " —", false
		case "turn_end":
			if event.HadTools {
				return "— end of turn " + itoa(event.Turn) + " (tools ran) —", false
			}
			return "— end of turn " + itoa(event.Turn) + " —", false
		case "message_start", "message_end", "message_update", "model_trace",
			"model_request_end", "run_start", "run_end":
			// Structural bookkeeping with no readable content of its own.
			return "", false
		}
		return "", false
	}
	return "> " + trimmed, false
}

func itoa(v int) string {
	if v == 0 {
		return "?"
	}
	var digits []byte
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	return string(digits)
}

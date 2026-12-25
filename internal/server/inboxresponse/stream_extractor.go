package inboxresponse

import (
	"strings"
	"sync"
)

// StreamReplyExtractor extracts the "reply" string progressively from a
// streaming JSON object, or passes through plain text deltas if the response is
// not structured JSON.
type StreamReplyExtractor struct {
	mu       sync.Mutex
	buffer   string
	inReply  bool
	escape   bool
	finished bool
	isPlain  bool
	emitted  bool
}

// NewStreamReplyExtractor returns a ready-to-use streaming reply extractor.
func NewStreamReplyExtractor() *StreamReplyExtractor {
	return &StreamReplyExtractor{}
}

// HasEmitted reports whether at least one non-empty delta has been emitted.
func (e *StreamReplyExtractor) HasEmitted() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.emitted
}

// Feed consumes the next stream chunk and returns newly extractable reply text.
func (e *StreamReplyExtractor) Feed(chunk string) string {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.finished || len(chunk) == 0 {
		return ""
	}
	e.buffer += chunk

	if e.isPlain {
		out := e.buffer
		e.buffer = ""
		if len(out) > 0 {
			e.emitted = true
		}
		return out
	}

	if !e.inReply {
		idx := strings.Index(e.buffer, `"reply"`)
		if idx == -1 {
			trimmed := strings.TrimLeft(e.buffer, " \t\r\n")
			if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "```") || strings.HasPrefix("```", trimmed) {
				return ""
			}
			if len(trimmed) > 0 {
				e.isPlain = true
				out := e.buffer
				e.buffer = ""
				if len(out) > 0 {
					e.emitted = true
				}
				return out
			}
			return ""
		}

		afterKey := e.buffer[idx+7:]
		colonIdx := strings.IndexByte(afterKey, ':')
		if colonIdx == -1 {
			return ""
		}
		afterColon := afterKey[colonIdx+1:]
		quoteIdx := strings.IndexByte(afterColon, '"')
		if quoteIdx == -1 {
			return ""
		}

		e.inReply = true
		contentStart := idx + 7 + colonIdx + 1 + quoteIdx + 1
		e.buffer = e.buffer[contentStart:]
	}

	var sb strings.Builder
	i := 0
	for i < len(e.buffer) {
		ch := e.buffer[i]

		if e.escape {
			e.escape = false
			switch ch {
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case '"':
				sb.WriteByte('"')
			case '\\':
				sb.WriteByte('\\')
			default:
				sb.WriteByte(ch)
			}
			i++
			continue
		}

		if ch == '\\' {
			if i == len(e.buffer)-1 {
				e.buffer = "\\"
				out := sb.String()
				if len(out) > 0 {
					e.emitted = true
				}
				return out
			}
			e.escape = true
			i++
			continue
		}

		if ch == '"' {
			e.finished = true
			e.buffer = ""
			break
		}

		sb.WriteByte(ch)
		i++
	}

	if !e.finished {
		e.buffer = ""
	}
	out := sb.String()
	if len(out) > 0 {
		e.emitted = true
	}
	return out
}

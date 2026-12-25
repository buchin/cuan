package server

import "github.com/buchin/cuan/internal/server/inboxresponse"

type streamReplyExtractor = inboxresponse.StreamReplyExtractor

func newStreamReplyExtractor() *streamReplyExtractor {
	return inboxresponse.NewStreamReplyExtractor()
}

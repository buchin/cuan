package server

import "github.com/buchin/cuan/internal/server/inboxreview"

func reviewableTextMediaType(value string) bool {
	return inboxreview.ReviewableTextMediaType(value)
}

func reviewTextExcerpt(path string, budget int) (text, scope string, err error) {
	return inboxreview.ReviewTextExcerpt(path, budget)
}

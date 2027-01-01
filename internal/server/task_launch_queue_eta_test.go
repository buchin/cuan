package server

import (
	"testing"
	"time"
)

func TestFormatQuotaRetryETA(t *testing.T) {
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		delta time.Duration
		isID  bool
		want  string
	}{
		{30 * time.Second, true, "sebentar lagi"},
		{30 * time.Second, false, "shortly"},
		{12 * time.Minute, true, "sekitar 12 menit lagi"},
		{12 * time.Minute, false, "in about 12 min"},
		{95 * time.Minute, true, "sekitar 2 jam lagi"},
		{95 * time.Minute, false, "in about 2h"},
	}
	for _, tc := range cases {
		if got := formatQuotaRetryETA(now.Add(tc.delta), now, tc.isID); got != tc.want {
			t.Fatalf("formatQuotaRetryETA(%v, isID=%v) = %q, want %q", tc.delta, tc.isID, got, tc.want)
		}
	}
}

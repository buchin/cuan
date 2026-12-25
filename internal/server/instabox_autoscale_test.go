package server

import (
	"testing"
	"time"
)

func TestDecideInstaboxAutoscale(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	t.Run("wakes suspended runner on burst queue", func(t *testing.T) {
		action, idle := decideInstaboxAutoscale(instaboxAutoscaleInput{
			MachineState:        "suspended",
			QueuedOrActiveTasks: 2,
		}, now.Add(-20*time.Minute), time.Time{}, now)
		if action != "wake" || !idle.IsZero() {
			t.Fatalf("got action=%q idle=%v, want wake and zero idle", action, idle)
		}
	})

	t.Run("wakes suspended runner on worker memory pressure", func(t *testing.T) {
		action, _ := decideInstaboxAutoscale(instaboxAutoscaleInput{
			MachineState:        "stopped",
			QueuedOrActiveTasks: 1,
			LocalWorkerPct:      88.5,
		}, time.Time{}, time.Time{}, now)
		if action != "wake" {
			t.Fatalf("got action=%q, want wake", action)
		}
	})

	t.Run("single calm task keeps runner suspended", func(t *testing.T) {
		action, idle := decideInstaboxAutoscale(instaboxAutoscaleInput{
			MachineState:        "suspended",
			QueuedOrActiveTasks: 1,
			LocalWorkerPct:      45.0,
		}, time.Time{}, time.Time{}, now)
		if action != "" || !idle.IsZero() {
			t.Fatalf("got action=%q idle=%v, want empty action and zero idle", action, idle)
		}
	})

	t.Run("starts idle clock when running with zero tasks", func(t *testing.T) {
		action, idle := decideInstaboxAutoscale(instaboxAutoscaleInput{
			MachineState: "running",
		}, time.Time{}, time.Time{}, now)
		if action != "" || !idle.Equal(now) {
			t.Fatalf("got action=%q idle=%v, want empty action and idle=now", action, idle)
		}
	})

	t.Run("pauses running runner after idle window", func(t *testing.T) {
		action, _ := decideInstaboxAutoscale(instaboxAutoscaleInput{
			MachineState: "running",
		}, now.Add(-16*time.Minute), time.Time{}, now)
		if action != "pause" {
			t.Fatalf("got action=%q, want pause", action)
		}
	})

	t.Run("respects cooldown against flapping", func(t *testing.T) {
		action, _ := decideInstaboxAutoscale(instaboxAutoscaleInput{
			MachineState:        "suspended",
			QueuedOrActiveTasks: 3,
		}, time.Time{}, now.Add(-2*time.Minute), now)
		if action != "" {
			t.Fatalf("got action=%q during cooldown, want empty", action)
		}
	})

	t.Run("never pauses while runner is busy", func(t *testing.T) {
		action, idle := decideInstaboxAutoscale(instaboxAutoscaleInput{
			MachineState: "running",
			RunnerBusy:   true,
		}, now.Add(-30*time.Minute), time.Time{}, now)
		if action != "" || !idle.IsZero() {
			t.Fatalf("got action=%q idle=%v, want empty action and reset idle", action, idle)
		}
	})
}

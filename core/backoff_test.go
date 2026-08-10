// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"testing"
	"time"
)

// Reconnection used to sleep a flat five seconds from a package-level var, so
// a fleet that dropped together came back together.
func TestBackoffGrowsAndCapsAtMax(t *testing.T) {
	b := Backoff{Min: 100 * time.Millisecond, Max: time.Second, Factor: 2, Jitter: 0}

	want := []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		time.Second,
		time.Second,
	}
	for attempt, w := range want {
		if got := b.Delay(attempt, 0); got != w {
			t.Errorf("Delay(%d) = %s, want %s", attempt, got, w)
		}
	}
}

// math.Pow overflows to +Inf long before a real retry loop gives up, and an
// infinite delay converted to a Duration is nonsense.
func TestBackoffSurvivesOverflow(t *testing.T) {
	b := Backoff{Min: time.Second, Max: 30 * time.Second, Factor: 10}

	if got := b.Delay(500, 0); got != 30*time.Second {
		t.Fatalf("Delay(500) = %s, want the 30s cap", got)
	}
}

func TestBackoffJitterSubtractsWithinBounds(t *testing.T) {
	b := Backoff{Min: time.Second, Max: time.Second, Factor: 1, Jitter: 0.2}

	tests := []struct {
		name string
		rnd  float64
		want time.Duration
	}{
		{"no jitter drawn", 0, time.Second},
		{"full jitter drawn", 1, 800 * time.Millisecond},
		{"rnd above range clamps", 5, 800 * time.Millisecond},
		{"rnd below range clamps", -5, time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := b.Delay(0, tc.rnd); got != tc.want {
				t.Fatalf("Delay(0, %v) = %s, want %s", tc.rnd, got, tc.want)
			}
		})
	}
}

// A zero Backoff reaches Delay whenever someone builds a Connection without
// naming one, so it has to behave rather than return zero and spin.
func TestZeroBackoffIsUsable(t *testing.T) {
	var b Backoff

	if got := b.Delay(0, 0); got != DefaultBackoff().Min {
		t.Fatalf("zero-value Delay(0) = %s, want %s", got, DefaultBackoff().Min)
	}
}

func TestBackoffNormalisesContradictoryFields(t *testing.T) {
	// Max below Min would otherwise produce a delay shorter than the floor.
	b := Backoff{Min: time.Second, Max: time.Millisecond, Factor: 2}

	if got := b.Delay(5, 0); got != time.Second {
		t.Fatalf("Delay(5) = %s, want the Min floor of 1s", got)
	}
}

// The old sleep could not be interrupted, which is why the consume loop had no
// way to stop.
func TestBackoffWaitReturnsWhenTheContextIsDone(t *testing.T) {
	b := Backoff{Min: time.Hour, Max: time.Hour, Factor: 1}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	if err := b.Wait(ctx, 0); err == nil {
		t.Fatal("Wait returned nil on a cancelled context")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Wait slept %s despite a cancelled context", elapsed)
	}
}

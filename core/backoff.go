// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"math"
	"math/rand/v2"
	"time"
)

// Backoff is the delay schedule between redial attempts.
//
// Reconnection used to sleep a flat five seconds held in a package-level var.
// Flat means every consumer in every process wakes at the same instant after a
// broker restart — a thundering herd arriving exactly when the broker is least
// able to absorb it. The var meant that changing the delay raced with whatever
// was already sleeping on it.
type Backoff struct {
	Min    time.Duration
	Max    time.Duration
	Factor float64

	// Jitter is the fraction of each delay that is randomised away, 0..1. At
	// 0.2, a one second delay lands somewhere in [800ms, 1s], so a fleet that
	// dropped together does not come back together.
	Jitter float64
}

// DefaultBackoff is the schedule used by anything not given one.
//
// A function, not a var: a mutable package-level default is shared global
// state that races with whatever is already sleeping on it, which is exactly
// why the old ReconnectDelay had to go.
func DefaultBackoff() Backoff {
	return Backoff{
		Min:    500 * time.Millisecond,
		Max:    30 * time.Second,
		Factor: 2,
		Jitter: 0.2,
	}
}

func (b Backoff) withDefaults() Backoff {
	if b.Min <= 0 {
		b.Min = DefaultBackoff().Min
	}
	if b.Max <= 0 {
		b.Max = DefaultBackoff().Max
	}
	if b.Max < b.Min {
		b.Max = b.Min
	}
	if b.Factor < 1 {
		b.Factor = DefaultBackoff().Factor
	}
	if b.Jitter < 0 {
		b.Jitter = 0
	}
	if b.Jitter > 1 {
		b.Jitter = 1
	}
	return b
}

// Delay returns the delay for a zero-based attempt number.
//
// rnd is the randomness to apply, in [0,1); it is a parameter rather than a
// call into the rand package so that the schedule can be asserted on.
func (b Backoff) Delay(attempt int, rnd float64) time.Duration {
	b = b.withDefaults()
	if attempt < 0 {
		attempt = 0
	}

	d := float64(b.Min) * math.Pow(b.Factor, float64(attempt))
	if math.IsInf(d, 0) || d > float64(b.Max) {
		d = float64(b.Max)
	}

	switch {
	case rnd < 0:
		rnd = 0
	case rnd > 1:
		rnd = 1
	}
	d -= d * b.Jitter * rnd

	if d < 0 {
		return 0
	}
	return time.Duration(d)
}

// Wait sleeps for the attempt's delay, or returns early if ctx is done.
//
// The context is what makes a redial loop stoppable: the old loop slept
// unconditionally and could not be interrupted.
func (b Backoff) Wait(ctx context.Context, attempt int) error {
	d := b.Delay(attempt, rand.Float64())
	if d <= 0 {
		return ctx.Err()
	}

	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

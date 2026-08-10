// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"testing"
	"time"

	"github.com/gsoultan/kelinci/core"
)

// x-max-age wants a number with a unit suffix. A bare number is rejected, and
// zero would mean "keep forever" — the opposite of what was asked.
func TestEncodeMaxAge(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want string
	}{
		{"zero means unset", 0, ""},
		{"negative means unset", -time.Hour, ""},
		{"sub-second rounds up to the smallest unit", 500 * time.Millisecond, "1s"},
		{"seconds", 30 * time.Second, "30s"},
		{"ninety seconds is not a whole minute", 90 * time.Second, "90s"},
		{"minutes", 5 * time.Minute, "5m"},
		{"ninety minutes is not a whole hour", 90 * time.Minute, "90m"},
		{"hours", 6 * time.Hour, "6h"},
		{"a day is expressed in days", 24 * time.Hour, "1D"},
		{"a week is expressed in days", 7 * 24 * time.Hour, "7D"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := encodeMaxAge(tc.in); got != tc.want {
				t.Fatalf("encodeMaxAge(%s) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// A stream is a queue with x-queue-type=stream. Getting these wrong produces a
// classic queue that behaves nothing like a log.
func TestStreamDeclarationRendersTheQueueArguments(t *testing.T) {
	d := streamDeclarationOf(core.StreamSpec{
		Name:           "events",
		MaxAge:         7 * 24 * time.Hour,
		MaxLengthBytes: 20 << 30,
		SegmentBytes:   500 << 20,
	})

	if d.Name != "events" {
		t.Errorf("name = %q", d.Name)
	}
	// The broker rejects a stream that is not durable, or that is exclusive or
	// auto-delete, so these are fixed and must come out right.
	if !d.Durable {
		t.Error("stream rendered as non-durable")
	}
	if d.Exclusive || d.AutoDelete {
		t.Error("stream rendered as exclusive or auto-delete")
	}

	want := map[string]any{
		argQueueType:   queueTypeStream,
		argMaxAge:      "7D",
		argMaxLenBytes: int64(20 << 30),
		argSegmentSize: int64(500 << 20),
	}
	for k, w := range want {
		if got := d.Args[k]; got != w {
			t.Errorf("args[%q] = %v (%T), want %v (%T)", k, got, got, w, w)
		}
	}
}

func TestStreamDeclarationOmitsUnsetRetention(t *testing.T) {
	d := streamDeclarationOf(core.StreamSpec{Name: "events"})

	if d.Args[argQueueType] != queueTypeStream {
		t.Fatalf("queue type = %v", d.Args[argQueueType])
	}
	for _, k := range []string{argMaxAge, argMaxLenBytes, argSegmentSize} {
		if _, ok := d.Args[k]; ok {
			t.Errorf("args carried %q when it was never set", k)
		}
	}
}

// Rendering a spec must not reach into the map the caller still holds.
func TestStreamDeclarationDoesNotMutateCallerArgs(t *testing.T) {
	args := Args{"x-custom": "value"}

	_ = streamDeclarationOf(core.StreamSpec{Name: "events", MaxAge: time.Hour, Args: args})

	if len(args) != 1 {
		t.Fatalf("caller's args grew to %v", args)
	}
	if _, ok := args[argQueueType]; ok {
		t.Fatal("rendering wrote x-queue-type into the caller's map")
	}
}

func TestTopologyIsEmpty(t *testing.T) {
	if !(Topology{}).IsEmpty() {
		t.Error("zero Topology is not reported empty")
	}
	if (Topology{Streams: []core.StreamSpec{{Name: "s"}}}).IsEmpty() {
		t.Error("a topology with a stream is reported empty")
	}
	if (Topology{Bindings: []BindingSpec{{Queue: "q"}}}).IsEmpty() {
		t.Error("a topology with a binding is reported empty")
	}
}

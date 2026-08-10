// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"
	"time"
)

// Each transport renders a StreamOffset in its own wire vocabulary, so what
// core owes them is an unambiguous reading of what the caller asked for.
func TestStreamOffsetReportsWhatWasAskedFor(t *testing.T) {
	ts := time.Date(2026, 8, 10, 9, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		off      StreamOffset
		wantKind OffsetKind
		wantVal  uint64
		wantTime time.Time
	}{
		{"next", OffsetNext(), OffsetKindNext, 0, time.Time{}},
		{"first", OffsetFirst(), OffsetKindFirst, 0, time.Time{}},
		{"last", OffsetLast(), OffsetKindLast, 0, time.Time{}},
		{"absolute", OffsetAt(1234), OffsetKindAbsolute, 1234, time.Time{}},
		{"offset zero is a real position", OffsetAt(0), OffsetKindAbsolute, 0, time.Time{}},
		{"timestamp", OffsetSince(ts), OffsetKindTimestamp, 0, ts},
		{"zero value reads as next", StreamOffset{}, OffsetKindNext, 0, time.Time{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.off.Kind(); got != tc.wantKind {
				t.Errorf("Kind() = %v, want %v", got, tc.wantKind)
			}
			if got := tc.off.Value(); got != tc.wantVal {
				t.Errorf("Value() = %d, want %d", got, tc.wantVal)
			}
			if got := tc.off.Time(); !got.Equal(tc.wantTime) {
				t.Errorf("Time() = %v, want %v", got, tc.wantTime)
			}
		})
	}
}

func TestOffsetKindString(t *testing.T) {
	tests := map[OffsetKind]string{
		OffsetKindNext:      "next",
		OffsetKindFirst:     "first",
		OffsetKindLast:      "last",
		OffsetKindAbsolute:  "absolute",
		OffsetKindTimestamp: "timestamp",
		OffsetKind(200):     "next", // unknown reads as the default
	}
	for kind, want := range tests {
		if got := kind.String(); got != want {
			t.Errorf("OffsetKind(%d).String() = %q, want %q", kind, got, want)
		}
	}
}

func TestStreamOffsetStringIsReadable(t *testing.T) {
	tests := []struct {
		off  StreamOffset
		want string
	}{
		{OffsetNext(), "next"},
		{OffsetFirst(), "first"},
		{OffsetLast(), "last"},
		{OffsetAt(9), "offset(9)"},
	}
	for _, tc := range tests {
		if got := tc.off.String(); got != tc.want {
			t.Errorf("String() = %q, want %q", got, tc.want)
		}
	}
}

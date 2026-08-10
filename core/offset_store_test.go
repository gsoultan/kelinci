// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"sync"
	"testing"
)

func TestMemoryOffsetStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryOffsetStore()

	if _, ok, err := s.Load(ctx, "events", "reader"); err != nil || ok {
		t.Fatalf("Load on an empty store = (%v, %v), want (false, nil)", ok, err)
	}

	if err := s.Save(ctx, "events", "reader", 41); err != nil {
		t.Fatal(err)
	}
	off, ok, err := s.Load(ctx, "events", "reader")
	if err != nil || !ok || off != 41 {
		t.Fatalf("Load = (%d, %v, %v), want (41, true, nil)", off, ok, err)
	}

	// Offset zero is a real position, not an absent one.
	if err := s.Save(ctx, "events", "reader", 0); err != nil {
		t.Fatal(err)
	}
	if off, ok, _ := s.Load(ctx, "events", "reader"); !ok || off != 0 {
		t.Fatalf("Load after saving 0 = (%d, %v), want (0, true)", off, ok)
	}
}

// Offsets are per stream and per consumer; sharing a key would make two
// readers of the same stream skip each other's messages.
func TestMemoryOffsetStoreKeysByStreamAndConsumer(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryOffsetStore()

	for _, k := range []struct{ stream, consumer string }{
		{"events", "a"}, {"events", "b"}, {"audit", "a"},
	} {
		if err := s.Save(ctx, k.stream, k.consumer, 7); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Save(ctx, "events", "a", 99); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		stream, consumer string
		want             uint64
	}{
		{"events", "a", 99},
		{"events", "b", 7},
		{"audit", "a", 7},
	} {
		if off, ok, _ := s.Load(ctx, tc.stream, tc.consumer); !ok || off != tc.want {
			t.Errorf("Load(%q,%q) = (%d, %v), want %d", tc.stream, tc.consumer, off, ok, tc.want)
		}
	}

	if _, ok, _ := s.Load(ctx, "audit", "b"); ok {
		t.Error("a key that was never written came back present")
	}
}

// The store is read by the consume loop and written by the checkpointer.
func TestMemoryOffsetStoreIsConcurrencySafe(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryOffsetStore()

	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = s.Save(ctx, "events", "reader", uint64(i))
		}()
		go func() {
			defer wg.Done()
			_, _, _ = s.Load(ctx, "events", "reader")
		}()
	}
	wg.Wait()
}

// A zero-value store must not panic on first write.
func TestMemoryOffsetStoreZeroValueSaves(t *testing.T) {
	var s MemoryOffsetStore

	if err := s.Save(context.Background(), "events", "reader", 1); err != nil {
		t.Fatal(err)
	}
	if off, ok, _ := s.Load(context.Background(), "events", "reader"); !ok || off != 1 {
		t.Fatalf("Load = (%d, %v)", off, ok)
	}
}

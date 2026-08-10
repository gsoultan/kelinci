// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"sync"
)

// OffsetStore remembers how far a consumer has read into a stream.
//
// Over AMQP 0.9.1 the broker does not track this: x-stream-offset is supplied
// by the client on every basic.consume. So without a store, a consumer that
// reconnects resumes at whatever fixed offset it was configured with — "next"
// skips everything published during the outage, "first" replays the whole
// stream. Auto-reconnect is kelinci's headline feature, which is precisely
// when that bites.
//
// Implementations must be safe for concurrent use.
type OffsetStore interface {
	// Load returns the last checkpointed offset. ok is false when the consumer
	// has never checkpointed, which is not an error.
	Load(ctx context.Context, stream, consumer string) (offset uint64, ok bool, err error)

	// Save checkpoints offset as the last message processed successfully.
	Save(ctx context.Context, stream, consumer string, offset uint64) error
}

// MemoryOffsetStore keeps offsets in memory.
//
// It survives a reconnect, which is the common case, but not a restart. Use it
// when replaying from the configured start offset after a restart is
// acceptable; anything else wants a store backed by Redis, Postgres or a file.
type MemoryOffsetStore struct {
	mu sync.RWMutex
	m  map[string]uint64
}

// NewMemoryOffsetStore returns an empty in-memory store.
func NewMemoryOffsetStore() *MemoryOffsetStore {
	return &MemoryOffsetStore{m: make(map[string]uint64)}
}

// Load returns the last checkpointed offset, and whether there was one.
func (s *MemoryOffsetStore) Load(_ context.Context, stream, consumer string) (uint64, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	off, ok := s.m[stream+"\x00"+consumer]
	return off, ok, nil
}

// Save records offset as the last message processed successfully.
func (s *MemoryOffsetStore) Save(_ context.Context, stream, consumer string, offset uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.m == nil {
		s.m = make(map[string]uint64)
	}
	s.m[stream+"\x00"+consumer] = offset
	return nil
}

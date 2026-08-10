// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

// Package kelinci is a RabbitMQ client that reconnects, re-declares its
// topology, waits for the broker to confirm what it publishes, and stops when
// told to.
//
// This package is the AMQP 0.9.1 transport, and the one most services want.
// Streams work here too, declared as queues with x-queue-type=stream, which
// needs no plugin. The native stream protocol lives in kelinci/stream.
//
// The vocabulary — messages, handlers, offsets, errors — lives in
// kelinci/core, which imports nothing outside the standard library, so that a
// transport never has to depend on another transport to say "message". It is
// re-exported here as aliases, not wrappers: kelinci.Message and core.Message
// are one type, and a handler written against either satisfies both. Most
// callers never need to import core at all.
package kelinci

import "github.com/gsoultan/kelinci/core"

// Message is a broker message. Alias of [core.Message].
type Message = core.Message

// Handler processes one message. Alias of [core.Handler].
type Handler = core.Handler

// HandlerFunc adapts a function to [Handler]. Alias of [core.HandlerFunc].
type HandlerFunc = core.HandlerFunc

// Middleware wraps a [Handler] in another one. Alias of [core.Middleware].
type Middleware = core.Middleware

// Args is a table of broker arguments. Alias of [core.Args].
type Args = core.Args

// Config is everything needed to dial a broker. Alias of [core.Config].
type Config = core.Config

// ConfigBuilder builds a [Config]. Alias of [core.ConfigBuilder].
type ConfigBuilder = core.ConfigBuilder

// Backoff is the delay schedule between redial attempts. Alias of
// [core.Backoff].
type Backoff = core.Backoff

// StreamSpec declares a stream. Alias of [core.StreamSpec].
type StreamSpec = core.StreamSpec

// StreamOffset says where in a stream to start reading. Alias of
// [core.StreamOffset].
type StreamOffset = core.StreamOffset

// OffsetKind names the sort of position a [StreamOffset] describes. Alias of
// [core.OffsetKind].
type OffsetKind = core.OffsetKind

// OffsetStore remembers how far a consumer has read into a stream. Alias of
// [core.OffsetStore].
type OffsetStore = core.OffsetStore

// MemoryOffsetStore is an in-memory [OffsetStore]. Alias of
// [core.MemoryOffsetStore].
type MemoryOffsetStore = core.MemoryOffsetStore

// Offset kinds, re-exported from core.
const (
	// OffsetKindNext reads only what is published from now on.
	OffsetKindNext = core.OffsetKindNext
	// OffsetKindFirst reads from the start of the retained log.
	OffsetKindFirst = core.OffsetKindFirst
	// OffsetKindLast reads from the start of the last written chunk.
	OffsetKindLast = core.OffsetKindLast
	// OffsetKindAbsolute reads from a specific position.
	OffsetKindAbsolute = core.OffsetKindAbsolute
	// OffsetKindTimestamp reads from the first message at or after a time.
	OffsetKindTimestamp = core.OffsetKindTimestamp
)

// Sentinel errors, re-exported from core. They are the same values, so
// errors.Is works across the two packages.
var (
	// ErrNotConnected reports an operation that needs a live connection.
	ErrNotConnected = core.ErrNotConnected
	// ErrConnectionClosed reports that the broker connection dropped.
	ErrConnectionClosed = core.ErrConnectionClosed
	// ErrClosed reports use after Close.
	ErrClosed = core.ErrClosed
	// ErrUnroutable reports a mandatory publish nothing was bound to receive.
	ErrUnroutable = core.ErrUnroutable
	// ErrNacked reports a message the broker refused.
	ErrNacked = core.ErrNacked
	// ErrRequeue asks the consumer to requeue rather than dead-letter.
	ErrRequeue = core.ErrRequeue
	// ErrPrefetchRequired reports a stream consumer with no prefetch.
	ErrPrefetchRequired = core.ErrPrefetchRequired
	// ErrOrderedOffsets reports offset tracking with concurrency above one.
	ErrOrderedOffsets = core.ErrOrderedOffsets
	// ErrConsumerNameRequired reports offset tracking without a consumer name.
	ErrConsumerNameRequired = core.ErrConsumerNameRequired
)

// Constructors and helpers, re-exported so the common case is one import.
var (
	// NewMessage builds a persistent message. See [core.NewMessage].
	NewMessage = core.NewMessage
	// NewConfigBuilder returns a [ConfigBuilder]. See [core.NewConfigBuilder].
	NewConfigBuilder = core.NewConfigBuilder
	// NewMemoryOffsetStore returns an in-memory offset store.
	NewMemoryOffsetStore = core.NewMemoryOffsetStore
	// Chain wraps a handler in middleware, outermost first. See [core.Chain].
	Chain = core.Chain
	// DefaultBackoff is the schedule used by anything not given one.
	DefaultBackoff = core.DefaultBackoff

	// OffsetNext reads only messages published from now on.
	OffsetNext = core.OffsetNext
	// OffsetFirst reads the stream from the beginning.
	OffsetFirst = core.OffsetFirst
	// OffsetLast reads from the start of the last written chunk.
	OffsetLast = core.OffsetLast
	// OffsetAt reads from an absolute position, inclusive.
	OffsetAt = core.OffsetAt
	// OffsetSince reads from the first message at or after a time.
	OffsetSince = core.OffsetSince
)

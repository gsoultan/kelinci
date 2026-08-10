// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

// Package kelinci is a RabbitMQ client that reconnects, re-declares its
// topology, waits for the broker to confirm what it publishes, and stops when
// told to.
//
// This package is the AMQP 0.9.1 transport, and the one most services want.
// Streams work here too, declared as queues with x-queue-type=stream, which
// needs no plugin. The native stream protocol lives in kelinci/stream.
package kelinci

import "github.com/gsoultan/kelinci/core"

// The vocabulary lives in kelinci/core, which imports nothing outside the
// standard library, so that a transport never has to depend on another
// transport to say "message".
//
// These are aliases, not wrappers: kelinci.Message and core.Message are one
// type, and a handler written against either satisfies both. Most callers
// never need to know core exists.
type (
	Message     = core.Message
	Handler     = core.Handler
	HandlerFunc = core.HandlerFunc
	Middleware  = core.Middleware
	Args        = core.Args

	Config        = core.Config
	ConfigBuilder = core.ConfigBuilder
	Backoff       = core.Backoff

	StreamSpec   = core.StreamSpec
	StreamOffset = core.StreamOffset
	OffsetKind   = core.OffsetKind

	OffsetStore       = core.OffsetStore
	MemoryOffsetStore = core.MemoryOffsetStore
)

const (
	OffsetKindNext      = core.OffsetKindNext
	OffsetKindFirst     = core.OffsetKindFirst
	OffsetKindLast      = core.OffsetKindLast
	OffsetKindAbsolute  = core.OffsetKindAbsolute
	OffsetKindTimestamp = core.OffsetKindTimestamp
)

// Sentinel errors. These are the same values as core's, so errors.Is works
// across the two packages.
var (
	ErrNotConnected         = core.ErrNotConnected
	ErrConnectionClosed     = core.ErrConnectionClosed
	ErrClosed               = core.ErrClosed
	ErrUnroutable           = core.ErrUnroutable
	ErrNacked               = core.ErrNacked
	ErrRequeue              = core.ErrRequeue
	ErrPrefetchRequired     = core.ErrPrefetchRequired
	ErrOrderedOffsets       = core.ErrOrderedOffsets
	ErrConsumerNameRequired = core.ErrConsumerNameRequired
)

// Constructors, re-exported so the common case is a single import.
var (
	NewMessage           = core.NewMessage
	NewConfigBuilder     = core.NewConfigBuilder
	NewMemoryOffsetStore = core.NewMemoryOffsetStore
	Chain                = core.Chain
	DefaultBackoff       = core.DefaultBackoff

	OffsetNext  = core.OffsetNext
	OffsetFirst = core.OffsetFirst
	OffsetLast  = core.OffsetLast
	OffsetAt    = core.OffsetAt
	OffsetSince = core.OffsetSince
)

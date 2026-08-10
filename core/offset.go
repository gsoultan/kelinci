// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"fmt"
	"time"
)

// OffsetKind names the sort of position a StreamOffset describes.
//
// It is exported so that each transport can render a StreamOffset in its own
// wire vocabulary — AMQP 0.9.1 puts it in an x-stream-offset argument, the
// native protocol has an OffsetSpecification — without callers having to learn
// two ways of saying the same thing.
type OffsetKind uint8

const (
	// OffsetKindNext reads only what is published from now on.
	OffsetKindNext OffsetKind = iota
	// OffsetKindFirst reads from the start of the retained log.
	OffsetKindFirst
	// OffsetKindLast reads from the start of the last written chunk.
	OffsetKindLast
	// OffsetKindAbsolute reads from a specific position.
	OffsetKindAbsolute
	// OffsetKindTimestamp reads from the first message at or after a time.
	OffsetKindTimestamp
)

func (k OffsetKind) String() string {
	switch k {
	case OffsetKindFirst:
		return "first"
	case OffsetKindLast:
		return "last"
	case OffsetKindAbsolute:
		return "absolute"
	case OffsetKindTimestamp:
		return "timestamp"
	default:
		return "next"
	}
}

// StreamOffset says where in a stream a consumer starts reading.
//
// A stream keeps its messages after they are read, so unlike a queue there is
// a real choice to make: the whole log, only what arrives from now on, or a
// specific position.
type StreamOffset struct {
	kind OffsetKind
	abs  uint64
	ts   time.Time
}

// OffsetNext reads only messages published from now on. This is RabbitMQ's
// default and kelinci's.
func OffsetNext() StreamOffset { return StreamOffset{kind: OffsetKindNext} }

// OffsetFirst reads the stream from the beginning, replaying everything the
// retention policy has kept.
func OffsetFirst() StreamOffset { return StreamOffset{kind: OffsetKindFirst} }

// OffsetLast reads from the start of the last written chunk.
func OffsetLast() StreamOffset { return StreamOffset{kind: OffsetKindLast} }

// OffsetAt reads from an absolute position, inclusive.
func OffsetAt(n uint64) StreamOffset {
	return StreamOffset{kind: OffsetKindAbsolute, abs: n}
}

// OffsetSince reads from the first message published at or after t.
func OffsetSince(t time.Time) StreamOffset {
	return StreamOffset{kind: OffsetKindTimestamp, ts: t}
}

// Kind reports which sort of position this is.
func (o StreamOffset) Kind() OffsetKind { return o.kind }

// Value is the position, meaningful only for OffsetKindAbsolute.
func (o StreamOffset) Value() uint64 { return o.abs }

// Time is the instant, meaningful only for OffsetKindTimestamp.
func (o StreamOffset) Time() time.Time { return o.ts }

func (o StreamOffset) String() string {
	switch o.kind {
	case OffsetKindAbsolute:
		return fmt.Sprintf("offset(%d)", o.abs)
	case OffsetKindTimestamp:
		return fmt.Sprintf("since(%s)", o.ts.Format(time.RFC3339))
	default:
		return o.kind.String()
	}
}

// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import "errors"

var (
	// ErrNotConnected is returned when an operation needs a live broker
	// connection and there is none. It replaces the nil channel that used to
	// be handed out after a drop.
	ErrNotConnected = errors.New("kelinci: not connected")

	// ErrConnectionClosed reports that the broker connection dropped.
	ErrConnectionClosed = errors.New("kelinci: connection closed")

	// ErrClosed is returned by a connection, consumer or publisher used after
	// Close.
	ErrClosed = errors.New("kelinci: closed")

	// ErrUnroutable is returned by Publish when the broker handed the message
	// back because nothing was bound to match it. Only mandatory publishes can
	// report this; without it the broker discards the message silently.
	ErrUnroutable = errors.New("kelinci: message was not routable")

	// ErrNacked is returned by Publish when the broker refused the message.
	ErrNacked = errors.New("kelinci: broker nacked the message")

	// ErrRequeue asks the consumer to return the message to the queue instead
	// of dead-lettering it. Wrap it from a handler:
	//
	//	return fmt.Errorf("downstream unavailable: %w", core.ErrRequeue)
	//
	// Requeueing is opt-in because it is the classic way to build a hot loop:
	// a message that can never succeed comes straight back, forever. Any other
	// error dead-letters instead, which is recoverable and visible.
	ErrRequeue = errors.New("kelinci: requeue")

	// ErrPrefetchRequired reports a stream consumer configured with no
	// prefetch. RabbitMQ rejects basic.consume on a stream when the prefetch
	// is zero, so this is caught before dialling rather than as a channel
	// error at runtime.
	ErrPrefetchRequired = errors.New("kelinci: consuming a stream requires a non-zero prefetch")

	// ErrOrderedOffsets reports offset tracking configured alongside
	// concurrency above one. A checkpoint means "everything up to here is
	// done", which cannot be said of handlers that finished in an arbitrary
	// order.
	ErrOrderedOffsets = errors.New("kelinci: offset tracking requires concurrency 1")

	// ErrConsumerNameRequired reports offset tracking on an anonymous
	// consumer. Offsets are stored per consumer name; a generated name changes
	// every run, so the checkpoint could never be found again.
	ErrConsumerNameRequired = errors.New("kelinci: offset tracking requires a consumer name")
)

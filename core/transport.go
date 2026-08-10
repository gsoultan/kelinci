// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import "context"

// Consumer reads messages from one source — a queue or a stream — and hands
// them to a Handler.
//
// The source is chosen when the consumer is built, not on every call, so that
// both transports can satisfy this. An application that accepts a Consumer
// does not need to know whether the messages arrive over AMQP 0.9.1 or the
// native stream protocol.
//
// Implemented by kelinci.Consumer and kelinci/stream.Consumer.
type Consumer interface {
	// Consume reads until ctx is cancelled, then returns nil once in-flight
	// handlers have finished. It returns an error only for a failure the
	// consumer cannot recover from by redialling.
	Consume(ctx context.Context, h Handler) error
}

// There is deliberately no Publisher interface here.
//
// The two transports address messages differently and irreconcilably: AMQP
// publishes to an (exchange, routing key) pair and one publisher commonly
// writes to many, while a native stream producer is bound to a single stream
// when it is created. A shared interface would mean inventing a Destination
// that is half-ignored on one side and constrained to one shape on the other —
// making the common path worse to buy a symmetry nothing consumes.
//
// Applications that need to swap publishers should declare the two-method
// interface they actually use, on their own side. That is where interfaces
// belong in Go.

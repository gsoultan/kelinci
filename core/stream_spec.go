// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import "time"

// StreamSpec declares a stream: an append-only log that keeps messages after
// they are read, so consumers can replay it by offset.
//
// A stream is always durable and never exclusive or auto-delete — the broker
// rejects any other combination — so those are not offered as options.
//
// It lives here rather than beside the AMQP topology types because both
// transports declare streams, and only one of them speaks AMQP.
type StreamSpec struct {
	Name string

	// MaxAge discards segments older than this. Zero keeps them forever,
	// which for an append-only log means until the disk fills.
	MaxAge time.Duration

	// MaxLengthBytes caps the stream's on-disk size, oldest segments first.
	MaxLengthBytes int64

	// SegmentBytes sets the segment size. Zero uses the broker default.
	SegmentBytes int64

	// Args carries any broker argument this type does not model.
	Args Args
}

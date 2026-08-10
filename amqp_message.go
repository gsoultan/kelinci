// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"math"

	"github.com/gsoultan/kelinci/core"
	"github.com/rabbitmq/amqp091-go"
)

// streamOffsetHeader is set by RabbitMQ on every delivery from a stream.
const streamOffsetHeader = "x-stream-offset"

// These are free functions rather than methods on Message because Message
// lives in core, which does not know amqp091 exists. Translating between the
// vocabulary and one transport's wire types is this package's job.

func publishingOf(m *core.Message) amqp091.Publishing {
	p := amqp091.Publishing{
		Body:         m.Body,
		ContentType:  m.ContentType,
		MessageId:    m.MessageID,
		Timestamp:    m.Timestamp,
		Priority:     m.Priority,
		DeliveryMode: amqp091.Persistent,
	}
	if m.Transient {
		p.DeliveryMode = amqp091.Transient
	}
	if len(m.Headers) > 0 {
		p.Headers = amqp091.Table(m.Headers)
	}
	return p
}

func messageFromDelivery(d *amqp091.Delivery) *core.Message {
	m := &core.Message{
		Body:        d.Body,
		ContentType: d.ContentType,
		MessageID:   d.MessageId,
		Timestamp:   d.Timestamp,
		Priority:    d.Priority,
		Transient:   d.DeliveryMode != amqp091.Persistent,
		Exchange:    d.Exchange,
		RoutingKey:  d.RoutingKey,
		Redelivered: d.Redelivered,
	}
	if len(d.Headers) > 0 {
		m.Headers = map[string]any(d.Headers)
	}
	if off, ok := streamOffsetOf(d.Headers); ok {
		m.Offset, m.HasOffset = off, true
	}
	return m
}

// streamOffsetOf reads the offset RabbitMQ stamps on stream deliveries.
//
// The header's concrete type depends on how the broker encoded the number, so
// every integer width the AMQP table can carry is accepted rather than
// type-asserting one of them and silently losing offsets — and a lost offset
// means the checkpoint never advances.
func streamOffsetOf(h amqp091.Table) (uint64, bool) {
	raw, ok := h[streamOffsetHeader]
	if !ok {
		return 0, false
	}
	switch n := raw.(type) {
	case uint64:
		return n, true
	case int64:
		if n >= 0 {
			return uint64(n), true
		}
	case int32:
		if n >= 0 {
			return uint64(n), true
		}
	case int16:
		if n >= 0 {
			return uint64(n), true
		}
	case int:
		if n >= 0 {
			return uint64(n), true
		}
	}
	return 0, false
}

// streamOffsetArg renders a StreamOffset for the x-stream-offset consumer
// argument. The keywords and the signed integer are this transport's wire
// format, which is why the rendering lives here and not in core.
func streamOffsetArg(o core.StreamOffset) any {
	switch o.Kind() {
	case core.OffsetKindFirst, core.OffsetKindLast:
		return o.Kind().String()
	case core.OffsetKindAbsolute:
		// The wire field is signed, so a position past the int64 ceiling would
		// wrap negative and the broker would start somewhere unrelated.
		if v := o.Value(); v <= math.MaxInt64 {
			return int64(v)
		}
		return int64(math.MaxInt64)
	case core.OffsetKindTimestamp:
		return o.Time()
	default:
		return core.OffsetKindNext.String()
	}
}

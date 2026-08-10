// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"testing"
	"time"

	"github.com/rabbitmq/amqp091-go"
)

// Transient is negative so that a struct literal is durable by default: losing
// messages because a field went unset is not an acceptable zero value.
func TestPublishingIsPersistentUnlessAskedOtherwise(t *testing.T) {
	if got := publishingOf(NewMessage([]byte("x"))).DeliveryMode; got != amqp091.Persistent {
		t.Errorf("NewMessage delivery mode = %d, want persistent", got)
	}
	if got := publishingOf(&Message{Body: []byte("x")}).DeliveryMode; got != amqp091.Persistent {
		t.Errorf("zero-value Message delivery mode = %d, want persistent", got)
	}
	if got := publishingOf(&Message{Transient: true}).DeliveryMode; got != amqp091.Transient {
		t.Errorf("Transient delivery mode = %d, want transient", got)
	}
}

func TestPublishingCarriesTheProperties(t *testing.T) {
	ts := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
	m := &Message{
		Body:        []byte("payload"),
		ContentType: "application/json",
		MessageID:   "msg-1",
		Timestamp:   ts,
		Priority:    3,
		Headers:     map[string]any{"tenant": "acme"},
	}

	p := publishingOf(m)

	if string(p.Body) != "payload" || p.ContentType != "application/json" {
		t.Errorf("body/content-type not carried: %+v", p)
	}
	if p.MessageId != "msg-1" || !p.Timestamp.Equal(ts) || p.Priority != 3 {
		t.Errorf("properties not carried: %+v", p)
	}
	if p.Headers["tenant"] != "acme" {
		t.Errorf("headers not carried: %v", p.Headers)
	}
}

func TestMessageFromDeliveryMapsTheDeliveryFields(t *testing.T) {
	d := amqp091.Delivery{
		Body:         []byte("payload"),
		ContentType:  "text/plain",
		MessageId:    "msg-2",
		DeliveryMode: amqp091.Persistent,
		Exchange:     "events",
		RoutingKey:   "user.created",
		Redelivered:  true,
		Headers:      amqp091.Table{"tenant": "acme"},
	}

	m := messageFromDelivery(&d)

	if string(m.Body) != "payload" || m.ContentType != "text/plain" || m.MessageID != "msg-2" {
		t.Errorf("payload/properties not mapped: %+v", m)
	}
	if m.Transient {
		t.Error("a persistent delivery came back as transient")
	}
	if m.Exchange != "events" || m.RoutingKey != "user.created" || !m.Redelivered {
		t.Errorf("delivery metadata not mapped: %+v", m)
	}
	if m.Headers["tenant"] != "acme" {
		t.Errorf("headers not mapped: %v", m.Headers)
	}
	if m.HasOffset {
		t.Error("a classic delivery reported an offset")
	}
}

// The broker picks an integer width for x-stream-offset based on the value, so
// asserting one type would silently drop offsets for the others — and a
// dropped offset means the checkpoint never advances.
func TestStreamOffsetHeaderAcrossIntegerWidths(t *testing.T) {
	tests := []struct {
		name    string
		headers amqp091.Table
		want    uint64
		wantOK  bool
	}{
		{"int64", amqp091.Table{streamOffsetHeader: int64(42)}, 42, true},
		{"int32", amqp091.Table{streamOffsetHeader: int32(42)}, 42, true},
		{"int16", amqp091.Table{streamOffsetHeader: int16(42)}, 42, true},
		{"int", amqp091.Table{streamOffsetHeader: 42}, 42, true},
		{"uint64", amqp091.Table{streamOffsetHeader: uint64(42)}, 42, true},
		{"offset zero is a real position", amqp091.Table{streamOffsetHeader: int64(0)}, 0, true},
		{"negative is not an offset", amqp091.Table{streamOffsetHeader: int64(-1)}, 0, false},
		{"wrong type", amqp091.Table{streamOffsetHeader: "42"}, 0, false},
		{"absent", amqp091.Table{}, 0, false},
		{"nil table", nil, 0, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := streamOffsetOf(tc.headers)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("streamOffsetOf = (%d, %v), want (%d, %v)", got, ok, tc.want, tc.wantOK)
			}

			m := messageFromDelivery(&amqp091.Delivery{Headers: tc.headers})
			if m.HasOffset != tc.wantOK || m.Offset != tc.want {
				t.Fatalf("Message offset = (%d, %v), want (%d, %v)",
					m.Offset, m.HasOffset, tc.want, tc.wantOK)
			}
		})
	}
}

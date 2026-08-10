// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package stream

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"runtime/debug"

	"github.com/gsoultan/kelinci/core"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/amqp"
)

// discardHandler is the default logger sink: a library says nothing until it
// is given somewhere to say it.
type discardHandler struct{ slog.Handler }

func (discardHandler) Enabled(context.Context, slog.Level) bool  { return false }
func (discardHandler) Handle(context.Context, slog.Record) error { return nil }
func (d discardHandler) WithAttrs([]slog.Attr) slog.Handler      { return d }
func (d discardHandler) WithGroup(string) slog.Handler           { return d }

func orDiscard(l *slog.Logger) *slog.Logger {
	if l == nil {
		return slog.New(discardHandler{})
	}
	return l
}

// toStreamMessage renders a core.Message as an AMQP 1.0 message, which is
// what the stream protocol carries.
//
// The publish and delivery types differ in this client: *amqp.AMQP10 carries a
// publishing id and satisfies message.StreamMessage, while a delivery arrives
// as *amqp.Message. They are not interchangeable, hence two conversions.
func toStreamMessage(m *core.Message) *amqp.AMQP10 {
	msg := amqp.NewMessage(m.Body)

	if m.ContentType != "" || m.MessageID != "" || !m.Timestamp.IsZero() {
		props := &amqp.MessageProperties{ContentType: m.ContentType}
		if m.MessageID != "" {
			props.MessageID = m.MessageID
		}
		if !m.Timestamp.IsZero() {
			props.CreationTime = m.Timestamp
		}
		msg.Properties = props
	}

	if len(m.Headers) > 0 {
		msg.ApplicationProperties = maps.Clone(m.Headers)
	}

	return msg
}

// fromStreamMessage is the reverse. Offset is filled in by the caller, which
// is the only place it is known.
func fromStreamMessage(msg *amqp.Message) *core.Message {
	out := &core.Message{Body: msg.GetData()}

	if p := msg.Properties; p != nil {
		out.ContentType = p.ContentType
		out.Timestamp = p.CreationTime

		// MessageID is typed `any` because AMQP 1.0 allows a uuid, a ulong or
		// binary as well as a string.
		switch id := p.MessageID.(type) {
		case string:
			out.MessageID = id
		case nil:
		default:
			out.MessageID = fmt.Sprint(id)
		}
	}

	if len(msg.ApplicationProperties) > 0 {
		out.Headers = maps.Clone(msg.ApplicationProperties)
	}

	return out
}

// invoke calls the handler, converting a panic into an error so that one bad
// message costs one message rather than the process.
func invoke(ctx context.Context, m *core.Message, h core.Handler, log *slog.Logger) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("kelinci/stream: handler panicked: %v", r)
			log.Error("kelinci/stream: handler panicked",
				"panic", r, "stack", string(debug.Stack()))
		}
	}()

	return h.Handle(ctx, m)
}

// clampToInt64 keeps an offset past the signed ceiling from wrapping negative,
// which would start the consumer somewhere unrelated.
func clampToInt64(n uint64) int64 {
	if n > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(n)
}

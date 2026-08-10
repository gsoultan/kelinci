// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"fmt"
	"time"

	"github.com/gsoultan/kelinci/core"
	"github.com/rabbitmq/amqp091-go"
)

const (
	argQueueType   = "x-queue-type"
	argMaxAge      = "x-max-age"
	argMaxLenBytes = "x-max-length-bytes"
	argSegmentSize = "x-stream-max-segment-size-bytes"

	queueTypeStream = "stream"
)

// ExchangeSpec declares an exchange.
//
// Transient is negative so that the zero value is durable — the safe default —
// rather than a struct literal quietly declaring a topology that vanishes on
// broker restart because a field went unset. QueueSpec reads the same way.
type ExchangeSpec struct {
	Name       string
	Kind       string // empty means direct
	Transient  bool
	AutoDelete bool
	Internal   bool
	Args       core.Args
}

// QueueSpec declares a classic or quorum queue. Use core.StreamSpec for
// streams.
type QueueSpec struct {
	Name       string
	Transient  bool
	AutoDelete bool
	Exclusive  bool
	Args       core.Args
}

// BindingSpec binds a queue or stream to an exchange.
type BindingSpec struct {
	Queue    string
	Key      string
	Exchange string
	Args     core.Args
}

// Topology is the set of exchanges, queues, streams and bindings a service
// needs.
//
// Declaring it through Connection.DeclareTopology registers it for replay, so
// it is re-declared after every reconnect. That matters because the previous
// consumer redialled and went straight to basic.consume: if the broker had
// restarted, or the queue was auto-delete, the queue was gone and consuming
// failed in a five second loop forever.
type Topology struct {
	Exchanges []ExchangeSpec
	Queues    []QueueSpec
	Streams   []core.StreamSpec
	Bindings  []BindingSpec
}

// IsEmpty reports whether there is nothing to declare.
func (t Topology) IsEmpty() bool {
	return len(t.Exchanges) == 0 && len(t.Queues) == 0 &&
		len(t.Streams) == 0 && len(t.Bindings) == 0
}

// declare applies the whole topology to one channel, in dependency order:
// exchanges and queues have to exist before anything can bind them.
func (t Topology) declare(ch *amqp091.Channel) error {
	for _, e := range t.Exchanges {
		kind := e.Kind
		if kind == "" {
			kind = amqp091.ExchangeDirect
		}
		if err := ch.ExchangeDeclare(
			e.Name, kind, !e.Transient, e.AutoDelete, e.Internal, false, table(e.Args),
		); err != nil {
			return fmt.Errorf("kelinci: declaring exchange %q: %w", e.Name, err)
		}
	}

	for _, q := range t.Queues {
		if _, err := ch.QueueDeclare(
			q.Name, !q.Transient, q.AutoDelete, q.Exclusive, false, table(q.Args),
		); err != nil {
			return fmt.Errorf("kelinci: declaring queue %q: %w", q.Name, err)
		}
	}

	for _, s := range t.Streams {
		d := streamDeclarationOf(s)
		if _, err := ch.QueueDeclare(
			d.Name, d.Durable, d.AutoDelete, d.Exclusive, false, d.Args,
		); err != nil {
			return fmt.Errorf("kelinci: declaring stream %q: %w", s.Name, err)
		}
	}

	for _, b := range t.Bindings {
		if err := ch.QueueBind(b.Queue, b.Key, b.Exchange, false, table(b.Args)); err != nil {
			return fmt.Errorf("kelinci: binding %q to %q: %w", b.Queue, b.Exchange, err)
		}
	}

	return nil
}

// streamDeclaration is a stream rendered as the queue declaration RabbitMQ
// expects.
//
// It exists as a value rather than as arguments passed inline so that the
// flags are assertable: getting durability or auto-delete wrong produces a
// classic queue that behaves nothing like a log, and the broker's complaint
// about it arrives only at runtime.
type streamDeclaration struct {
	Name       string
	Durable    bool
	AutoDelete bool
	Exclusive  bool
	Args       amqp091.Table
}

// streamDeclarationOf renders spec.
//
// Durability, exclusivity and auto-delete are fixed rather than read from the
// spec: the broker rejects a stream declared any other way, so offering them
// as options would only be a way to fail.
func streamDeclarationOf(s core.StreamSpec) streamDeclaration {
	args := table(s.Args)
	args[argQueueType] = queueTypeStream

	if s.MaxAge > 0 {
		args[argMaxAge] = encodeMaxAge(s.MaxAge)
	}
	if s.MaxLengthBytes > 0 {
		args[argMaxLenBytes] = s.MaxLengthBytes
	}
	if s.SegmentBytes > 0 {
		args[argSegmentSize] = s.SegmentBytes
	}

	return streamDeclaration{Name: s.Name, Durable: true, Args: args}
}

// encodeMaxAge renders a duration the way x-max-age wants it: a number with a
// unit suffix, one of D, h, m or s. A bare number is rejected by the broker.
//
// The largest unit that divides exactly is used, so a week reads as "7D"
// rather than "604800s". Anything under a second rounds up, because zero would
// mean "keep forever" — the opposite of what was asked.
func encodeMaxAge(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Second {
		d = time.Second
	}

	switch {
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dD", d/(24*time.Hour))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	default:
		return fmt.Sprintf("%ds", d.Round(time.Second)/time.Second)
	}
}

// table copies a caller's arguments into the wire type, so that rendering a
// spec cannot mutate the map they still hold.
func table(a core.Args) amqp091.Table {
	out := make(amqp091.Table, len(a)+3)
	for k, v := range a {
		out[k] = v
	}
	return out
}

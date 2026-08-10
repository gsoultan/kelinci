// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package stream

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/gsoultan/kelinci/core"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/amqp"
)

// The publish and delivery types differ in this client, so the two
// conversions have to agree or properties silently vanish between them.
func TestMessageSurvivesTheRoundTrip(t *testing.T) {
	ts := time.Date(2026, 8, 10, 9, 30, 0, 0, time.UTC)
	original := &core.Message{
		Body:        []byte("payload"),
		ContentType: "application/json",
		MessageID:   "msg-1",
		Timestamp:   ts,
		Headers:     map[string]any{"tenant": "acme"},
	}

	sent := toStreamMessage(original)

	if got := sent.GetMessageProperties(); got == nil {
		t.Fatal("properties were dropped on the way out")
	}
	if got := sent.GetMessageProperties().ContentType; got != "application/json" {
		t.Errorf("content type = %q", got)
	}
	if got := sent.GetMessageProperties().MessageID; got != "msg-1" {
		t.Errorf("message id = %v", got)
	}
	if got := sent.GetApplicationProperties()["tenant"]; got != "acme" {
		t.Errorf("headers = %v", sent.GetApplicationProperties())
	}

	// A delivery arrives as *amqp.Message, so that is what the read side has
	// to cope with.
	delivered := &amqp.Message{
		Data:                  [][]byte{[]byte("payload")},
		Properties:            sent.Properties,
		ApplicationProperties: sent.ApplicationProperties,
	}

	back := fromStreamMessage(delivered)

	if string(back.Body) != "payload" {
		t.Errorf("body = %q", back.Body)
	}
	if back.ContentType != "application/json" || back.MessageID != "msg-1" {
		t.Errorf("properties not restored: %+v", back)
	}
	if !back.Timestamp.Equal(ts) {
		t.Errorf("timestamp = %s, want %s", back.Timestamp, ts)
	}
	if back.Headers["tenant"] != "acme" {
		t.Errorf("headers not restored: %v", back.Headers)
	}
}

// AMQP 1.0 allows a uuid, a ulong or binary as a message id, so a plain type
// assertion would drop every id that is not a string.
func TestMessageIDOfANonStringType(t *testing.T) {
	m := fromStreamMessage(&amqp.Message{
		Data:       [][]byte{[]byte("x")},
		Properties: &amqp.MessageProperties{MessageID: uint64(99)},
	})

	if m.MessageID != "99" {
		t.Fatalf("MessageID = %q, want %q", m.MessageID, "99")
	}
}

func TestMessageWithNoPropertiesIsHandled(t *testing.T) {
	m := fromStreamMessage(&amqp.Message{Data: [][]byte{[]byte("x")}})

	if string(m.Body) != "x" {
		t.Fatalf("body = %q", m.Body)
	}
	if m.MessageID != "" || m.ContentType != "" {
		t.Fatalf("invented properties: %+v", m)
	}
}

func TestToStreamMessageOmitsEmptyProperties(t *testing.T) {
	sent := toStreamMessage(&core.Message{Body: []byte("x")})

	if sent.Properties != nil {
		t.Fatalf("properties were set for a bare message: %+v", sent.Properties)
	}
}

// Naming a consumer is what makes the broker store its offset, so a named
// consumer that was not told otherwise must resume rather than start over.
func TestOffsetSpecResolution(t *testing.T) {
	tests := []struct {
		name      string
		opts      consumerOptions
		stored    uint64
		hasStored bool
		want      string
	}{
		{
			// The offset is stored after the handler succeeds, so it is the
			// last message handled and reading resumes after it — the same
			// rule the AMQP path follows.
			name:      "named consumer resumes after its stored offset",
			opts:      consumerOptions{name: "reader", startAt: core.OffsetNext()},
			stored:    41,
			hasStored: true,
			want:      "offset, value: 42",
		},
		{
			// Nothing stored yet: there is nothing to resume from, so the
			// configured start applies.
			name: "named consumer with nothing stored uses its start offset",
			opts: consumerOptions{name: "reader", startAt: core.OffsetFirst()},
			want: "first",
		},
		{
			name: "an explicit start beats resuming",
			opts: consumerOptions{name: "reader", startAt: core.OffsetFirst(), startSet: true},
			want: "first",
		},
		{
			name: "anonymous consumer uses its start offset",
			opts: consumerOptions{startAt: core.OffsetFirst()},
			want: "first",
		},
		{
			name: "last",
			opts: consumerOptions{startAt: core.OffsetLast()},
			want: "last",
		},
		{
			name: "next is the default",
			opts: consumerOptions{startAt: core.OffsetNext()},
			want: "next",
		},
		{
			name: "absolute",
			opts: consumerOptions{startAt: core.OffsetAt(1234)},
			want: "offset, value: 1234",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &Consumer{stream: "events", opts: tc.opts}
			if got := c.offsetSpec(tc.stored, tc.hasStored).String(); got != tc.want {
				t.Fatalf("offsetSpec = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOffsetSpecTimestampIsMilliseconds(t *testing.T) {
	ts := time.Date(2026, 8, 10, 9, 0, 0, 0, time.UTC)
	c := &Consumer{opts: consumerOptions{startAt: core.OffsetSince(ts), startSet: true}}

	want := "time-stamp, value: " + strconv.FormatInt(ts.UnixMilli(), 10)
	if got := c.offsetSpec(0, false).String(); got != want {
		t.Fatalf("offsetSpec = %q, want %q", got, want)
	}
}

// The wire field is signed; an offset past the ceiling would wrap negative and
// the consumer would start somewhere unrelated.
func TestClampToInt64(t *testing.T) {
	if got := clampToInt64(math.MaxUint64); got != math.MaxInt64 {
		t.Errorf("clampToInt64(MaxUint64) = %d, want MaxInt64", got)
	}
	if got := clampToInt64(42); got != 42 {
		t.Errorf("clampToInt64(42) = %d", got)
	}
}

func TestDeclareAndConsumeRejectMissingNames(t *testing.T) {
	e := &Environment{log: slog.New(discardHandler{})}

	if err := e.Declare(core.StreamSpec{}); err == nil {
		t.Error("Declare accepted an empty stream name")
	}
	if _, err := e.NewConsumer(""); err == nil {
		t.Error("NewConsumer accepted an empty stream name")
	}
	if _, err := e.NewPublisher(""); err == nil {
		t.Error("NewPublisher accepted an empty stream name")
	}
}

func TestConsumeRejectsANilHandler(t *testing.T) {
	c := &Consumer{stream: "events", opts: consumerOptions{log: slog.New(discardHandler{})}}

	if err := c.Consume(context.Background(), nil); err == nil {
		t.Fatal("Consume accepted a nil handler")
	}
}

// A panicking handler runs on the client's own delivery goroutine, so an
// unrecovered panic takes the process down.
func TestInvokeTurnsAPanicIntoAnError(t *testing.T) {
	err := invoke(context.Background(), &core.Message{},
		core.HandlerFunc(func(context.Context, *core.Message) error { panic("boom") }),
		slog.New(discardHandler{}))

	if err == nil {
		t.Fatal("a panicking handler reported success")
	}
}

// A returned message is confirmed straight afterwards, so a waiter can be
// resolved twice for the same publish.
func TestPendingResolvesOnceAndKeepsTheFirstAnswer(t *testing.T) {
	w := &pending{done: make(chan struct{})}

	w.resolve(core.ErrNacked)
	w.resolve(nil)

	select {
	case <-w.done:
	default:
		t.Fatal("resolve did not release the waiter")
	}
	if !errors.Is(w.err, core.ErrNacked) {
		t.Fatalf("err = %v, want the first answer", w.err)
	}
}

// Anything still waiting when the producer goes away is never getting a
// confirmation; leaving those callers blocked deadlocks the service.
func TestFailAllReleasesEveryWaiter(t *testing.T) {
	p := &Publisher{pending: make(map[int64]*pending), log: slog.New(discardHandler{})}

	waiters := make([]*pending, 3)
	for i := range waiters {
		waiters[i] = &pending{done: make(chan struct{})}
		p.pending[int64(i)] = waiters[i]
	}

	p.failAll(core.ErrConnectionClosed)

	for i, w := range waiters {
		select {
		case <-w.done:
			if !errors.Is(w.err, core.ErrConnectionClosed) {
				t.Errorf("waiter %d resolved with %v", i, w.err)
			}
		case <-time.After(time.Second):
			t.Fatalf("waiter %d was left blocked", i)
		}
	}
	if len(p.pending) != 0 {
		t.Fatalf("failAll left %d entries behind", len(p.pending))
	}
}

// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

// Package stream speaks RabbitMQ's native stream protocol.
//
// It is an alternative to consuming a stream over AMQP 0.9.1, which the root
// kelinci package already supports and which needs no plugin and no extra
// dependency. Prefer that path unless you have measured a need for what this
// one adds: higher throughput, offsets stored by the broker rather than by
// you, publisher deduplication, and super streams.
//
// Requirements this path adds: the rabbitmq_stream plugin must be enabled and
// port 5552 reachable.
package stream

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/gsoultan/kelinci/core"
	rstream "github.com/rabbitmq/rabbitmq-stream-go-client/pkg/stream"
)

// DefaultPort is the stream protocol's listener, distinct from AMQP's 5672.
const DefaultPort = 5552

type options struct {
	port                  int
	log                   *slog.Logger
	heartbeat             time.Duration
	maxProducersPerClient int
	maxConsumersPerClient int
}

// Option configures the Environment.
type Option func(*options)

// WithPort overrides the stream port. The default is 5552.
func WithPort(port int) Option {
	return func(o *options) { o.port = port }
}

// WithLogger routes this package's logging. The default discards.
func WithLogger(l *slog.Logger) Option {
	return func(o *options) {
		if l != nil {
			o.log = l
		}
	}
}

// WithHeartbeat sets the requested heartbeat interval.
func WithHeartbeat(d time.Duration) Option {
	return func(o *options) { o.heartbeat = d }
}

// WithMaxProducersPerClient bounds producers multiplexed onto one connection.
func WithMaxProducersPerClient(n int) Option {
	return func(o *options) { o.maxProducersPerClient = n }
}

// WithMaxConsumersPerClient bounds consumers multiplexed onto one connection.
func WithMaxConsumersPerClient(n int) Option {
	return func(o *options) { o.maxConsumersPerClient = n }
}

// Environment is a connection to the stream endpoint. It reconnects and
// rebalances underneath, so one is enough per process.
type Environment struct {
	env *rstream.Environment
	log *slog.Logger
}

// Connect opens the stream endpoint described by cfg.
//
// The same core.Config is used as for AMQP, so credentials and vhost are
// configured once. Only the port differs, and any port embedded in cfg.Host is
// ignored: that one addresses the AMQP listener, which is not this one.
func Connect(cfg core.Config, opts ...Option) (*Environment, error) {
	o := options{
		port: DefaultPort,
		log:  slog.New(discardHandler{}),
	}
	for _, opt := range opts {
		opt(&o)
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	host := cfg.Host
	if h, _, err := net.SplitHostPort(cfg.Host); err == nil {
		host = h
	}

	vhost := cfg.VHost
	if vhost == "" {
		vhost = "/"
	}

	envOpts := rstream.NewEnvironmentOptions().
		SetHost(host).
		SetPort(o.port).
		SetUser(cfg.UserName).
		SetPassword(cfg.Password).
		SetVHost(vhost)

	if o.heartbeat > 0 {
		envOpts.SetRequestedHeartbeat(o.heartbeat)
	}
	if o.maxProducersPerClient > 0 {
		envOpts.SetMaxProducersPerClient(o.maxProducersPerClient)
	}
	if o.maxConsumersPerClient > 0 {
		envOpts.SetMaxConsumersPerClient(o.maxConsumersPerClient)
	}
	if cfg.TLS {
		envOpts.IsTLS(true)
		if cfg.TLSConfig != nil {
			envOpts.SetTLSConfig(cfg.TLSConfig)
		}
	}

	env, err := rstream.NewEnvironment(envOpts)
	if err != nil {
		// cfg.SafeUri renders the AMQP endpoint, so the address is spelled out
		// here instead — with no password anywhere near it.
		return nil, fmt.Errorf("kelinci/stream: connecting to %s: %w",
			net.JoinHostPort(host, fmt.Sprint(o.port)), err)
	}

	return &Environment{env: env, log: o.log}, nil
}

// Declare creates the stream if it is not already there.
//
// An existing stream is not an error: declaring is how a service states what
// it needs at startup, and every replica does it.
func (e *Environment) Declare(spec core.StreamSpec) error {
	if spec.Name == "" {
		return errors.New("kelinci/stream: declare needs a stream name")
	}

	streamOpts := rstream.NewStreamOptions()
	if spec.MaxAge > 0 {
		streamOpts.SetMaxAge(spec.MaxAge)
	}
	if spec.MaxLengthBytes > 0 {
		streamOpts.SetMaxLengthBytes(rstream.ByteCapacity{}.B(spec.MaxLengthBytes))
	}
	if spec.SegmentBytes > 0 {
		streamOpts.SetMaxSegmentSizeBytes(rstream.ByteCapacity{}.B(spec.SegmentBytes))
	}

	err := e.env.DeclareStream(spec.Name, streamOpts)
	if err != nil && !errors.Is(err, rstream.StreamAlreadyExists) {
		return fmt.Errorf("kelinci/stream: declaring %q: %w", spec.Name, err)
	}
	return nil
}

// Delete removes a stream and everything in it.
func (e *Environment) Delete(name string) error {
	err := e.env.DeleteStream(name)
	if err != nil && !errors.Is(err, rstream.StreamDoesNotExist) {
		return fmt.Errorf("kelinci/stream: deleting %q: %w", name, err)
	}
	return nil
}

// Exists reports whether the stream is there.
func (e *Environment) Exists(name string) (bool, error) {
	ok, err := e.env.StreamExists(name)
	if err != nil {
		return false, fmt.Errorf("kelinci/stream: checking %q: %w", name, err)
	}
	return ok, nil
}

// StoredOffset returns the offset the broker has recorded for a named
// consumer.
//
// This is what the native protocol buys over AMQP: the broker remembers, so
// there is no core.OffsetStore to run and nothing to lose on restart.
func (e *Environment) StoredOffset(consumerName, streamName string) (uint64, bool, error) {
	off, err := e.env.QueryOffset(consumerName, streamName)
	switch {
	case errors.Is(err, rstream.OffsetNotFoundError):
		return 0, false, nil
	case err != nil:
		return 0, false, fmt.Errorf("kelinci/stream: querying offset for %q on %q: %w",
			consumerName, streamName, err)
	case off < 0:
		return 0, false, nil
	}
	return uint64(off), true, nil
}

// Close shuts the environment and everything multiplexed on it.
func (e *Environment) Close() error {
	if e.env == nil || e.env.IsClosed() {
		return nil
	}
	return e.env.Close()
}

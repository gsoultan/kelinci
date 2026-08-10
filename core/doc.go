// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

// Package core is the vocabulary every kelinci transport speaks: messages,
// handlers, offsets, retry schedules and errors.
//
// It imports nothing outside the standard library, and that is the whole
// point. Transports depend on core; they never depend on each other. Before
// this package existed, kelinci/stream reached into the root package for
// Message and Handler, so a service that spoke only the native stream
// protocol still compiled and linked the entire AMQP 0.9.1 transport and
// amqp091-go along with it.
//
// Most callers never import this package. The root kelinci package re-exports
// everything here as type aliases, so kelinci.Message and core.Message are the
// same type. The split matters to implementers, in the way that
// database/sql/driver matters to people writing drivers and to nobody else.
package core

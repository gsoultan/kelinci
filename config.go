// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"math"

	"github.com/gsoultan/kelinci/core"
	"github.com/rabbitmq/amqp091-go"
)

// dialConfig carries the settings that do not belong in a URI.
//
// The heartbeat is defaulted here on purpose. amqp091.Dial substitutes ten
// seconds when none is given, but DialConfig passes the value straight into
// tuning, so a zero would negotiate heartbeats *off* — and a connection to a
// machine that vanished would then sit there looking healthy indefinitely.
func dialConfig(c core.Config) amqp091.Config {
	heartbeat := c.Heartbeat
	if heartbeat <= 0 {
		heartbeat = core.DefaultHeartbeat
	}

	// The wire field is 16 bits; clamping keeps an over-large setting from
	// wrapping round to a tiny channel limit.
	channelMax := c.ChannelMax
	if channelMax < 0 {
		channelMax = 0
	}
	if channelMax > math.MaxUint16 {
		channelMax = math.MaxUint16
	}

	cfg := amqp091.Config{
		Heartbeat:  heartbeat,
		ChannelMax: uint16(channelMax),
		Properties: amqp091.Table{},
		Locale:     "en_US",
	}
	if c.TLS {
		cfg.TLSClientConfig = c.TLSConfig
	}
	if c.ConnectionName != "" {
		cfg.Properties["connection_name"] = c.ConnectionName
	}
	return cfg
}

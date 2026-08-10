// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"strings"
	"testing"

	"github.com/rabbitmq/amqp091-go"
)

// GetUri interpolated every part into one format string. A password holding
// '@' moved the host boundary, so the client dialled a host taken from the
// middle of the password and offered it the credentials, with no error to show
// for it; '%' or a space made the uri unparseable; and Port was never
// interpolated, so SetPort did nothing.
//
// Each case asserts on what amqp091 parses back out, because that — not the
// string — is what gets dialled.
func TestGetUriSurvivesEveryPartRoundTrip(t *testing.T) {
	tests := []struct {
		name      string
		cfg       Config
		wantHost  string
		wantPort  int
		wantUser  string
		wantPass  string
		wantVhost string
	}{
		{
			name:     "password holding @ and / does not move the host boundary",
			cfg:      Config{Host: "broker.internal", UserName: "app", Password: "p@ss/w0rd", VHost: "prod"},
			wantHost: "broker.internal", wantPort: 5672,
			wantUser: "app", wantPass: "p@ss/w0rd", wantVhost: "prod",
		},
		{
			name:     "password holding % stays parseable",
			cfg:      Config{Host: "broker.internal", UserName: "app", Password: "50%off", VHost: "prod"},
			wantHost: "broker.internal", wantPort: 5672,
			wantUser: "app", wantPass: "50%off", wantVhost: "prod",
		},
		{
			name:     "vhost holding a space stays parseable",
			cfg:      Config{Host: "broker.internal", UserName: "app", Password: "plain", VHost: "my vhost"},
			wantHost: "broker.internal", wantPort: 5672,
			wantUser: "app", wantPass: "plain", wantVhost: "my vhost",
		},
		{
			name:     "Port is actually used",
			cfg:      Config{Host: "broker.internal", Port: "5673", UserName: "app", Password: "plain", VHost: "prod"},
			wantHost: "broker.internal", wantPort: 5673,
			wantUser: "app", wantPass: "plain", wantVhost: "prod",
		},
		{
			// How the missing Port was worked around in practice, including by
			// this package's own test config. It has to keep working.
			name:     "a port embedded in Host is honoured",
			cfg:      Config{Host: "127.0.0.1:5673", UserName: "app", Password: "plain", VHost: "/"},
			wantHost: "127.0.0.1", wantPort: 5673,
			wantUser: "app", wantPass: "plain", wantVhost: "/",
		},
		{
			name:     "Port wins over a port embedded in Host",
			cfg:      Config{Host: "127.0.0.1:5673", Port: "5674", UserName: "app", Password: "plain", VHost: "/"},
			wantHost: "127.0.0.1", wantPort: 5674,
			wantUser: "app", wantPass: "plain", wantVhost: "/",
		},
		{
			name:     "the default vhost survives",
			cfg:      Config{Host: "broker.internal", UserName: "app", Password: "plain", VHost: "/"},
			wantHost: "broker.internal", wantPort: 5672,
			wantUser: "app", wantPass: "plain", wantVhost: "/",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.cfg.GetUri()

			got, err := amqp091.ParseURI(raw)
			if err != nil {
				t.Fatalf("GetUri produced an unparseable uri %q: %v", raw, err)
			}
			if got.Host != tc.wantHost {
				t.Errorf("host = %q, want %q (from %q)", got.Host, tc.wantHost, raw)
			}
			if got.Port != tc.wantPort {
				t.Errorf("port = %d, want %d (from %q)", got.Port, tc.wantPort, raw)
			}
			if got.Username != tc.wantUser {
				t.Errorf("username = %q, want %q", got.Username, tc.wantUser)
			}
			if got.Password != tc.wantPass {
				t.Errorf("password = %q, want %q", got.Password, tc.wantPass)
			}
			if got.Vhost != tc.wantVhost {
				t.Errorf("vhost = %q, want %q", got.Vhost, tc.wantVhost)
			}
		})
	}
}

// SafeUri goes into logs and dial errors, so it has to stay both Redacted and
// readable: a uri that no longer parses is no use for diagnosing a failure.
func TestSafeUriIsRedactedAndStillParseable(t *testing.T) {
	cfg := Config{
		Host: "broker.internal", Port: "5673",
		UserName: "app", Password: "p@ss/w0rd", VHost: "prod",
	}

	safe := cfg.SafeUri()

	for _, leak := range []string{"p@ss/w0rd", "p%40ss%2Fw0rd", "w0rd"} {
		if strings.Contains(safe, leak) {
			t.Fatalf("SafeUri leaked the password as %q: %s", leak, safe)
		}
	}

	got, err := amqp091.ParseURI(safe)
	if err != nil {
		t.Fatalf("SafeUri produced an unparseable uri %q: %v", safe, err)
	}
	if got.Password == cfg.Password {
		t.Fatal("SafeUri round-tripped to the real password")
	}
	if got.Host != "broker.internal" || got.Port != 5673 || got.Username != "app" || got.Vhost != "prod" {
		t.Fatalf("SafeUri dropped the parts that make it useful in a log: %+v", got)
	}
}

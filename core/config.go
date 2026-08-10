// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"crypto/tls"
	"errors"
	"net"
	"net/url"
	"strconv"
	"time"
)

const (
	// DefaultPort is the AMQP listener.
	DefaultPort = 5672
	// DefaultTLSPort is the amqps listener.
	DefaultTLSPort = 5671

	// DefaultHeartbeat matches what amqp091.Dial would have used. It is
	// defaulted deliberately: DialConfig passes the value straight into
	// tuning, so a zero would negotiate heartbeats off entirely and a
	// connection to a machine that vanished would look healthy indefinitely.
	DefaultHeartbeat = 10 * time.Second

	// Redacted stands in for the password in SafeUri.
	//
	// It is deliberately alphanumeric: userinfo escaping turns "***" into
	// "%2A%2A%2A", which is still redacted but reads as corruption in a log.
	Redacted = "REDACTED"
)

// Config is everything needed to dial a broker.
type Config struct {
	Host     string
	Port     string
	UserName string
	Password string
	VHost    string

	// TLS dials amqps, defaulting the port to 5671. TLSConfig is optional; nil
	// means the system roots.
	TLS       bool
	TLSConfig *tls.Config

	// Heartbeat bounds how long a dead peer goes unnoticed. Zero uses
	// DefaultHeartbeat.
	Heartbeat time.Duration

	// ChannelMax caps channels per connection. Zero lets the broker decide.
	ChannelMax int

	// ConnectionName is reported to the broker as connection_name and is what
	// the management UI lists. Without it, every connection from a fleet looks
	// identical and no one can tell which pod to blame.
	ConnectionName string
}

// Endpoint resolves the host and port actually dialled.
//
// Host may carry its own port ("broker:5673"), which is how the missing Port
// field was worked around in practice; that keeps working, with Port winning
// when both are set.
func (c *Config) Endpoint() (host string, port int) {
	port = DefaultPort
	if c.TLS {
		port = DefaultTLSPort
	}
	host = c.Host

	if h, p, err := net.SplitHostPort(c.Host); err == nil {
		if n, convErr := strconv.Atoi(p); convErr == nil {
			host, port = h, n
		}
	}
	if n, err := strconv.Atoi(c.Port); err == nil && n > 0 {
		port = n
	}
	return host, port
}

// uri assembles the dial target.
//
// The parts used to be interpolated into a format string, which had three
// consequences. A password containing '@' moved the host boundary, so the
// client dialled a host taken from the middle of the password and offered it
// the credentials — silently, with no error. A password containing '%', or a
// vhost containing a space, produced a URI the parser rejected outright. And
// Port was never interpolated at all, so setting it did nothing.
//
// net/url escapes each component separately, which is the fix. The vhost
// becomes the path, because that is where the AMQP URI spec puts it: the
// broker reads it back as everything after the leading slash, so "/" + vhost
// round-trips for every vhost including "/" itself.
func (c *Config) uri(password string) string {
	host, port := c.Endpoint()

	scheme := "amqp"
	if c.TLS {
		scheme = "amqps"
	}

	u := url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(host, strconv.Itoa(port)),
		User:   url.UserPassword(c.UserName, password),
		Path:   "/" + c.VHost,
	}
	return u.String()
}

// GetUri returns the dial target, credentials included.
func (c *Config) GetUri() string { return c.uri(c.Password) }

// SafeUri is GetUri with the password redacted, for logs and error messages.
//
// GetUri embeds the broker password, and it was interpolated straight into the
// dial error — so a connection failure wrote the credentials to the log.
func (c *Config) SafeUri() string { return c.uri(Redacted) }

// Validate reports whether the config can be dialled at all.
func (c *Config) Validate() error {
	switch {
	case c.Host == "":
		return errors.New("kelinci: config needs a Host")
	case c.UserName == "":
		return errors.New("kelinci: config needs a UserName")
	}
	if c.Port != "" {
		if n, err := strconv.Atoi(c.Port); err != nil || n <= 0 || n > 65535 {
			return errors.New("kelinci: config Port must be a number in 1..65535")
		}
	}
	return nil
}

// ConfigBuilder builds a Config.
//
// The setters return the builder so calls chain, which is the entire point of
// the pattern and what the previous version left out. Build validates rather
// than handing back a Config that cannot be dialled.
type ConfigBuilder struct {
	cfg Config
}

// NewConfigBuilder returns a builder for a Config, with the vhost
// defaulted to "/".
func NewConfigBuilder() *ConfigBuilder {
	return &ConfigBuilder{cfg: Config{VHost: "/"}}
}

// SetHost sets the broker host. It may carry a port ("broker:5673").
func (b *ConfigBuilder) SetHost(host string) *ConfigBuilder {
	b.cfg.Host = host
	return b
}

// SetPort sets the broker port. It wins over one embedded in the host.
func (b *ConfigBuilder) SetPort(port string) *ConfigBuilder {
	b.cfg.Port = port
	return b
}

// SetUserName sets the login user.
func (b *ConfigBuilder) SetUserName(userName string) *ConfigBuilder {
	b.cfg.UserName = userName
	return b
}

// SetPassword sets the login password. It is escaped when the URI is built,
// so any character is safe here.
func (b *ConfigBuilder) SetPassword(password string) *ConfigBuilder {
	b.cfg.Password = password
	return b
}

// SetVHost sets the virtual host.
func (b *ConfigBuilder) SetVHost(vHost string) *ConfigBuilder {
	b.cfg.VHost = vHost
	return b
}

// SetTLS dials amqps, defaulting the port to 5671. A nil tlsConfig means the
// system roots.
func (b *ConfigBuilder) SetTLS(enabled bool, tlsConfig *tls.Config) *ConfigBuilder {
	b.cfg.TLS = enabled
	b.cfg.TLSConfig = tlsConfig
	return b
}

// SetHeartbeat bounds how long a dead peer goes unnoticed. Zero uses
// DefaultHeartbeat.
func (b *ConfigBuilder) SetHeartbeat(d time.Duration) *ConfigBuilder {
	b.cfg.Heartbeat = d
	return b
}

// SetChannelMax caps channels per connection. Zero lets the broker decide.
func (b *ConfigBuilder) SetChannelMax(n int) *ConfigBuilder {
	b.cfg.ChannelMax = n
	return b
}

// SetConnectionName is reported to the broker as connection_name, and is what
// the management UI lists.
func (b *ConfigBuilder) SetConnectionName(name string) *ConfigBuilder {
	b.cfg.ConnectionName = name
	return b
}

// Build returns the Config, or an error describing why it is not dialable.
func (b *ConfigBuilder) Build() (*Config, error) {
	cfg := b.cfg
	if cfg.VHost == "" {
		cfg.VHost = "/"
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// MustBuild is Build for package-level initialisation, where there is no one
// to hand an error to.
func (b *ConfigBuilder) MustBuild() *Config {
	cfg, err := b.Build()
	if err != nil {
		panic(err)
	}
	return cfg
}

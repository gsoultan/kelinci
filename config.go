package kelinci

import (
	"net"
	"strconv"

	"github.com/rabbitmq/amqp091-go"
)

// defaultPort is used when neither Port nor Host carries one.
const defaultPort = 5672

// redacted stands in for the password in SafeUri.
//
// It is deliberately alphanumeric: userinfo escaping turns "***" into
// "%2A%2A%2A", which is still redacted but reads as corruption in a log.
const redacted = "REDACTED"

type Config struct {
	Host     string
	Port     string
	UserName string
	Password string
	VHost    string
}

// uri assembles the dial target.
//
// The parts used to be interpolated into a format string, which had three
// consequences. A password containing '@' moved the host boundary, so the
// client dialled a host taken from the middle of the password and offered it
// the credentials — silently, with no error, which is how credentials leave a
// network they were meant to stay on. A password containing '%', or a vhost
// containing a space, produced a URI the parser rejected outright. And Port
// was never interpolated at all, so SetPort was a no-op and every connection
// went to 5672.
//
// amqp091.URI escapes each part separately, which is the fix.
//
// Host may carry its own port ("broker:5673"), which is how the missing Port
// was worked around in practice; that keeps working, with Port winning when
// both are set.
func (c *Config) uri() amqp091.URI {
	host, port := c.Host, defaultPort

	if h, p, err := net.SplitHostPort(c.Host); err == nil {
		if n, convErr := strconv.Atoi(p); convErr == nil {
			host, port = h, n
		}
	}
	if n, err := strconv.Atoi(c.Port); err == nil && n > 0 {
		port = n
	}

	return amqp091.URI{
		Scheme:   "amqp",
		Host:     host,
		Port:     port,
		Username: c.UserName,
		Password: c.Password,
		Vhost:    c.VHost,
	}
}

func (c *Config) GetUri() string {
	return c.uri().String()
}

// SafeUri is GetUri with the password redacted, for logs and error messages.
//
// GetUri embeds the broker password, and it was interpolated straight into the
// dial error — so a connection failure wrote the credentials to the log.
func (c *Config) SafeUri() string {
	u := c.uri()
	u.Password = redacted
	return u.String()
}

// ConfigBuilder Builder Object for Config
type ConfigBuilder struct {
	host     string
	port     string
	userName string
	password string
	vHost    string
}

// NewConfigBuilder Constructor for ConfigBuilder
func NewConfigBuilder() *ConfigBuilder {
	o := new(ConfigBuilder)
	return o
}

// Build Method which creates Config
func (c *ConfigBuilder) Build() *Config {
	o := new(Config)
	o.Host = c.host
	o.Port = c.port
	o.Password = c.password
	o.UserName = c.userName
	o.VHost = c.vHost
	return o
}

// SetHost Setter method for the field host of type string in the object ConfigBuilder
func (c *ConfigBuilder) SetHost(host string) {
	c.host = host
}

// SetPort Setter method for the field port of type string in the object ConfigBuilder
func (c *ConfigBuilder) SetPort(port string) {
	c.port = port
}

// SetUserName Setter method for the field userName of type string in the object ConfigBuilder
func (c *ConfigBuilder) SetUserName(userName string) {
	c.userName = userName
}

// SetPassword Setter method for the field password of type string in the object ConfigBuilder
func (c *ConfigBuilder) SetPassword(password string) {
	c.password = password
}

// SetVHost Setter method for the field vHost of type string in the object ConfigBuilder
func (c *ConfigBuilder) SetVHost(vHost string) {
	c.vHost = vHost
}

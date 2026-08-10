package kelinci

import (
	"testing"
	"time"
)

func testConfig() Config {
	return Config{Host: "127.0.0.1:1", UserName: "guest", Password: "s3cret", VHost: "/"}
}

// newTestConnection bypasses the pool so tests do not share state.
func newTestConnection() *Connection {
	return &Connection{config: testConfig(), lost: make(chan error, 1)}
}

// The fatal one. Close() used to close the err channel while Connect() had a
// live goroutine that sends on it when the broker drops. Reconnect() calls
// Close() first, and bootstrap calls Reconnect() at startup, so every
// connection was armed from boot: the next drop panicked in a bare goroutine,
// unrecoverable, taking the process with it.
func TestCloseDoesNotCloseTheLostChannel(t *testing.T) {
	c := newTestConnection()
	lost := c.Lost()

	c.Close()

	select {
	case _, open := <-lost:
		if !open {
			t.Fatal("Close closed the lost channel; the close watcher will panic sending on it")
		}
	default: // still open with nothing buffered, which is correct
	}

	// A send must still be safe — this is what the watcher goroutine does.
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("sending after Close panicked: %v", r)
			}
		}()
		select {
		case c.lost <- ErrConnectionClosed:
		default:
		}
	}()
}

// Close was called on every Reconnect and on shutdown paths that may run twice.
func TestCloseIsIdempotent(t *testing.T) {
	c := newTestConnection()

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("repeated Close panicked: %v", r)
		}
	}()
	c.Close()
	c.Close()
	c.Close()
}

// Close sets conn to nil, so any use afterwards used to nil-dereference.
func TestChannelReportsNotConnectedInsteadOfPanicking(t *testing.T) {
	c := newTestConnection()

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Channel panicked on a closed connection: %v", r)
		}
	}()

	if _, err := c.Channel(); err == nil {
		t.Fatal("expected an error from Channel when not connected")
	}
	if c.IsConnected() {
		t.Fatal("IsConnected must be false before Connect")
	}
}

// Reconnect slept ReconnectDelay even with nothing to close, so every process
// using it paid that delay at startup.
func TestReconnectDoesNotSleepWhenThereIsNothingToClose(t *testing.T) {
	original := ReconnectDelay
	ReconnectDelay = 3 * time.Second
	defer func() { ReconnectDelay = original }()

	c := newTestConnection()

	start := time.Now()
	_ = c.Reconnect() // fails to dial 127.0.0.1:1, which is fine
	elapsed := time.Since(start)

	if elapsed >= ReconnectDelay {
		t.Fatalf("Reconnect slept %s with no live connection to close", elapsed)
	}
}

// The dial error interpolated GetUri(), which embeds the password, so a
// connection failure wrote the broker credentials into the log.
func TestDialErrorDoesNotLeakThePassword(t *testing.T) {
	c := newTestConnection()

	err := c.Connect()
	if err == nil {
		t.Skip("something is listening on 127.0.0.1:1")
	}
	if contains(err.Error(), "s3cret") {
		t.Fatalf("the password reached the error message: %s", err)
	}
	if !contains(err.Error(), redacted) {
		t.Fatalf("expected a redacted uri, got: %s", err)
	}
}

func TestSafeUriRedactsThePassword(t *testing.T) {
	cfg := testConfig()

	if !contains(cfg.GetUri(), "s3cret") {
		t.Fatal("GetUri is expected to carry the password; it is used to dial")
	}
	if contains(cfg.SafeUri(), "s3cret") {
		t.Fatalf("SafeUri leaked the password: %s", cfg.SafeUri())
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

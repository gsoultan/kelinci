# Migrating from v0.5 to v0.6

v0.6 is a breaking release. The module path is unchanged — v0 permits breaking
changes — so `go get github.com/gsoultan/kelinci@v0.6.0` is the whole upgrade,
and the compiler will point at everything that needs attention.

The break was not optional. The old interfaces carried `amqp091.Delivery`,
`amqp091.Publishing` and `amqp091.Table` in their signatures, and none of those
types exist in RabbitMQ's stream protocol. Supporting streams meant the message
type had to stop naming a transport.

## The short version

| v0.5 | v0.6 |
| --- | --- |
| `kelinci.NewConnection(name, cfg)` (global pool) | `kelinci.NewConnection(name, cfg, opts...)`, or `Registry.Get` to share by name |
| `conn.Reconnect()` | `conn.Ensure(ctx)` — connects only if down; `conn.Reconnect(ctx)` forces it |
| `conn.Close()` | `conn.Close() error` |
| `kelinci.ReconnectDelay = 5 * time.Second` | `kelinci.WithBackoff(kelinci.Backoff{...})` |
| `NewQueue(conn)` / `NewExchange(conn)` | `conn.DeclareTopology(ctx, kelinci.Topology{...})` |
| `NewConsumer(conn) Consumer` | `NewConsumer(conn, queue, opts...) (*Consumer, error)` |
| `c.StartConsuming(queue, func(amqp091.Delivery))` | `c.Consume(ctx, kelinci.Handler) error` |
| `NewPublisher(conn) Publisher` | `NewPublisher(conn, opts...) (*Publisher, error)` |
| `p.Publish(ctx, ex, key, amqp091.Publishing)` | `p.Publish(ctx, ex, key, *kelinci.Message)` |
| a handler is a bare `func` | `kelinci.Handler` interface, with `kelinci.HandlerFunc` to adapt a func |
| `p.SetImmediate(true)` | removed — RabbitMQ dropped support in 3.0 |
| `cfg.Build() *Config` | `cfg.Build() (*Config, error)`, or `MustBuild()` |

## Connections

The package-level pool is gone. It never evicted, so `Close` left a dead
connection in the map to be handed to every later caller, and it ignored the
config argument whenever the name already existed — a rotated password looked
applied while the process went on using the old one.

```go
// v0.5
conn := kelinci.NewConnection("app", cfg)
conn.Reconnect()

// v0.6 — one connection
conn := kelinci.NewConnection("app", cfg, kelinci.WithLogger(log))
defer conn.Close()
if err := conn.Ensure(ctx); err != nil { return err }

// v0.6 — shared by name
registry := kelinci.NewRegistry(kelinci.WithLogger(log))
defer registry.Close()
conn, err := registry.Get("app", cfg)   // same name, different config -> error
```

`Ensure` retries with jittered exponential backoff until `ctx` is done, so the
caller's deadline is what bounds it. Give publishers a timeout; give consumers
their long-lived context.

## Topology

`Queue` and `Exchange` are gone. Declare everything up front instead, and it is
re-declared automatically after every reconnect — the old consumer redialled
and went straight to `basic.consume`, so a broker restart left it retrying a
queue that no longer existed.

```go
// v0.5
q := kelinci.NewQueue(conn)
q.Declare("user.registered")
q.Bind("user.registered", "user.registered", "user.events")

// v0.6
err := conn.DeclareTopology(ctx, kelinci.Topology{
    Exchanges: []kelinci.ExchangeSpec{{Name: "user.events", Kind: "topic"}},
    Queues:    []kelinci.QueueSpec{{Name: "user.registered"}},
    Bindings:  []kelinci.BindingSpec{{
        Queue: "user.registered", Key: "user.registered", Exchange: "user.events",
    }},
})
```

Note the polarity of the durability flags. `Transient` replaced `Durable`, so
the zero value is durable: a struct literal cannot lose your topology by
leaving a field unset.

## Consuming

The handler no longer acknowledges by hand, and consuming is now stoppable.

```go
// v0.5 — no context, no way to stop, unbounded goroutines, no prefetch
go c.StartConsuming("user.registered", func(d amqp091.Delivery) {
    process(d.Body)
    d.Ack(false)
})

// v0.6
c, err := kelinci.NewConsumer(conn, "user.registered",
    kelinci.WithPrefetch(50),      // defaults to 100; never unbounded
    kelinci.WithConcurrency(8),    // defaults to 1, which preserves order
)
err = c.Consume(ctx, kelinci.HandlerFunc(func(ctx context.Context, m *kelinci.Message) error {
    return process(m.Body)
}))
```

Ack policy is now the library's:

- `nil` acknowledges.
- an error wrapping `kelinci.ErrRequeue` returns the message to the queue.
- any other error dead-letters it.

Dead-lettering is the default because requeueing is how you build a hot loop: a
message that can never succeed comes straight back, forever.

`Handler` is an interface now, with the same shape as `net/http`: wrap a
function in `kelinci.HandlerFunc` to pass it. The reason is composition —
bounded retry, dead-letter routing, tracing, metrics and idempotency are all
decorators, and a bare func gives them nothing to wrap:

```go
func tracing(next kelinci.Handler) kelinci.Handler {
    return kelinci.HandlerFunc(func(ctx context.Context, m *kelinci.Message) error {
        ctx, span := tracer.Start(ctx, "consume")
        defer span.End()
        return next.Handle(ctx, m)
    })
}

err = c.Consume(ctx, kelinci.Chain(kelinci.HandlerFunc(handle), tracing))
```

The queue also moves from `Consume` to `NewConsumer`. That is what lets this
type and `kelinci/stream.Consumer` share one interface, `core.Consumer`, so an
application can hold either without knowing which transport it got.

`Consume` returns `nil` once `ctx` is cancelled and in-flight handlers have
finished. A panicking handler now fails one message instead of the process.

## Publishing

```go
// v0.5 — returned nil as soon as the frame hit the socket
p.Publish(ctx, "user.events", "user.registered", amqp091.Publishing{Body: b})

// v0.6 — waits for the broker to confirm
p, err := kelinci.NewPublisher(conn, kelinci.WithMandatory())
err = p.Publish(ctx, "user.events", "user.registered", kelinci.NewMessage(b))
switch {
case errors.Is(err, kelinci.ErrUnroutable): // nothing was bound to receive it
case errors.Is(err, kelinci.ErrNacked):     // the broker refused it
}
```

Confirms are on by default; `WithoutConfirms()` opts out. Because `Publish` now
waits, give it a context with a deadline.

Messages default to persistent. `Message.Transient` is the opt-out, so the zero
value is the durable one.

## Configuration

`Build` validates and returns an error, and the setters chain — the previous
ones returned nothing, which is the entire point of a builder.

```go
cfg, err := kelinci.NewConfigBuilder().
    SetHost("broker.internal").
    SetPort("5673").           // this now actually takes effect
    SetUserName("app").
    SetPassword(os.Getenv("BROKER_PASSWORD")).
    SetConnectionName("orders-api").   // shows up in the management UI
    Build()
```

Two fixes worth knowing about even if your config does not change:

- **`Port` was dead.** It was never interpolated into the URI, so every
  connection went to 5672 whatever you set. If you worked around it by putting
  the port in `Host` (`"broker:5673"`), that still works.
- **Credentials were not escaped.** A password containing `@` moved the host
  boundary, so the client dialled a host taken from the middle of the password
  and offered it your credentials — silently. One containing `%`, or a vhost
  with a space, made the URI unparseable. If you were working around either by
  restricting your passwords, you no longer need to.

## Where the types live

`Message`, `Handler`, `Config`, `Backoff`, the offset types and the sentinel
errors moved to `github.com/gsoultan/kelinci/core`, which imports nothing
outside the standard library.

**This changes nothing for callers.** The root package re-exports all of it as
type aliases, so `kelinci.Message` and `core.Message` are one type and a
handler written against either satisfies both.

It matters because `kelinci/stream` used to import the root package just to say
"message", which meant a service speaking only the native stream protocol still
compiled and linked the whole AMQP transport and `amqp091-go`. A transport
should not depend on a sibling transport. Now both depend on `core`, and
nothing links what it does not use.

## Streams

New in v0.6, and the reason for the reshape. Two paths:

**Over AMQP 0.9.1** — no plugin, no extra dependency, already in the root
package:

```go
conn.DeclareTopology(ctx, kelinci.Topology{
    Streams: []kelinci.StreamSpec{{Name: "events", MaxAge: 7 * 24 * time.Hour}},
})

c, _ := kelinci.NewConsumer(conn, "events",
    kelinci.WithPrefetch(100),                  // required: RabbitMQ refuses a stream consumer without one
    kelinci.WithConsumerName("reader"),         // required: offsets are keyed by it
    kelinci.AsStream(kelinci.OffsetFirst()),
    kelinci.WithOffsetStore(store),             // required in practice: see below
)
```

The offset store is not optional in any real deployment. Over AMQP the broker
does not track how far a consumer has read — the client supplies the offset on
every `basic.consume`. Without a store, a consumer that reconnects resumes at
its configured start offset: `next` skips everything published during the
outage, `first` replays the whole log. `NewMemoryOffsetStore` survives a
reconnect but not a restart; back it with Redis or Postgres for anything else.

**Native stream protocol** — `github.com/gsoultan/kelinci/stream`, a separate
module so that its dependencies (OpenTelemetry, zstd, lz4, snappy, murmur3)
stay out of the root. Needs the `rabbitmq_stream` plugin and port 5552. It
buys broker-stored offsets, publisher deduplication and higher throughput.

```go
env, _ := stream.Connect(cfg)
defer env.Close()

env.Declare(kelinci.StreamSpec{Name: "events", MaxAge: 7 * 24 * time.Hour})

c, _ := env.NewConsumer("events", stream.WithConsumerName("reader"))
c.Consume(ctx, handle)   // resumes from the broker's stored offset; no store to run
```

Prefer the AMQP path unless you have measured a need for what the native one
adds. It is a second transport with its own connection lifecycle, and most
teams reach for streams wanting retention and replay, which the AMQP path
already gives them.

## Release order

The two modules are versioned separately. Tag the root first, since
`stream/go.mod` requires it:

```
git tag v0.6.0 && git push origin v0.6.0
git tag stream/v0.1.0 && git push origin stream/v0.1.0
```

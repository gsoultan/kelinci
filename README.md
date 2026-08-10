# kelinci

A RabbitMQ client for Go that reconnects, re-declares its topology, waits for
the broker to confirm what it publishes, and stops when you tell it to.

Supports classic queues and streams, over AMQP 0.9.1 or — optionally — the
native stream protocol.

```
go get github.com/gsoultan/kelinci
```

The root module depends on exactly one thing, `amqp091-go`. The shared
vocabulary lives in [`kelinci/core`](core), which imports nothing outside the
standard library — that is what lets a second transport exist without
depending on the first.

## Quick start

```go
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()

cfg, err := kelinci.NewConfigBuilder().
    SetHost("localhost").
    SetUserName("guest").
    SetPassword("guest").
    SetConnectionName("orders-api").   // shows up in the management UI
    Build()

conn := kelinci.NewConnection("orders", *cfg, kelinci.WithLogger(log))
defer conn.Close()

// Declared once, and re-declared automatically after every reconnect.
err = conn.DeclareTopology(ctx, kelinci.Topology{
    Exchanges: []kelinci.ExchangeSpec{{Name: "user.events", Kind: "topic"}},
    Queues:    []kelinci.QueueSpec{{Name: "user.registered"}},
    Bindings:  []kelinci.BindingSpec{{
        Queue: "user.registered", Key: "user.registered", Exchange: "user.events",
    }},
})

consumer, err := kelinci.NewConsumer(conn, "user.registered",
    kelinci.WithPrefetch(50),
    kelinci.WithConcurrency(8),
)

// Returns nil once ctx is cancelled and in-flight handlers have finished.
err = consumer.Consume(ctx, kelinci.HandlerFunc(func(ctx context.Context, m *kelinci.Message) error {
    return process(m.Body)   // nil acks; an error dead-letters
}))
```

Publishing waits for the broker:

```go
pub, err := kelinci.NewPublisher(conn, kelinci.WithMandatory())
defer pub.Close()

ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
defer cancel()

err = pub.Publish(ctx, "user.events", "user.registered", kelinci.NewMessage(body))
switch {
case errors.Is(err, kelinci.ErrUnroutable): // nothing was bound to receive it
case errors.Is(err, kelinci.ErrNacked):     // the broker refused it
}
```

## Middleware

`Handler` is an interface with a `HandlerFunc` adapter, the same shape as
`net/http`. Everything a consumer needs around the business logic — bounded
retry, dead-letter routing, tracing, metrics, idempotency — is a decorator:

```go
func tracing(next kelinci.Handler) kelinci.Handler {
    return kelinci.HandlerFunc(func(ctx context.Context, m *kelinci.Message) error {
        ctx, span := tracer.Start(ctx, "consume")
        defer span.End()
        return next.Handle(ctx, m)
    })
}

err = consumer.Consume(ctx, kelinci.Chain(
    kelinci.HandlerFunc(handle),
    tracing,          // outermost
    retryTwice,
))
```

`Chain` applies middleware outermost-first, in the order you read it.

## Defaults

The defaults are the ones you would have had to remember to set:

| | Default | Why |
| --- | --- | --- |
| Prefetch | 100 | Zero means the broker sends the entire ready backlog at once |
| Concurrency | 1 | Preserves per-queue order; raise it deliberately |
| Publisher confirms | on | Otherwise `Publish` returning nil means only "written to a socket" |
| Message durability | persistent | `Transient` is the opt-out, so a struct literal cannot lose data |
| Topology durability | durable | Same reasoning; `Transient` is the opt-out |
| Failed handler | dead-letter | Requeueing a message that can never succeed is a hot loop |
| Heartbeat | 10s | `DialConfig` would otherwise negotiate heartbeats off entirely |
| Reconnect | exponential, jittered | A flat delay brings a whole fleet back at the same instant |

## Streams

A stream keeps its messages after they are read, so consumers can replay it by
offset. There are two ways to reach one.

### Over AMQP 0.9.1 — start here

No plugin, no extra dependency, same connection.

```go
conn.DeclareTopology(ctx, kelinci.Topology{
    Streams: []kelinci.StreamSpec{{
        Name:           "events",
        MaxAge:         7 * 24 * time.Hour,
        MaxLengthBytes: 20 << 30,
    }},
})

consumer, err := kelinci.NewConsumer(conn, "events",
    kelinci.WithPrefetch(100),
    kelinci.WithConsumerName("reader"),
    kelinci.AsStream(kelinci.OffsetFirst()),
    kelinci.WithOffsetStore(store),
)
```

**The offset store matters.** Over AMQP the broker does not remember how far a
consumer has read; the client supplies the offset on every `basic.consume`.
Without a store, a reconnect resumes at the configured start offset — `next`
skips everything published during the outage, `first` replays the entire log.
`NewMemoryOffsetStore` survives a reconnect but not a restart; back it with
Redis or Postgres for anything that matters.

Two settings are enforced rather than defaulted, because RabbitMQ rejects the
alternative: a stream consumer needs a non-zero prefetch, and offset tracking
needs a stable consumer name and concurrency of 1.

### Native stream protocol

```
go get github.com/gsoultan/kelinci/stream
```

A separate module, so its dependencies — OpenTelemetry, zstd, lz4, snappy,
murmur3 — stay out of the root. Needs the `rabbitmq_stream` plugin and port
5552.

```go
env, err := stream.Connect(cfg)
defer env.Close()

env.Declare(kelinci.StreamSpec{Name: "events", MaxAge: 7 * 24 * time.Hour})

consumer, err := env.NewConsumer("events", stream.WithConsumerName("reader"))
err = consumer.Consume(ctx, handle)   // resumes from the broker's stored offset
```

It buys broker-stored offsets, publisher deduplication and higher throughput.
Prefer the AMQP path unless you have measured a need for those: it is a second
transport with its own connection lifecycle, and most teams reach for streams
wanting retention and replay, which the AMQP path already provides.

| | AMQP 0.9.1 | Native protocol |
| --- | --- | --- |
| Port | 5672 | 5552 |
| Broker setup | none (core since 3.9) | `rabbitmq_stream` plugin |
| Offsets | yours to store | stored by the broker |
| Dependencies | amqp091-go | + otel, zstd, lz4, snappy, murmur3 |
| Dedup, super streams | no | yes |

## Version requirements

- Go 1.23+ (root and `kelinci/core`), Go 1.25+ (`kelinci/stream`)
- RabbitMQ 3.9+ for streams, 3.11+ for super streams and single active
  consumer, 3.13+ for stream filtering

## Testing

```bash
go test -race ./...          # unit tests, no broker needed
```

Integration tests need a real broker and are behind a build tag:

```bash
podman run -d -p 5672:5672 -p 5552:5552 --name rabbitmq rabbitmq:4-management
podman exec rabbitmq rabbitmq-plugins enable rabbitmq_stream

KELINCI_TEST_HOST=localhost go test -tags integration -race ./...
cd stream && KELINCI_TEST_HOST=localhost go test -tags integration -race ./...
```

They cover what cannot be observed without a broker: channel exhaustion,
publisher confirms and returns, reconnect topology recovery, graceful
shutdown, and stream offset resumption.

## Migrating from v0.5

See [MIGRATION.md](MIGRATION.md). v0.6 is a breaking release; the compiler will
find everything.

## Examples

- [`example/`](example) — classic queue, with signal handling and graceful shutdown
- [`example/amqp-stream/`](example/amqp-stream) — a stream over AMQP, with an offset store
- [`stream/example/`](stream/example) — the native stream protocol

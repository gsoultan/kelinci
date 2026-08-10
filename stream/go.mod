// kelinci/stream is a separate module on purpose.
//
// The native stream client pulls in OpenTelemetry, zstd, lz4, snappy and
// murmur3. Keeping it here means the root module depends on exactly one thing
// — amqp091-go — and only services that actually speak the stream protocol pay
// for the rest.
//
// The replace applies to local development only; it is ignored by anything
// that depends on this module, which resolves the require below instead. Tag
// the root module before tagging this one.
module github.com/gsoultan/kelinci/stream

go 1.25.0

require (
	github.com/gsoultan/kelinci v0.6.0
	github.com/rabbitmq/rabbitmq-stream-go-client v1.8.3
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/go-logr/logr v1.4.3 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/golang/snappy v1.0.0 // indirect
	github.com/klauspost/compress v1.19.1 // indirect
	github.com/pierrec/lz4 v2.6.1+incompatible // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/spaolacci/murmur3 v1.1.0 // indirect
	go.opentelemetry.io/auto/sdk v1.2.1 // indirect
	go.opentelemetry.io/otel v1.44.0 // indirect
	go.opentelemetry.io/otel/metric v1.44.0 // indirect
	go.opentelemetry.io/otel/trace v1.44.0 // indirect
)

replace github.com/gsoultan/kelinci => ../

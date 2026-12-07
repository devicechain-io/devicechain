// The module path ends in /nats-server so that ko names the binary nats-server, which is what
// the nats chart's preStop hook runs (see main.go). The image is named after this directory.
module github.com/devicechain-io/dc-broker/nats-server

go 1.26.0

// The image is built from this file alone (GOWORK=off, see build_paths_test.go), so go.work's
// toolchain line does not reach it: this one does, and must equal it. It is what carries the
// standard library's security fixes into the broker.
toolchain go1.27.4

require (
	github.com/eclipse/paho.mqtt.golang v1.5.2
	github.com/nats-io/jwt/v2 v2.8.3
	github.com/nats-io/nats-server/v2 v2.15.3
	github.com/nats-io/nats.go v1.56.0
	github.com/nats-io/nkeys v0.4.18
)

require (
	github.com/antithesishq/antithesis-sdk-go v0.9.0-default-no-op // indirect
	github.com/google/go-tpm v0.9.8 // indirect
	github.com/gorilla/websocket v1.5.4-0.20250319132907-e064f32e3674 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/minio/highwayhash v1.0.4 // indirect
	github.com/nats-io/nuid v1.0.1 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/time v0.16.0 // indirect
)

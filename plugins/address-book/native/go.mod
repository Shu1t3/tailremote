module github.com/Shu1t3/tailremote/plugins/address-book/native

go 1.26.0

require (
	github.com/Shu1t3/tailremote/plugins/address-book/transport v0.0.0
	github.com/gorilla/websocket v1.5.3
	github.com/pion/ice/v4 v4.4.10
	golang.org/x/sys v0.50.0
	golang.org/x/term v0.48.0
)

require (
	github.com/google/uuid v1.6.0 // indirect
	github.com/pion/dtls/v3 v3.1.9 // indirect
	github.com/pion/logging v0.2.4 // indirect
	github.com/pion/mdns/v2 v2.2.2 // indirect
	github.com/pion/randutil v0.1.0 // indirect
	github.com/pion/stun/v4 v4.0.1 // indirect
	github.com/pion/transport/v5 v5.0.1 // indirect
	github.com/pion/turn/v5 v5.1.2 // indirect
	github.com/wlynxg/anet v0.0.5 // indirect
	golang.org/x/crypto v0.48.0 // indirect
	golang.org/x/net v0.49.0 // indirect
	golang.org/x/time v0.14.0 // indirect
)

replace github.com/Shu1t3/tailremote/plugins/address-book/transport => ../transport

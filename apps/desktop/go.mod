module github.com/meshploy/apps/desktop

go 1.26.12

require (
	github.com/google/uuid v1.6.0
	github.com/grandcat/zeroconf v1.0.0
	github.com/meshploy/packages/client v0.0.0
	github.com/wailsapp/wails/v3 v3.1.0
)

require (
	github.com/cenkalti/backoff v2.2.1+incompatible // indirect
	github.com/coder/websocket v1.8.14 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/go-ole/go-ole v1.3.0 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/miekg/dns v1.1.27 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/term v0.49.0 // indirect
)

// Built with GOWORK=off: the app is not in go.work, so the API's and proxy's
// images (which run go work sync over every workspace module) never fetch
// Wails and its tree. The client is the monorepo's own.
replace github.com/meshploy/packages/client => ../../packages/client

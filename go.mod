module github.com/Matbe34/lankir

go 1.27.0

toolchain go1.27.4

require (
	github.com/digitorus/pdfsign v1.0.0
	github.com/digitorus/timestamp v0.0.0-20260914073129-b4b58b92aa51
	github.com/gen2brain/go-fitz v1.28.2
	github.com/github/smimesign v0.2.0
	github.com/godbus/dbus/v5 v5.2.4
	github.com/google/uuid v1.6.0
	github.com/miekg/pkcs11 v1.1.2
	github.com/pdfcpu/pdfcpu v0.16.4
	github.com/spf13/cobra v1.10.2
	github.com/spf13/pflag v1.1.0
	github.com/wailsapp/wails/v3 v3.1.0
	golang.org/x/crypto v0.61.0
	golang.org/x/image v0.49.0
	golang.org/x/term v0.49.0
	software.sslmate.com/src/go-pkcs12 v0.7.4
)

require (
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/digitorus/pdf v0.3.0 // indirect
	github.com/digitorus/pkcs7 v0.0.0-20261104125046-a476de3098e4 // indirect
	github.com/ebitengine/purego v0.11.3 // indirect
	github.com/go-ole/go-ole v1.3.0 // indirect
	github.com/hhrutter/tiff v1.0.7 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/mattetti/filebuffer v1.0.1 // indirect
	github.com/mattn/go-runewidth v0.0.31 // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/xdg-go/stringprep v1.0.4 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/github/smimesign => github.com/nikwo/smimesign-fork v0.0.0-20221130091550-0956e442b5b6

replace github.com/digitorus/pdfsign => github.com/Matbe34/pdfsign v1.0.1-0.20261215132933-e0367e7d684d

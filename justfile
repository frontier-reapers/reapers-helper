set windows-shell := ["powershell.exe", "-NoLogo", "-Command"]

version_pkg := "github.com/frontier-reapers/reapers-helper/internal/version.Version"
test_tags := if os() == "linux" { "-tags webkit2_41" } else { "" }

# List available recipes
default:
    @just --list

# Run unit tests with the race detector
test *args='./...':
    go test -race -count=1 {{test_tags}} {{args}}

# Run go vet
vet:
    go vet {{test_tags}} ./...

# Run local vet and unit test checks
check: vet test

# Run the pinned govulncheck module graph scan
[unix]
vuln:
    GOTOOLCHAIN=go1.27.5+auto go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -scan=module

# Run the pinned govulncheck module graph scan
[windows]
vuln:
    $env:GOTOOLCHAIN='go1.27.5+auto'; go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -scan=module

# Run all configured pre-commit hooks
pre-commit:
    pre-commit run --all-files

# Install the repository pre-commit Git hook
pre-commit-install:
    pre-commit install

# Format Go source files
fmt:
    gofmt -w .

# Tidy Go module dependencies
tidy:
    go mod tidy

# Run the Wails desktop app in development mode
dev:
    wails dev

# Build the production desktop binary for Linux
[linux]
build version='dev':
    mkdir -p dist
    go build -tags "desktop,production,webkit2_41" -ldflags "-s -w -X {{version_pkg}}={{version}}" -o dist/reapers-helper .

# Build the production desktop binary for macOS
[macos]
build version='dev':
    mkdir -p dist
    go build -tags "desktop,production" -ldflags "-s -w -X {{version_pkg}}={{version}}" -o dist/reapers-helper .

# Build the production desktop binary for Windows
[windows]
build version='dev':
    New-Item -ItemType Directory -Force -Path dist | Out-Null
    go build -tags "desktop,production,wv2runtime.browser" -ldflags "-H windowsgui -X {{version_pkg}}={{version}}" -o dist/reapers-helper.exe .

# Build the desktop app via the Wails CLI
build-wails version='dev':
    wails build -s -skipbindings -nosyncgomod -m -webview2 browser -ldflags "-X {{version_pkg}}={{version}}"

# Remove build artifacts
[unix]
clean:
    rm -rf dist build/bin

# Remove build artifacts
[windows]
clean:
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue dist, build/bin

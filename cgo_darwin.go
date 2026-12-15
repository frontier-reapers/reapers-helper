//go:build darwin && cgo && (dev || production)

package main

// Wails v2's darwin desktop frontend imports <UniformTypeIdentifiers/UTType.h>
// when present in the macOS SDK and references UTType, but relies on the
// `wails build` CLI to inject CGO_LDFLAGS="-framework UniformTypeIdentifiers".
// Declaring the framework here allows plain `go build` invocations (including
// CI and release builds) to link cleanly on macOS.

/*
#cgo LDFLAGS: -framework UniformTypeIdentifiers
*/
import "C"

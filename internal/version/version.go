// Package version holds build-time version metadata injected via -ldflags.
package version

// Version is the semantic release tag (for example "v0.2.0") injected during release builds.
// Local development builds default to "dev", which disables automatic self-updates.
var Version = "dev"

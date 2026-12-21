// Package version holds build-time version metadata injected via -ldflags.
package version

// Version is the semantic release tag (for example "v0.2.0") injected during release builds.
// Local development builds default to "dev", which disables update checks.
var Version = "dev"

// StoreProductID is the optional 12-character Microsoft Store Product ID (for example
// "9NBLGGH4NNS1") injected during release builds so MSIX installs deep-link directly to
// the Reapers Helper Microsoft Store listing when updates are available.
var StoreProductID = ""

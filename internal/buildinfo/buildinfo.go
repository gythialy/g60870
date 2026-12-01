// Package buildinfo exposes build metadata for diagnostics.
package buildinfo

// Version is the version reported by diagnostics. It is overridden at release
// time with -ldflags "-X .../internal/buildinfo.Version=v0.1.0".
var Version = "dev"

// Package version holds the engine version string.
//
// It is injected at build time via -ldflags "-X guiliu/engine/internal/version.Version=..."
// and falls back to the constant below for development builds.
package version

// Version is the semantic version of the engine and the desktop app.
var Version = "0.1.0"

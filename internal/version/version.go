package version

import "fmt"

// Injected via -ldflags at build time (see scripts/build.ps1).
var (
	Version   = "0.6.0"
	Commit    = "dev"
	BuildDate = ""
)

// Display returns a concise human-readable version string such as "v0.6.0" or "v0.6.0 (a1b2c3d · 2026-12-12)".
func Display() string {
	v := Version
	if v == "" {
		v = "0.6.0"
	}
	if v[0] != 'v' {
		v = "v" + v
	}
	if Commit != "" && Commit != "dev" && BuildDate != "" {
		return fmt.Sprintf("%s (%s · %s)", v, Commit, BuildDate)
	}
	if Commit != "" && Commit != "dev" {
		return fmt.Sprintf("%s (%s)", v, Commit)
	}
	return v
}

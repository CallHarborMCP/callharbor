// Package buildinfo reports the build version that the server, the MCP endpoint and
// backup manifests all share. Release and candidate builds stamp it with
// -ldflags "-X .../internal/buildinfo.version=VALUE" (the Dockerfile's VERSION build
// argument). Other builds fall back to the module version from build info, then "dev".
package buildinfo

import "runtime/debug"

// version is set at link time. It is unexported so only the linker flag above can set it.
var version string

// Version returns the stamped build version, else the module version from build info,
// else "dev".
func Version() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return info.Main.Version
}

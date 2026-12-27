package sysinfo

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// osName reports the real distro name/version from /etc/os-release
// (e.g. "Ubuntu 24.04", "Rocky Linux 9.4") instead of the bare
// runtime GOOS ("linux") the panel used to show for every node (#70).
// Falls back to GOOS when os-release is missing/unparseable.
func osName() string {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return runtime.GOOS
	}
	if name := parseOSRelease(string(data)); name != "" {
		return name
	}
	return runtime.GOOS
}

// parseOSRelease extracts "NAME VERSION_ID" from os-release content.
// NAME+VERSION_ID is preferred over PRETTY_NAME (which carries extra
// codename noise, e.g. "Ubuntu 24.04.1 LTS"); PRETTY_NAME is the
// fallback when either field is missing.
func parseOSRelease(content string) string {
	fields := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if unq, err := strconv.Unquote(value); err == nil {
			value = unq
		} else {
			value = strings.Trim(value, `"'`)
		}
		fields[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	name, version := fields["NAME"], fields["VERSION_ID"]
	switch {
	case name != "" && version != "":
		// NAME sometimes already ends with the version; don't repeat it.
		if strings.HasSuffix(name, " "+version) {
			return name
		}
		return name + " " + version
	case fields["PRETTY_NAME"] != "":
		return fields["PRETTY_NAME"]
	case name != "":
		return name
	default:
		return ""
	}
}

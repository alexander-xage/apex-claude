package shell

import (
	"os"
	"strings"
)

// BuildChannel is "active" for the daily-driver build and "canary" when built with
// -ldflags="-X apex/app/internal/shell.BuildChannel=canary".
var BuildChannel = "active"

// IsCanary reports whether this process is running on the Canary channel.
func IsCanary() bool {
	if strings.EqualFold(strings.TrimSpace(BuildChannel), "canary") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(os.Getenv("APEXCODE_CHANNEL")), "canary")
}

// ChannelName returns "canary" or "active".
func ChannelName() string {
	if IsCanary() {
		return "canary"
	}
	return "active"
}

// AppDisplayName returns the native window title and state directory name for the active build channel.
func AppDisplayName() string {
	if IsCanary() {
		return "ApexCode Canary"
	}
	return "ApexCode"
}

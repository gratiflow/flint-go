package commands

import (
	"runtime/debug"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/gratiflow/flint-go/internal/buildversion"
)

const defaultSDKRange = "^1.0.0"

var currentFlintVersion = func() string {
	info, _ := debug.ReadBuildInfo()
	return buildversion.Flint(info)
}

// OverrideFlintVersionForTest temporarily overrides the detected Flint version
// for tests and returns a restore callback.
func OverrideFlintVersionForTest(version string) func() {
	prev := currentFlintVersion
	currentFlintVersion = func() string { return version }
	return func() {
		currentFlintVersion = prev
	}
}

func isPrerelease(v string) bool {
	return semver.IsValid(v) && semver.Prerelease(v) != ""
}

func sdkDependencySpec(v string) string {
	if isPrerelease(v) {
		return strings.TrimPrefix(v, "v")
	}
	return defaultSDKRange
}

func assetsInstallCommand(v string) string {
	if semver.IsValid(v) {
		return "go get github.com/gratiflow/flint-go-assets@" + v
	}
	return "go get github.com/gratiflow/flint-go-assets@<flint-tag> (use the release tag matching github.com/gratiflow/flint-go)"
}

func npmInstallSpec(v string) string {
	if isPrerelease(v) {
		return "@" + strings.TrimPrefix(v, "v")
	}
	return "@latest"
}

func goUpgradeTag(v string) string {
	if isPrerelease(v) {
		return "@" + v
	}
	return "@latest"
}

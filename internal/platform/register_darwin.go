package platform

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
)

const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

// Register registers the app bundle exe lives in (nzblnk-turbo.app/Contents/MacOS/...).
// macOS keeps no single "previous handler" that could be restored; Unregister removes
// this bundle from LaunchServices, so the other registered app takes over again.
// The bundle passes no arguments: args are not used (debug = true in the configuration
// gives the debug log).
func Register(d Dirs, exe string, args ...string) (string, error) {
	macos := filepath.Dir(exe)
	if filepath.Base(macos) != "MacOS" {
		return "", errors.New("run --register from inside nzblnk-turbo.app (Contents/MacOS); see the release zip")
	}
	bundle := filepath.Dir(filepath.Dir(macos))
	if out, err := exec.Command(lsregister, "-f", bundle).CombinedOutput(); err != nil {
		return "", fmt.Errorf("lsregister: %v: %s", err, out)
	}
	_ = savePrevious(d, bundle)
	return bundle, nil
}

// Unregister removes the bundle from LaunchServices.
func Unregister(d Dirs) (string, error) {
	bundle, err := loadPrevious(d)
	if err != nil {
		return "", err
	}
	if out, err := exec.Command(lsregister, "-u", bundle).CombinedOutput(); err != nil {
		return "", fmt.Errorf("lsregister: %v: %s", err, out)
	}
	return bundle, nil
}

package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/macapp"
)

// AppZip is the release file of the macOS app.
func AppZip(tag string) string { return fmt.Sprintf("nzblnk-turbo_%s_macos-universal.zip", tag) }

// BundleOf returns the app exe is the program of (X.app/Contents/Resources/nzblnk-turbo),
// or "".
func BundleOf(exe string) string {
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	res := filepath.Dir(exe)
	if filepath.Base(res) != "Resources" || filepath.Base(filepath.Dir(res)) != "Contents" {
		return ""
	}
	app := filepath.Dir(filepath.Dir(res))
	if !strings.HasSuffix(app, ".app") {
		return ""
	}
	return app
}

const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

// The macOS tools an app update uses (tests replace them).
var (
	// Unzip unpacks the app zip into dir (ditto keeps the signature and the file modes).
	Unzip = func(zip, dir string) error {
		if out, err := exec.Command("ditto", "-x", "-k", zip, dir).CombinedOutput(); err != nil {
			return fmt.Errorf("ditto: %v %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	// CheckApp checks the signature of the app unpacked.
	CheckApp = func(app string) error {
		if runtime.GOOS != "darwin" {
			return nil
		}
		if out, err := exec.Command("codesign", "--verify", "--deep", "--strict", app).CombinedOutput(); err != nil {
			return fmt.Errorf("codesign: %v %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	// Registered tells LaunchServices about the new app (the handler of nzblnk links) and
	// that the old one is gone.
	Registered = func(app, old string) {
		if runtime.GOOS != "darwin" {
			return
		}
		exec.Command(lsregister, "-u", old).Run()
		exec.Command(lsregister, "-f", app).Run()
	}
)

// ErrNotWritable: the folder of the app may not be written (the update is downloaded by
// hand then).
var ErrNotWritable = errors.New("the folder of the app may not be written")

// InstallApp downloads the release's macOS app, checks it against SHA256SUMS, unpacks it
// next to app (the same disk), checks that its program runs and is the release's, and
// puts it in the place of app; the old app is removed (a running program goes on: its
// files stay until it ends). On a failure app is left as it was.
func InstallApp(ctx context.Context, c *http.Client, r Release, app string) error {
	name := AppZip(r.Tag)
	au, su := r.asset(name), r.asset("SHA256SUMS")
	if au == "" || su == "" {
		return fmt.Errorf("the release %s has no %s or no SHA256SUMS", r.Tag, name)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(app), ".nzblnk-turbo-update-")
	if err != nil {
		return fmt.Errorf("%w (%s): %v", ErrNotWritable, filepath.Dir(app), err)
	}
	defer os.RemoveAll(tmp)
	sums, err := get(ctx, c, su, 1<<20)
	if err != nil {
		return err
	}
	want, err := sumOf(sums, name)
	if err != nil {
		return err
	}
	zip, err := get(ctx, c, au, maxSize)
	if err != nil {
		return err
	}
	if got := sha256.Sum256(zip); hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("%s does not match its checksum: not installed", name)
	}
	zf := filepath.Join(tmp, name)
	if err := os.WriteFile(zf, zip, 0o600); err != nil {
		return err
	}
	out := filepath.Join(tmp, "app")
	if err := Unzip(zf, out); err != nil {
		return err
	}
	fresh := filepath.Join(out, "nzblnk-turbo.app")
	if err := CheckApp(fresh); err != nil {
		return err
	}
	vctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	v, err := exec.CommandContext(vctx, filepath.Join(fresh, "Contents", "Resources", "nzblnk-turbo"), "--version").Output()
	if err != nil || !strings.Contains(string(v), r.Tag) {
		return fmt.Errorf("the program of the new app does not run as %s (%v): not installed", r.Tag, err)
	}
	// its starter compiled again with this Mac's tools (the release's comes from an older
	// macOS and can hang on a newer one); if that fails, the release's stays
	macapp.Renew(fresh)
	old := app + ".old"
	if err := removeOld(old); err != nil {
		return err
	}
	if err := os.Rename(app, old); err != nil {
		return fmt.Errorf("%w: %v", ErrNotWritable, err)
	}
	if err := os.Rename(fresh, app); err != nil {
		os.Rename(old, app)
		return err
	}
	Registered(app, old)
	removeOld(old)
	return nil
}

// removeOld removes an app an update put aside (X.app.old), if there is one.
func removeOld(old string) error {
	if !strings.HasSuffix(old, ".app.old") {
		return nil
	}
	if _, err := os.Stat(filepath.Join(old, "Contents")); err != nil {
		return nil
	}
	return os.RemoveAll(old)
}

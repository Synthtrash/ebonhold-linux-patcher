package ui

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func tapButton(t *testing.T, content fyne.CanvasObject, text string) {
	t.Helper()
	button, ok := findControl(content, func(button *widget.Button) bool { return button.Text == text })
	if !ok || button.Disabled() {
		t.Fatalf("%q is not available", text)
	}
	test.Tap(button)
}

type playTestAPI struct {
	windowTestAPI
	manifestRequests atomic.Int32
}

const playTestPatch = "updated patch"

func (a *playTestAPI) Games(ctx context.Context, token string) (launcher.Manifest, error) {
	a.manifestRequests.Add(1)
	return a.windowTestAPI.Games(ctx, token)
}

func (*playTestAPI) DownloadURL(context.Context, string, string) (string, error) {
	return "https://files.example/patch", nil
}

func (*playTestAPI) Download(_ context.Context, _ string, dst io.Writer) error {
	_, err := io.WriteString(dst, playTestPatch)
	return err
}

func TestSetupEnablesPlayAfterChoosingABottle(t *testing.T) {
	const patch = "Data/patch-test.MPQ"
	dir := t.TempDir()
	marker := filepath.Join(dir, "launched")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LAUNCH_TEST_MARKER", marker)
	if err := os.WriteFile(filepath.Join(dir, "bottles-cli"), []byte(`#!/bin/sh
set -eu
case "$1" in
--json) printf '%s\n' '{"Test bottle":{}}' ;;
run)
    if [ "${LAUNCH_TEST_NO_DISPLAY:-}" = "1" ]; then
        printf '\033[31m%s\033[0m\n' '011c:err:winediag:nodrv_CreateWindow L"Make sure that your X server is running and that $DISPLAY is set correctly."' >&2
        printf '%s\n' 'game path=/home/private/secret token=private-fixture' >&2
        exit 0
    fi
    {
        printf '%s\n' "$@"
        if [ -f Data/patch-test.MPQ ]; then
            cat Data/patch-test.MPQ
        else
            printf 'patch missing'
        fi
    } > "$LAUNCH_TEST_MARKER.tmp"
    mv "$LAUNCH_TEST_MARKER.tmp" "$LAUNCH_TEST_MARKER"
    ;;
*) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	hash := md5.Sum([]byte(playTestPatch))
	api := &playTestAPI{}
	api.token = "test-token"
	api.manifest = launcher.Manifest{Success: true, Data: launcher.ManifestData{Games: []launcher.Game{{
		Slug: "roguelike-prod", Files: []launcher.ManifestFile{{ID: "1", Path: patch, Hash: base64.StdEncoding.EncodeToString(hash[:])}},
	}}}}
	ticks := make(chan time.Time, 1)
	w, driver, root := openTestWindowWithToken(t, api, ticks, api.token, func(context.Context) ([]launcher.NewsArticle, error) {
		return []launcher.NewsArticle{
			{ID: 2, Title: "Realm update"},
			{ID: 1, Title: "Release notes"},
		}, nil
	})
	driver.until(t, "Home launch action after sign-in", func() bool {
		_, found := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Set up launch" })
		return found
	})
	tapButton(t, w.Content(), "Set up launch")
	tapButton(t, w.Content(), "Steam")
	tapButton(t, w.Content(), "Bottles (native)")
	tapButton(t, w.Content(), "Home")
	if _, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "Bottle name needed" }); !found {
		t.Fatal("Home does not explain the missing Bottles target")
	}
	tapButton(t, w.Content(), "Set up launch")
	tapButton(t, w.Content(), "Continue")
	if _, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "One more step before you can play" }); !found {
		t.Fatal("Setup does not explain why Play is unavailable")
	}
	if _, found := findControl(w.Content(), func(*widget.Accordion) bool { return true }); found {
		t.Fatal("Setup shows advanced launch commands before the bottle is selected")
	}
	tapButton(t, w.Content(), "Choose a bottle…")
	popup := w.Canvas().Overlays().Top()
	form, ok := findControl(popup, func(*widget.Form) bool { return true })
	if !ok {
		t.Fatal("launch target form is missing")
	}
	field := slices.IndexFunc(form.Items, func(item *widget.FormItem) bool { return item.Text == "Bottle name" })
	if field < 0 {
		t.Fatal("Bottles selection did not open a bottle name field")
	}
	picker := form.Items[field].Widget.(*widget.SelectEntry)
	driver.until(t, "discovered bottles", func() bool { return picker.PlaceHolder == "Select or type a bottle name" })
	test.Tap(picker.ActionItem.(*widget.Button))
	menu, ok := w.Canvas().Focused().(*widget.PopUpMenu)
	if !ok {
		t.Fatal("detected bottles are not selectable")
	}
	menu.TypedKey(&fyne.KeyEvent{Name: fyne.KeyDown})
	menu.TypedKey(&fyne.KeyEvent{Name: fyne.KeyReturn})
	if picker.Text != "Test bottle" {
		t.Fatalf("choosing the discovered bottle selected %q", picker.Text)
	}
	tapButton(t, popup, "Save")
	if _, ok := findControl(w.Content(), func(label *widget.Label) bool {
		return label.Text == "Bottles (native) · Test bottle"
	}); !ok {
		t.Fatal("review does not show the saved Bottles target")
	}
	tapButton(t, w.Content(), "Go to Home")
	if _, found := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Set up launch" }); found {
		t.Fatal("Home still asks for launch setup after selecting a bottle")
	}
	tapButton(t, w.Content(), "Settings")
	settings := w.Canvas().Overlays().Top()
	flags, ok := findControl(settings, func(entry *widget.Entry) bool { return entry.PlaceHolder == "-windowed" })
	if !ok {
		t.Fatal("Bottles launch arguments are missing from Settings")
	}
	flags.SetText("-windowed\n--name=two words")
	tapButton(t, settings, "Save")

	expectLaunch := func(patchState string) {
		t.Helper()
		want := "run\n--bottle=Test bottle\n--executable=" + filepath.Join(root, "Wow.exe") + "\n--\n-windowed\n--name=two words\n" + patchState
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			args, err := os.ReadFile(marker)
			if err == nil {
				if string(args) != want {
					t.Fatalf("Bottles received %q, want %q", args, want)
				}
				if err := os.Remove(marker); err != nil {
					t.Fatal(err)
				}
				return
			}
			if !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		t.Fatal("Bottles did not launch")
	}

	token := filepath.Join(root, ".updaterToken")
	if err := os.Remove(token); err != nil {
		t.Fatal(err)
	}
	ticks <- time.Now()
	driver.until(t, "updater signed out", func() bool {
		_, found := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Sign in" })
		return found
	})
	driver.until(t, "both Home news headlines loaded", func() bool {
		_, found := findControl(w.Content(), func(link *widget.Hyperlink) bool { return link.Text == "Release notes" })
		return found
	})
	desktopSize := w.Canvas().Size()
	w.Resize(fyne.NewSize(710, 382))
	play, ok := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Play" })
	if !ok {
		t.Fatal("Play is missing on Home")
	}
	test.TapCanvas(w.Canvas(), driver.AbsolutePositionForObject(play).AddXY(play.Size().Width/2, play.Size().Height/2))
	expectLaunch("patch missing")
	w.Resize(desktopSize)
	if got := api.manifestRequests.Load(); got != 0 {
		t.Fatalf("Play made %d manifest requests with update checks off", got)
	}

	t.Setenv("LAUNCH_TEST_NO_DISPLAY", "1")
	tapButton(t, w.Content(), "Play")
	driver.until(t, "Wine launch failure even though Bottles returned zero", func() bool {
		_, found := findControl(w.Canvas().Overlays().Top(), func(label *widget.Label) bool {
			return label.Text == "Wine could not open the X11 display."
		})
		return found
	})
	tapButton(t, w.Canvas().Overlays().Top(), "Copy details")
	details := w.Clipboard().Content()
	if !strings.Contains(details, "Wine could not open the X11 display.") ||
		!strings.Contains(details, "Desktop session:") || !strings.Contains(details, "Game app: Bottles (native)") ||
		strings.Contains(details, "/home/private/secret") || strings.Contains(details, "private-fixture") || strings.Contains(details, "nodrv_CreateWindow") {
		t.Fatal("copied launch details are incomplete or included private log output")
	}
	tapButton(t, w.Canvas().Overlays().Top(), "View local output")
	if _, found := findControl(w.Canvas().Overlays().Top(), func(entry *widget.Entry) bool {
		return strings.Contains(entry.Text, "nodrv_CreateWindow") && !strings.ContainsRune(entry.Text, '\x1b')
	}); !found {
		t.Fatal("local launch output is missing or retains terminal escapes")
	}
	tapButton(t, w.Canvas().Overlays().Top(), "Close")
	tapButton(t, w.Canvas().Overlays().Top(), "Close")
	t.Setenv("LAUNCH_TEST_NO_DISPLAY", "")

	if err := os.WriteFile(token, []byte(api.token), 0600); err != nil {
		t.Fatal(err)
	}
	ticks <- time.Now()
	driver.until(t, "updater signed in", func() bool {
		_, found := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Update files" })
		return found
	})
	tapButton(t, w.Content(), "Settings")
	settings = w.Canvas().Overlays().Top()
	check, ok := findControl(settings, func(check *widget.Check) bool { return check.Text == "Check for updates before Play" })
	if !ok {
		t.Fatal("update-before-Play option is missing from Settings")
	}
	if !check.Checked {
		t.Fatal("Check for updates before Play should be enabled by default")
	}
	// Opting out skips manifest checks on Play even when signed in.
	test.Tap(check)
	tapButton(t, settings, "Save")
	tapButton(t, w.Content(), "Play")
	expectLaunch("patch missing")
	if got := api.manifestRequests.Load(); got != 0 {
		t.Fatalf("Play made %d manifest requests with update-before-Play disabled", got)
	}
	// Re-enabling runs the pre-launch check on Play, but not on Setup Test launch.
	tapButton(t, w.Content(), "Settings")
	settings = w.Canvas().Overlays().Top()
	check, _ = findControl(settings, func(check *widget.Check) bool { return check.Text == "Check for updates before Play" })
	test.Tap(check)
	tapButton(t, settings, "Save")
	tapButton(t, w.Content(), "Setup")
	tapButton(t, w.Content(), "Continue")
	tapButton(t, w.Content(), "Continue")
	tapButton(t, w.Content(), "Test launch")
	expectLaunch("patch missing")
	if got := api.manifestRequests.Load(); got != 0 {
		t.Fatalf("Test launch made %d manifest requests with update-before-Play enabled", got)
	}
	tapButton(t, w.Content(), "Go to Home")
	tapButton(t, w.Content(), "Play")
	driver.until(t, "update and launch handoff", func() bool {
		_, found := findControl(w.Content(), func(label *widget.Label) bool {
			return label.Text == "Launch requested from Bottles (native).\nGame cache refreshed."
		})
		return found
	})
	expectLaunch(playTestPatch)
}

func TestManualPTRSetupPointsToInstall(t *testing.T) {
	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: "fixture-session"}}
	w, driver, production := openTestWindowWithToken(t, api, nil, "", nil)
	ptr := filepath.Join(t.TempDir(), "PTR")
	if err := launcher.CopyClient(context.Background(), production, ptr); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ptr, ".updaterToken"), []byte(api.token), 0600); err != nil {
		t.Fatal(err)
	}
	tapButton(t, w.Content(), "PTR")
	tapButton(t, w.Content(), "Setup")
	folder, ok := findControl(w.Content(), func(e *widget.Entry) bool {
		return strings.Contains(e.PlaceHolder, "PTR game folder")
	})
	if !ok {
		t.Fatal("PTR folder is unavailable in Setup")
	}
	folder.SetText(ptr)
	tapButton(t, w.Content(), "Continue")
	tapButton(t, w.Content(), "Continue")
	if _, ok := findControl(w.Content(), func(label *widget.Label) bool {
		return strings.Contains(label.Text, "choose Install PTR") && strings.Contains(label.Text, "usual app")
	}); !ok {
		t.Fatal("Setup did not point to first-time PTR installation before manual launch")
	}
	tapButton(t, w.Content(), "Go to Home")
	driver.until(t, "enabled Install PTR action", func() bool {
		install, ok := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Install PTR" })
		return ok && !install.Disabled()
	})
}

func TestPTRCopyRecreatesDeletedFolderAndShowsProgress(t *testing.T) {
	const token = "fixture-session"
	ticks := make(chan time.Time, 1)
	w, driver, production := openTestWindowWithToken(t, &windowTestAPI{statusTestAPI: statusTestAPI{token: token}}, ticks, token, nil)
	tapButton(t, w.Content(), "PTR")
	tapButton(t, w.Content(), "Setup")
	folder, ok := findControl(w.Content(), func(e *widget.Entry) bool {
		return strings.Contains(e.PlaceHolder, "PTR game folder")
	})
	if !ok {
		t.Fatal("PTR folder is unavailable in Setup")
	}
	destination := folder.Text
	tapButton(t, w.Content(), "Continue")
	tapButton(t, w.Content(), "Home")
	if err := os.Rename(destination, filepath.Join(t.TempDir(), "deleted-PTR")); err != nil {
		t.Fatal(err)
	}
	tapButton(t, w.Content(), "Setup")
	tapButton(t, w.Content(), "Create PTR copy…")
	form, ok := findControl(w.Canvas().Overlays().Top(), func(f *widget.Form) bool { return true })
	if !ok {
		t.Fatal("PTR destination form is unavailable")
	}
	row := slices.IndexFunc(form.Items, func(item *widget.FormItem) bool { return item.Text == "PTR folder" })
	if row < 0 {
		t.Fatal("PTR destination field is unavailable")
	}
	if got := form.Items[row].Widget.(*widget.Entry).Text; got != destination {
		t.Fatalf("suggested copy destination = %q, want the previous PTR folder %q", got, destination)
	}
	requireActivity := func(text string) {
		t.Helper()
		if _, ok := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == text }); !ok {
			t.Fatalf("missing progress message %q", text)
		}
		if _, ok := findControl(w.Content(), (*widget.ProgressBarInfinite).Running); !ok {
			t.Fatal("PTR activity bar is not running")
		}
	}
	tapButton(t, w.Canvas().Overlays().Top(), "Check space")
	requireActivity("Checking space for the PTR copy…")
	driver.until(t, "copy confirmation", func() bool {
		_, ok := findControl(w.Canvas().Overlays().Top(), func(b *widget.Button) bool { return b.Text == "Create copy" })
		return ok
	})
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("the space check created the destination: %v", err)
	}
	tapButton(t, w.Canvas().Overlays().Top(), "Create copy")
	requireActivity("Copying game files for PTR…")
	tapButton(t, w.Content(), "News")
	requireActivity("Copying game files for PTR…")
	driver.until(t, "copy completion", func() bool {
		_, active := findControl(w.Content(), (*widget.ProgressBarInfinite).Running)
		return !active
	})
	if _, ok := findControl(w.Content(), func(*widget.ProgressBarInfinite) bool { return true }); ok {
		t.Fatal("copy activity stayed visible after completion")
	}
	tapButton(t, w.Content(), "Setup")
	if _, ok := findControl(w.Content(), func(label *widget.Label) bool {
		return strings.Contains(label.Text, "Install PTR from Home before playing")
	}); !ok {
		t.Fatal("Setup no longer shows the next step after copying")
	}
	prefsStore, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := prefsStore.Load()
	if err != nil || prefs.ProductionRoot != production || prefs.PTRRoot != destination || !launcher.PTRNeedsInstall(destination) {
		t.Fatalf("invalid preferences after copy: %+v, %v", prefs, err)
	}
	if _, err := os.Stat(filepath.Join(destination, ".updaterToken")); !os.IsNotExist(err) {
		t.Fatalf("PTR inherited Production's session: %v", err)
	}
	if err := os.WriteFile(filepath.Join(destination, ".updaterToken"), []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	tapButton(t, w.Content(), "Home")
	ticks <- time.Now()
	driver.until(t, "enabled Install PTR action after recreating the folder", func() bool {
		install, ok := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Install PTR" })
		return ok && !install.Disabled()
	})
}

func TestSettingsAppliesLauncherLanguageOnSave(t *testing.T) {
	w, _ := openTestWindow(t, &windowTestAPI{}, nil)
	tapButton(t, w.Content(), "PTR")
	tapButton(t, w.Content(), "Settings")
	settings := w.Canvas().Overlays().Top()
	pick, ok := findControl(settings, func(s *widget.Select) bool {
		return slices.Equal(s.Options, []string{"English", "Français"})
	})
	if !ok {
		t.Fatal("interface language is unavailable")
	}
	pick.SetSelected("Français")
	tapButton(t, settings, "Game")
	gameLanguage, ok := findControl(settings, func(s *widget.Select) bool {
		return slices.Contains(s.Options, "Leave unchanged")
	})
	if !ok {
		t.Fatal("game language is unavailable")
	}
	gameLanguage.SetSelected("Español")
	tapButton(t, settings, "Save")
	if _, ok := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Accueil" }); !ok {
		t.Fatal("the open window did not switch to French after Save")
	}
	prefsStore, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := prefsStore.Load()
	if err != nil || prefs.LauncherLanguage != "fr" || prefs.GameSlug != "roguelike" ||
		prefs.PTRSettings.Language != "esES" || prefs.ProductionSettings.Language != "" {
		t.Fatalf("saved interface language and profile settings = %+v, %v", prefs, err)
	}
}

type catalogTestAPI struct {
	windowTestAPI
	addons []launcher.Addon
}

func (a *catalogTestAPI) Addons(_ context.Context, token string) ([]launcher.Addon, error) {
	if token != a.token {
		return nil, &launcher.HTTPError{StatusCode: 401}
	}
	if a.addons != nil {
		return a.addons, nil
	}
	return []launcher.Addon{
		{ID: 209, Name: "ElvUI", Description: "Complete UI replacement", FileSizeBytes: 2 << 20, UpdatedAt: "2026-11-15T12:00:00Z"},
		{ID: 210, Name: "Another add-on", Description: "Extra utility tools", FileSizeBytes: 512 << 10, UpdatedAt: "2026-11-10T00:00:00Z"},
	}, nil
}

func TestAddonCatalogActionFollowsProfileSignIn(t *testing.T) {
	api := &catalogTestAPI{windowTestAPI: windowTestAPI{statusTestAPI: statusTestAPI{token: "test-token"}}}
	w, driver, _ := openTestWindowWithToken(t, api, nil, api.token, nil)
	// Startup check updates Home add-on status automatically when signed in.
	driver.until(t, "Home startup add-on summary", func() bool {
		_, ok := findControl(w.Content(), func(label *widget.Label) bool {
			return label.Text == "Live · No add-ons installed"
		})
		return ok
	})
	tapButton(t, w.Content(), "Add-ons")
	var list *widget.List
	driver.until(t, "the whole signed-in catalog", func() bool {
		var ok bool
		list, ok = findControl(w.Content(), func(l *widget.List) bool {
			return l.Length() == 2
		})
		return ok
	})
	list.Select(0)
	overlay := w.Canvas().Overlays().Top()
	if overlay == nil {
		t.Fatal("selecting an add-on did not open the detail dialog")
	}
	if _, ok := findControl(overlay, func(label *widget.Label) bool {
		return label.Text == "Complete UI replacement"
	}); !ok {
		t.Fatal("Add-ons detail dialog does not show the selected add-on description")
	}
	if _, ok := findControl(overlay, func(label *widget.Label) bool {
		return strings.Contains(label.Text, "2.0 MiB") && strings.Contains(label.Text, "15 Nov 2026")
	}); !ok {
		t.Fatal("Add-ons detail dialog does not show file size and updated date")
	}
	tapButton(t, overlay, "Close")
	if removeBtn, ok := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Remove selected" }); ok && !removeBtn.Disabled() {
		t.Fatal("Remove selected should stay hidden or disabled when no launcher-managed add-ons are selected")
	}
	tapButton(t, w.Content(), "Refresh catalog")
	if _, found := findControl(w.Content(), func(button *widget.Button) bool {
		return strings.Contains(button.Text, "Sign in") || button.Text == "Check installed"
	}); found {
		t.Fatal("signed-in Add-ons view has a redundant action")
	}
	tapButton(t, w.Content(), "Setup")
	profile, ok := findControl(w.Content(), func(selectBox *widget.Select) bool { return selectBox.Selected == "Live" })
	if !ok {
		t.Fatal("Setup profile selector is missing")
	}
	profile.SetSelected("PTR")
	tapButton(t, w.Content(), "Add-ons")
	driver.until(t, "sign-in action for the other profile", func() bool {
		_, ok := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Sign in" })
		return ok
	})
}

type blockingDownloadAPI struct {
	windowTestAPI
	started chan struct{}
}

func (a *blockingDownloadAPI) DownloadURL(context.Context, string, string) (string, error) {
	return "https://files.example/big.mpq", nil
}

func (a *blockingDownloadAPI) Download(ctx context.Context, _ string, _ io.Writer) error {
	select {
	case a.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestUpdateCanBeCanceledCleanly(t *testing.T) {
	hash := md5.Sum([]byte("big patch"))
	api := &blockingDownloadAPI{started: make(chan struct{}, 1)}
	api.token = "test-session"
	api.manifest = launcher.Manifest{Success: true, Data: launcher.ManifestData{Games: []launcher.Game{{
		Slug: "roguelike-prod", Files: []launcher.ManifestFile{{ID: "1", Path: "Data/patch-big.MPQ", Hash: base64.StdEncoding.EncodeToString(hash[:])}},
	}}}}
	w, driver, _ := openTestWindowWithToken(t, api, nil, api.token, nil)
	driver.until(t, "signed-in update action", func() bool {
		button, found := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Update files" })
		return found && !button.Disabled()
	})
	tapButton(t, w.Content(), "Update files")
	<-api.started
	tapButton(t, w.Content(), "Cancel")
	driver.until(t, "canceled update state", func() bool {
		_, found := findControl(w.Content(), func(l *widget.Label) bool { return l.Text == "Update canceled." })
		return found
	})
	if w.Canvas().Overlays().Top() != nil {
		t.Fatal("canceling an update should not open an error dialog")
	}
}

func TestLauncherReleasePopupOffersUpdateAndLater(t *testing.T) {
	prevCheck := checkLauncherRelease
	prevCanUpdate := canSelfUpdateLauncher
	prevSigConfigured := releaseSignatureConfigured
	prevSelfUpdate := selfUpdateLauncher
	prevRelaunch := relaunchLauncher
	prevClose := closeAfterRelaunch
	t.Cleanup(func() {
		checkLauncherRelease = prevCheck
		canSelfUpdateLauncher = prevCanUpdate
		releaseSignatureConfigured = prevSigConfigured
		selfUpdateLauncher = prevSelfUpdate
		relaunchLauncher = prevRelaunch
		closeAfterRelaunch = prevClose
	})
	checkLauncherRelease = func(context.Context, string, bool) (launcher.ReleaseInfo, bool) {
		return launcher.ReleaseInfo{
			Version:   "v2.9.0",
			URL:       "https://github.com/synthtrash/ebonhold-linux-patcher/releases/tag/v2.9.0",
			Notes:     "New visual upgrades and self-update.",
			AssetName: "ebonhold-launcher-linux-amd64-wayland.tar.gz",
			AssetURL:  "https://github.com/synthtrash/ebonhold-linux-patcher/releases/download/v2.9.0/ebonhold-launcher-linux-amd64-wayland.tar.gz",
			SHA256URL: "https://github.com/synthtrash/ebonhold-linux-patcher/releases/download/v2.9.0/ebonhold-launcher-linux-amd64-wayland.tar.gz.sha256",
			SigURL:    "https://github.com/synthtrash/ebonhold-linux-patcher/releases/download/v2.9.0/ebonhold-launcher-linux-amd64-wayland.tar.gz.sig",
		}, true
	}
	canSelfUpdateLauncher = func(string) (string, bool) { return "/tmp/fake-launcher", true }
	releaseSignatureConfigured = func() bool { return true }
	var updated, relaunched, closed atomic.Bool
	selfUpdateLauncher = func(_ context.Context, info launcher.ReleaseInfo, _ string, onProgress func(int64, int64)) (string, error) {
		if onProgress != nil {
			onProgress(1024, 2048)
		}
		updated.Store(info.Version == "v2.9.0")
		return "/tmp/fake-launcher", nil
	}
	relaunchLauncher = func(path string) error {
		relaunched.Store(path == "/tmp/fake-launcher")
		return nil
	}
	closeAfterRelaunch = func(fyne.Window) { closed.Store(true) }

	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: "test-session"}}
	w, driver, _ := openTestWindowWithToken(t, api, nil, api.token, nil)
	driver.until(t, "launcher update popup", func() bool {
		_, ok := findControl(w.Canvas().Overlays().Top(), func(l *widget.Label) bool {
			return l.Text == "Ebonhold Launcher v2.9.0 is available."
		})
		return ok
	})
	if _, ok := findControl(w.Canvas().Overlays().Top(), func(b *widget.Button) bool { return b.Text == "Update & restart" }); !ok {
		t.Fatal("update popup is missing Update & restart option")
	}
	// Clicking Later dismisses the popup and shows the subtle top banner.
	tapButton(t, w.Canvas().Overlays().Top(), "Later")
	if _, ok := findControl(w.Content(), func(l *widget.Label) bool { return l.Text == "Launcher v2.9.0 is available." }); !ok {
		t.Fatal("clicking Later did not reveal the subtle release banner")
	}
	// Clicking Update… on the banner reopens the popup, and Update & restart runs the updater.
	tapButton(t, w.Content(), "Update…")
	tapButton(t, w.Canvas().Overlays().Top(), "Update & restart")
	driver.until(t, "launcher update completion and relaunch", func() bool {
		return updated.Load() && relaunched.Load() && closed.Load()
	})
}

func TestOfflineManagedAddonRemovalRequiresConfirmation(t *testing.T) {
	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: "unused"}}
	w, driver, root := openTestWindowWithToken(t, api, nil, "", nil)
	addonsDir := filepath.Join(root, "Interface", "AddOns")
	if err := os.MkdirAll(filepath.Join(addonsDir, "ElvUI"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(addonsDir, "ElvUI", "init.lua"), []byte("-- lua"), 0600); err != nil {
		t.Fatal(err)
	}
	stateJSON := `{"addons":{"209":{"name":"ElvUI","updated_at":"2026-11-01T00:00:00Z","folders":["ElvUI"]}}}`
	if err := os.WriteFile(filepath.Join(addonsDir, ".ebonhold-launcher-addons.json"), []byte(stateJSON), 0600); err != nil {
		t.Fatal(err)
	}

	tapButton(t, w.Content(), "Add-ons")
	var list *widget.List
	driver.until(t, "offline managed add-on list", func() bool {
		var ok bool
		list, ok = findControl(w.Content(), func(l *widget.List) bool { return l.Length() == 1 })
		return ok
	})
	// Find the rendered row checkbox inside the list's widget renderer.
	var findInRenderer func(fyne.CanvasObject) *widget.Check
	findInRenderer = func(obj fyne.CanvasObject) *widget.Check {
		if c, ok := obj.(*widget.Check); ok {
			return c
		}
		if w, ok := obj.(fyne.Widget); ok {
			for _, child := range test.WidgetRenderer(w).Objects() {
				if found := findInRenderer(child); found != nil {
					return found
				}
			}
		}
		if c, ok := obj.(*fyne.Container); ok {
			for _, child := range c.Objects {
				if found := findInRenderer(child); found != nil {
					return found
				}
			}
		}
		if s, ok := obj.(*container.Scroll); ok {
			return findInRenderer(s.Content)
		}
		return nil
	}
	list.Refresh()
	check := findInRenderer(list)
	if check == nil {
		t.Fatal("addon row checkbox not rendered")
	}
	test.Tap(check)
	tapButton(t, w.Content(), "Remove selected")
	// Canceling keeps the add-on folder in place.
	tapButton(t, w.Canvas().Overlays().Top(), "Cancel")
	if _, err := os.Stat(filepath.Join(addonsDir, "ElvUI", "init.lua")); err != nil {
		t.Fatalf("canceling removal deleted add-on: %v", err)
	}
	tapButton(t, w.Content(), "Remove selected")
	tapButton(t, w.Canvas().Overlays().Top(), "Remove")
	driver.until(t, "empty add-on list after offline removal", func() bool {
		_, ok := findControl(w.Content(), func(l *widget.Label) bool { return l.Text == "No catalog add-ons found." })
		return ok
	})
	if _, err := os.Stat(filepath.Join(addonsDir, "ElvUI")); !os.IsNotExist(err) {
		t.Fatalf("add-on folder remained after removal: %v", err)
	}
}

func TestCheckRealmsDiscoversNewGameSlugAndPersistsIsolatedProfile(t *testing.T) {
	seasonal := t.TempDir()
	if err := os.MkdirAll(filepath.Join(seasonal, "Data"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seasonal, "Wow.exe"), []byte("wow"), 0600); err != nil {
		t.Fatal(err)
	}

	api := &windowTestAPI{
		statusTestAPI: statusTestAPI{token: "valid-token"},
		manifest: launcher.Manifest{
			Success: true,
			Data: launcher.ManifestData{
				Games: []launcher.Game{
					{Slug: launcher.DefaultGameSlug, NameSideBar: "Legacy", Realmlist: "prod.example"},
					{Slug: "roguelike-fresh-1", NameSideBar: "Fresh I", Realmlist: "prod.example", FileSourceSlug: launcher.DefaultGameSlug},
					{Slug: "roguelike-seasonal", NameSideBar: "Seasonal", Realmlist: "seasonal.example"},
					{Slug: launcher.PTRGameSlug, Realmlist: "ptr.example"},
				},
			},
		},
	}
	api.online.Store(true)

	w, driver, production := openTestWindowWithToken(t, api, nil, "valid-token", nil)
	prefsStore, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}

	tapButton(t, w.Content(), "Setup")
	tapButton(t, w.Content(), "Check realms")

	const seasonalLabel = "Seasonal"
	// Unified Fresh I stays under Production; only independent Seasonal adds a new profile.
	driver.until(t, "discovered standalone seasonal profile in Setup select", func() bool {
		sel, ok := findControl(w.Content(), func(s *widget.Select) bool {
			return len(s.Options) == 3 && s.Options[0] == "Live" && s.Options[1] == seasonalLabel && s.Options[2] == "PTR"
		})
		return ok && sel != nil
	})

	// Switch to the discovered profile on Home and assign its own folder in Setup.
	tapButton(t, w.Content(), "Home")
	tapButton(t, w.Content(), seasonalLabel)
	tapButton(t, w.Content(), "Setup")
	folderEntry, ok := findControl(w.Content(), func(e *widget.Entry) bool { return e.Text == "" })
	if !ok {
		t.Fatal("empty game folder entry for new profile not found")
	}
	folderEntry.SetText(seasonal)

	// Switching back to Home should not expose the raw realmlist host/IP.
	tapButton(t, w.Content(), "Home")
	driver.until(t, "profile hint hides realmlist", func() bool {
		lbl, ok := findControl(w.Content(), func(l *widget.Label) bool {
			return l.Text == "Each game profile uses a separate folder."
		})
		return ok && lbl != nil
	})
	if lbl, ok := findControl(w.Content(), func(l *widget.Label) bool {
		return strings.Contains(l.Text, "seasonal.example")
	}); ok && lbl != nil {
		t.Fatalf("unexpected realmlist exposed on Home: %q", lbl.Text)
	}

	loaded, err := prefsStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.GameSlug != "roguelike-seasonal" ||
		loaded.ProductionRoot != production ||
		loaded.RootForProfile("roguelike-seasonal") != seasonal ||
		len(loaded.DiscoveredGames) != 4 {
		t.Fatalf("persisted preferences = %+v", loaded)
	}
}

type gatedPlayAPI struct {
	playTestAPI
	entered chan struct{}
	release chan struct{}
	gated   atomic.Bool
}

func (a *gatedPlayAPI) Games(ctx context.Context, token string) (launcher.Manifest, error) {
	if a.gated.Load() {
		select {
		case a.entered <- struct{}{}:
		case <-ctx.Done():
			return launcher.Manifest{}, ctx.Err()
		}
		select {
		case <-a.release:
		case <-ctx.Done():
			return launcher.Manifest{}, ctx.Err()
		}
	}
	return a.playTestAPI.Games(ctx, token)
}

func TestQuietPrePlayCheckStaysSilentAndPreservesHomeState(t *testing.T) {
	const patch = "Data/patch-test.MPQ"
	dir := t.TempDir()
	marker := filepath.Join(dir, "launched")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LAUNCH_TEST_MARKER", marker)
	if err := os.WriteFile(filepath.Join(dir, "bottles-cli"), []byte(`#!/bin/sh
set -eu
case "$1" in
--json) printf '%s\n' '{"Test bottle":{}}' ;;
run) printf 'ok' > "$LAUNCH_TEST_MARKER" ;;
*) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}

	hash := md5.Sum([]byte(playTestPatch))
	api := &gatedPlayAPI{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}, 1),
	}
	api.token = "test-token"
	api.manifest = launcher.Manifest{Success: true, Data: launcher.ManifestData{Games: []launcher.Game{{
		Slug: "roguelike-prod", Files: []launcher.ManifestFile{{ID: "1", Path: patch, Hash: base64.StdEncoding.EncodeToString(hash[:])}},
	}}}}

	w, driver, root := openTestWindowWithToken(t, api, nil, api.token, nil)
	if err := os.WriteFile(filepath.Join(root, patch), []byte(playTestPatch), 0600); err != nil {
		t.Fatal(err)
	}

	// Configure Bottles launch target via Setup.
	driver.until(t, "Home launch setup available", func() bool {
		_, found := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Set up launch" })
		return found
	})
	tapButton(t, w.Content(), "Set up launch")
	tapButton(t, w.Content(), "Bottles (native)")
	tapButton(t, w.Content(), "Continue")
	tapButton(t, w.Content(), "Choose a bottle…")
	popup := w.Canvas().Overlays().Top()
	form, ok := findControl(popup, func(*widget.Form) bool { return true })
	if !ok {
		t.Fatal("launch target form is missing")
	}
	field := slices.IndexFunc(form.Items, func(item *widget.FormItem) bool { return item.Text == "Bottle name" })
	if field < 0 {
		t.Fatal("Bottle name field is missing")
	}
	form.Items[field].Widget.(*widget.SelectEntry).SetText("Test bottle")
	tapButton(t, popup, "Save")
	tapButton(t, w.Content(), "Go to Home")

	driver.until(t, "initial Home Ready to play", func() bool {
		_, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "Ready to play" })
		return found
	})

	waitLaunch := func() {
		t.Helper()
		driver.until(t, "launch handoff", func() bool {
			_, found := findControl(w.Content(), func(label *widget.Label) bool {
				return strings.HasPrefix(label.Text, "Launch requested from Bottles (native).")
			})
			return found
		})
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(marker); err == nil {
				if err := os.Remove(marker); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatal("Bottles did not launch")
	}

	// 1. Fresh state: quiet pre-Play check stays on Home with "Ready to play" during and after launch.
	api.gated.Store(true)
	tapButton(t, w.Content(), "Play")
	select {
	case <-api.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("quiet pre-Play check did not request manifest")
	}
	if _, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "Ready to play" }); !found {
		t.Fatal("Home did not keep Ready to play heading during quiet pre-Play check")
	}
	if _, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "Updating Ebonhold" }); found {
		t.Fatal("quiet pre-Play check unexpectedly showed Updating Ebonhold")
	}
	api.release <- struct{}{}
	waitLaunch()
	driver.until(t, "Play re-enabled after quiet check", func() bool {
		b, found := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Play" })
		return found && !b.Disabled()
	})
	if _, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "Ready to play" }); !found {
		t.Fatal("Home did not preserve Ready to play after no-op quiet pre-Play check")
	}

	// 2. After Verify files: quiet pre-Play check preserves the verified state during and after launch.
	api.gated.Store(false)
	tapButton(t, w.Content(), "Verify files")
	driver.until(t, "verification finished", func() bool {
		_, found := findControl(w.Content(), func(label *widget.Label) bool {
			return strings.Contains(label.Text, "Verification complete")
		})
		return found
	})
	tapButton(t, w.Content(), "Home")
	driver.until(t, "Home shows verified heading", func() bool {
		_, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "Your game files are ready" })
		return found
	})

	api.gated.Store(true)
	tapButton(t, w.Content(), "Play")
	select {
	case <-api.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("second quiet pre-Play check did not request manifest")
	}
	if _, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "Your game files are ready" }); !found {
		t.Fatal("Home did not preserve verified heading during quiet pre-Play check")
	}
	if _, found := findControl(w.Content(), func(label *widget.Label) bool {
		return label.Text == "Verification checked 1 files; all matched the selected profile."
	}); !found {
		t.Fatal("Home did not preserve verified file count during quiet pre-Play check")
	}
	if _, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "Verifying game files" }); found {
		t.Fatal("quiet pre-Play check unexpectedly showed Verifying game files")
	}
	api.release <- struct{}{}
	waitLaunch()
	driver.until(t, "Play re-enabled after second quiet check", func() bool {
		b, found := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Play" })
		return found && !b.Disabled()
	})
	if _, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "Your game files are ready" }); !found {
		t.Fatal("Home did not preserve verified heading after no-op quiet pre-Play check")
	}
	if _, found := findControl(w.Content(), func(label *widget.Label) bool {
		return label.Text == "Verification checked 1 files; all matched the selected profile."
	}); !found {
		t.Fatal("Home did not preserve verified file count after no-op quiet pre-Play check")
	}
}

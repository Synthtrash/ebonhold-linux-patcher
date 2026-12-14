package ui

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

type statusTestAPI struct {
	token       string
	statusToken string
	statusCalls int
}

func (a *statusTestAPI) Login(context.Context, string, string) (string, error) {
	return "", errors.New("unexpected login")
}
func (a *statusTestAPI) Games(_ context.Context, token string) (launcher.Manifest, error) {
	if token != a.token {
		return launcher.Manifest{}, &launcher.HTTPError{StatusCode: 401}
	}
	return launcher.Manifest{}, nil
}
func (a *statusTestAPI) Status(_ context.Context, token string) (launcher.ServerStatus, error) {
	a.statusCalls++
	a.statusToken = token
	if token != a.token {
		return launcher.ServerStatus{}, &launcher.HTTPError{StatusCode: 401}
	}
	return launcher.ServerStatus{Online: true, ServerName: "test"}, nil
}
func (*statusTestAPI) Addons(context.Context, string) ([]launcher.Addon, error) { return nil, nil }
func (*statusTestAPI) DownloadURL(context.Context, string, string) (string, error) {
	return "", nil
}
func (*statusTestAPI) AddonDownloads(context.Context, string, []int64) ([]launcher.AddonDownload, error) {
	return nil, nil
}
func (*statusTestAPI) Download(context.Context, string, io.Writer) error { return nil }

func TestQueryServerStatusUsesCachedAuthentication(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	root := t.TempDir()
	const token = "cached-session-token"
	if err := os.WriteFile(filepath.Join(root, ".updaterToken"), []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	api := &statusTestAPI{token: token}

	status, authenticated, err := queryServerStatus(context.Background(), api, root)
	if err != nil || !authenticated || !status.Online {
		t.Fatalf("queryServerStatus() = %+v, authenticated=%t, err=%v", status, authenticated, err)
	}
	if api.statusToken != token || api.statusCalls != 1 {
		t.Fatalf("Status token/calls = %q/%d", api.statusToken, api.statusCalls)
	}
}

func TestQueryServerStatusWithoutSavedAuthDoesNotPrompt(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	api := &statusTestAPI{token: "cached-session-token"}

	_, authenticated, err := queryServerStatus(context.Background(), api, t.TempDir())
	if err == nil || authenticated || api.statusCalls != 0 {
		t.Fatalf("queryServerStatus() authenticated=%t, calls=%d, err=%v", authenticated, api.statusCalls, err)
	}
}

type queuedDriver struct {
	fyne.Driver
	tasks chan func()
}

func (d *queuedDriver) DoFromGoroutine(fn func(), _ bool) { d.tasks <- fn }

type queuedApp struct {
	fyne.App
	driver *queuedDriver
}

func (a *queuedApp) Driver() fyne.Driver { return a.driver }

type testWindowWithClipboard struct {
	fyne.Window
	clipboard fyne.Clipboard
}

func (w *testWindowWithClipboard) Clipboard() fyne.Clipboard { return w.clipboard }

type windowTestAPI struct {
	statusTestAPI
	online   atomic.Bool
	manifest launcher.Manifest
}

func (a *windowTestAPI) Games(ctx context.Context, token string) (launcher.Manifest, error) {
	_, err := a.statusTestAPI.Games(ctx, token)
	return a.manifest, err
}

func (a *windowTestAPI) Status(_ context.Context, token string) (launcher.ServerStatus, error) {
	if token != a.token {
		return launcher.ServerStatus{}, &launcher.HTTPError{StatusCode: 401}
	}
	return launcher.ServerStatus{Online: a.online.Load(), ServerName: "test"}, nil
}

func (d *queuedDriver) until(t *testing.T, description string, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for !ready() {
		select {
		case update := <-d.tasks:
			update()
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", description)
		}
	}
}

func findControl[T fyne.CanvasObject](obj fyne.CanvasObject, match func(T) bool) (T, bool) {
	var none T
	if obj == nil || !obj.Visible() {
		return none, false
	}
	if control, ok := obj.(T); ok && match(control) {
		return control, true
	}
	switch node := obj.(type) {
	case *container.Scroll:
		return findControl(node.Content, match)
	case *container.AppTabs:
		if tab := node.Selected(); tab != nil {
			return findControl(tab.Content, match)
		}
	case *widget.PopUp:
		return findControl(node.Content, match)
	case *fyne.Container:
		for _, child := range node.Objects {
			if control, ok := findControl(child, match); ok {
				return control, true
			}
		}
	}
	return none, false
}

func openTestWindow(t *testing.T, api *windowTestAPI, ticks <-chan time.Time) (fyne.Window, *queuedDriver) {
	w, driver, _ := openTestWindowWithToken(t, api, ticks, api.token, nil)
	return w, driver
}

func openTestWindowWithToken(t *testing.T, api launcher.API, ticks <-chan time.Time, savedToken string, fetchNews func(context.Context) ([]launcher.NewsArticle, error)) (fyne.Window, *queuedDriver, string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	production, ptr := t.TempDir(), t.TempDir()
	for _, root := range []string{production, ptr} {
		if err := os.Mkdir(filepath.Join(root, "Data"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "Wow.exe"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if savedToken != "" {
		if err := os.WriteFile(filepath.Join(production, ".updaterToken"), []byte(savedToken), 0600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs := launcher.Preferences{GameSlug: "roguelike-prod", ProductionRoot: production, PTRRoot: ptr}
	base := test.NewTempApp(t)
	driver := &queuedDriver{Driver: base.Driver(), tasks: make(chan func(), 16)}
	a := &queuedApp{App: base, driver: driver}
	fyne.SetCurrentApp(a)
	w := &testWindowWithClipboard{Window: test.NewTempWindow(t, nil), clipboard: test.NewClipboard()}
	t.Cleanup(setupWindow(w, api, "launcher", store, prefs, ticks, fetchNews))
	w.Show()
	return w, driver, production
}

func TestHomeSignInRestoresUpdateActions(t *testing.T) {
	t.Run("session only", func(t *testing.T) { testHomeSignIn(t, false) })
	t.Run("remembered login without a token", func(t *testing.T) { testHomeSignIn(t, true) })
}

func testHomeSignIn(t *testing.T, remember bool) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	api := &signInTestAPI{windowTestAPI: &windowTestAPI{statusTestAPI: statusTestAPI{token: "valid-token"}}}
	w, driver, root := openTestWindowWithToken(t, api, nil, "expired-token", nil)
	button := func(text string) (*widget.Button, bool) {
		return findControl(w.Content(), func(b *widget.Button) bool { return b.Text == text })
	}
	waitButton := func(text string) *widget.Button {
		var b *widget.Button
		driver.until(t, text, func() bool {
			var visible bool
			b, visible = button(text)
			return visible && !b.Disabled()
		})
		return b
	}
	signIn := waitButton("Sign in")
	waitButton("Sign out…")
	for _, label := range []string{"Update files", "Verify files", "Play"} {
		if _, visible := button(label); visible {
			t.Fatalf("%q is visible without authentication", label)
		}
	}
	test.Tap(signIn)
	var form *widget.Form
	driver.until(t, "sign-in form", func() bool {
		var visible bool
		form, visible = findControl(w.Canvas().Overlays().Top(), func(*widget.Form) bool { return true })
		return visible
	})
	var rememberPassword *widget.Check
	for _, item := range form.Items {
		switch item.Text {
		case "Username":
			item.Widget.(*widget.Entry).SetText("test-user")
		case "Password":
			item.Widget.(*widget.Entry).SetText("test-password")
		}
		if check, ok := item.Widget.(*widget.Check); ok && check.Text == "Remember launcher password" {
			rememberPassword = check
		}
	}
	if rememberPassword == nil || rememberPassword.Checked {
		t.Fatal("remember password is missing or opted in by default")
	}
	if remember {
		test.Tap(rememberPassword)
	}
	confirm, ok := findControl(w.Canvas().Overlays().Top(), func(button *widget.Button) bool { return button.Text == "Sign in" })
	if !ok {
		t.Fatal("sign-in confirmation is unavailable")
	}
	test.Tap(confirm)
	driver.until(t, "authenticated update actions", func() bool {
		_, update := button("Update files")
		_, verify := button("Verify files")
		_, setup := button("Set up launch")
		return update && verify && setup
	})
	if _, visible := button("Play"); visible {
		t.Fatal("Home offers Play without a launch target")
	}
	token, err := (&launcher.CredentialStore{Root: root}).Token()
	if err != nil || token != "valid-token" {
		t.Fatalf("saved token = %q, err=%v", token, err)
	}
	if _, visible := button("Sign in"); visible {
		t.Fatal("Sign in still visible after authentication")
	}
	tapButton(t, w.Content(), "PTR")
	waitButton("Sign in")
	for _, label := range []string{"Update files", "Sign out…"} {
		if _, visible := button(label); visible {
			t.Fatalf("PTR inherited %q from Production", label)
		}
	}
	saved := filepath.Join(root, ".ebonhold-saved-login")
	info, err := os.Stat(saved)
	tokenPath := filepath.Join(root, ".updaterToken")
	if remember {
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("explicit consent did not save an owner-only password: %v", err)
		}
		if err := os.Remove(tokenPath); err != nil {
			t.Fatal(err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sign-in without consent left a saved password: %v", err)
	}
	tapButton(t, w.Content(), "Production")
	stored := tokenPath
	if remember {
		waitButton("Sign in")
		stored = saved
	} else {
		waitButton("Update files")
		if _, visible := button("Sign in"); visible {
			t.Fatal("switching to PTR forgot the Production session")
		}
	}
	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := store.Load()
	if err != nil || !filepath.IsAbs(prefs.PTRRoot) || prefs.PTRRoot == root {
		t.Fatalf("separate PTR folder was not saved: %v", err)
	}
	const ptrToken = "ptr-session"
	if err := os.WriteFile(filepath.Join(prefs.PTRRoot, ".updaterToken"), []byte(ptrToken), 0600); err != nil {
		t.Fatal(err)
	}
	signOut := waitButton("Sign out…")
	test.Tap(signOut)
	tapButton(t, w.Canvas().Overlays().Top(), "Cancel")
	if _, err := os.Stat(stored); err != nil {
		t.Fatalf("cancelling sign-out removed the saved login: %v", err)
	}
	test.Tap(signOut)
	tapButton(t, w.Canvas().Overlays().Top(), "Sign out")
	waitButton("Sign in")
	if _, visible := button("Sign out…"); visible {
		t.Fatal("Home still offers sign-out without a saved login")
	}
	if _, err := os.Stat(saved); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sign-out left the password in place: %v", err)
	}
	if token, err := (&launcher.CredentialStore{Root: root}).Token(); err != nil || token != "" {
		t.Fatalf("sign-out left a session token: %v", err)
	}
	if token, err := (&launcher.CredentialStore{Root: prefs.PTRRoot}).Token(); err != nil || token != ptrToken {
		t.Fatalf("signing out of Production changed the PTR session: %v", err)
	}
}

func TestSignInRememberPasswordEnablesBottlesAutoLogin(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	api := &signInTestAPI{windowTestAPI: &windowTestAPI{statusTestAPI: statusTestAPI{token: "valid-token"}}}
	production := t.TempDir()
	for _, path := range []string{filepath.Join(production, "Data"), filepath.Join(production, "Wow.exe")} {
		if strings.HasSuffix(path, "Data") {
			if err := os.MkdirAll(path, 0755); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(path, nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs := launcher.Preferences{
		GameSlug:         launcher.DefaultGameSlug,
		ProductionRoot:   production,
		ProductionLaunch: launcher.LaunchTarget{Manager: "bottles-native", ID: "Ebonhold"},
	}
	if err := store.Save(prefs); err != nil {
		t.Fatal(err)
	}
	base := test.NewTempApp(t)
	driver := &queuedDriver{Driver: base.Driver(), tasks: make(chan func(), 16)}
	fyne.SetCurrentApp(&queuedApp{App: base, driver: driver})
	w := &testWindowWithClipboard{Window: test.NewTempWindow(t, nil), clipboard: test.NewClipboard()}
	t.Cleanup(setupWindow(w, api, "launcher", store, prefs, nil, nil))
	w.Show()

	waitButton := func(text string) *widget.Button {
		var b *widget.Button
		driver.until(t, text, func() bool {
			var visible bool
			b, visible = findControl(w.Content(), func(btn *widget.Button) bool { return btn.Text == text })
			return visible && !b.Disabled()
		})
		return b
	}

	test.Tap(waitButton("Sign in"))
	var form *widget.Form
	driver.until(t, "sign-in form", func() bool {
		var visible bool
		form, visible = findControl(w.Canvas().Overlays().Top(), func(*widget.Form) bool { return true })
		return visible
	})
	var rememberCheck, autoLoginCheck *widget.Check
	for _, item := range form.Items {
		switch item.Text {
		case "Username":
			item.Widget.(*widget.Entry).SetText("test-user")
		case "Password":
			item.Widget.(*widget.Entry).SetText("test-password")
		}
		if check, ok := item.Widget.(*widget.Check); ok {
			switch check.Text {
			case "Remember launcher password":
				rememberCheck = check
			case "Auto-login to WoW":
				autoLoginCheck = check
			}
		}
	}
	if rememberCheck == nil || autoLoginCheck == nil {
		t.Fatalf("missing sign-in checkboxes: remember=%v autoLogin=%v", rememberCheck != nil, autoLoginCheck != nil)
	}
	if autoLoginCheck.Checked || !autoLoginCheck.Disabled() {
		t.Fatalf("Auto-login should start unchecked and disabled until Remember password is checked (checked=%v disabled=%v)", autoLoginCheck.Checked, autoLoginCheck.Disabled())
	}

	// Checking Remember unlocks Auto-login (still opt-in/unchecked).
	test.Tap(rememberCheck)
	if autoLoginCheck.Disabled() || autoLoginCheck.Checked {
		t.Fatalf("Auto-login should unlock unchecked when Remember is checked (checked=%v disabled=%v)", autoLoginCheck.Checked, autoLoginCheck.Disabled())
	}
	test.Tap(autoLoginCheck)
	if !autoLoginCheck.Checked {
		t.Fatal("Auto-login did not check after tapping")
	}

	// Unchecking Remember clears and disables Auto-login.
	test.Tap(rememberCheck)
	if autoLoginCheck.Checked || !autoLoginCheck.Disabled() {
		t.Fatalf("unchecking Remember did not reset Auto-login (checked=%v disabled=%v)", autoLoginCheck.Checked, autoLoginCheck.Disabled())
	}

	// Re-check both and sign in.
	test.Tap(rememberCheck)
	test.Tap(autoLoginCheck)
	tapButton(t, w.Canvas().Overlays().Top(), "Sign in")
	waitButton("Update files")

	savedPrefs, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !savedPrefs.ProductionSettings.AutoLogin {
		t.Fatal("signing in with Remember + Auto-login did not enable ProductionSettings.AutoLogin")
	}
	if !(&launcher.CredentialStore{Root: production}).HasSavedLogin() {
		t.Fatal("signing in with Remember + Auto-login did not save credentials")
	}

	// Signing out clears saved credentials and resets AutoLogin.
	test.Tap(waitButton("Sign out…"))
	tapButton(t, w.Canvas().Overlays().Top(), "Sign out")
	waitButton("Sign in")
	savedPrefs, err = store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if savedPrefs.ProductionSettings.AutoLogin {
		t.Fatal("signing out did not reset ProductionSettings.AutoLogin")
	}
}

type signInTestAPI struct {
	*windowTestAPI
}

func (a *signInTestAPI) Login(_ context.Context, user, password string) (string, error) {
	if user != "test-user" || password != "test-password" {
		return "", errors.New("unexpected test credentials")
	}
	return a.token, nil
}

func TestHeaderServerStatusRefreshesOnTick(t *testing.T) {
	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: "cached-session-token"}}
	api.online.Store(true)
	ticks := make(chan time.Time, 1)
	w, driver := openTestWindow(t, api, ticks)
	waitForStatus := func(text string) {
		driver.until(t, text, func() bool {
			_, ok := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == text })
			return ok
		})
	}
	waitForStatus("Shared server online · test")
	if _, ok := findControl(w.Content(), func(label *widget.Label) bool {
		return label.Text == "Linux · "+launcher.BuildVersion()
	}); !ok {
		t.Fatal("header does not display the launcher build version")
	}
	tab := func(text string) *widget.Button {
		t.Helper()
		button, ok := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == text })
		if !ok {
			t.Fatalf("%s tab is missing", text)
		}
		return button
	}
	home, news := tab("Home"), tab("News")
	checkNav := func() {
		t.Helper()
		left := driver.AbsolutePositionForObject(home).X
		right := driver.AbsolutePositionForObject(news).X + news.Size().Width
		_, area := w.Canvas().InteractiveArea()
		if offset := (left + right - area.Width) / 2; offset < -1 || offset > 1 {
			t.Fatalf("tab group is %v px off-center", offset)
		}
	}
	checkNav()
	w.Resize(fyne.NewSize(820, 480))
	checkNav()
	api.online.Store(false)
	ticks <- time.Now()
	waitForStatus("Shared server offline · test")
	checkNav()

	// Pause periodic status repaints while backgrounded, then catch up on foreground return.
	lifecycle, ok := fyne.CurrentApp().Lifecycle().(interface {
		OnEnteredForeground() func()
		OnExitedForeground() func()
	})
	if !ok {
		t.Fatal("test app lifecycle does not expose foreground callbacks")
	}
	if exit := lifecycle.OnExitedForeground(); exit != nil {
		exit()
	}
	api.online.Store(true)
	ticks <- time.Now()
	time.Sleep(40 * time.Millisecond)
	for draining := true; draining; {
		select {
		case fn := <-driver.tasks:
			fn()
		default:
			draining = false
		}
	}
	if _, stillOffline := findControl(w.Content(), func(label *widget.Label) bool {
		return label.Text == "Shared server offline · test"
	}); !stillOffline {
		t.Fatal("status refreshed while launcher was in the background")
	}
	if enter := lifecycle.OnEnteredForeground(); enter != nil {
		enter()
	}
	waitForStatus("Shared server online · test")
}

func TestVerifyFailureKeepsFileDetailsScrollable(t *testing.T) {
	hash := md5.Sum([]byte("fixture"))
	checksum := base64.StdEncoding.EncodeToString(hash[:])
	files := make([]launcher.ManifestFile, 32)
	for i := range files {
		files[i] = launcher.ManifestFile{
			ID:   fmt.Sprint(i + 1),
			Path: fmt.Sprintf("Data/%s/patch-%02d.MPQ", strings.Repeat("long-folder-", 16), i),
			Hash: checksum,
		}
	}
	api := &windowTestAPI{
		statusTestAPI: statusTestAPI{token: "cached-session-token"},
		manifest: launcher.Manifest{Success: true, Data: launcher.ManifestData{Games: []launcher.Game{
			{Slug: "roguelike-prod", Files: files},
		}}},
	}
	w, driver, root := openTestWindowWithToken(t, api, nil, api.token, nil)
	mismatched := filepath.Join(root, files[0].Path)
	if err := os.MkdirAll(filepath.Dir(mismatched), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mismatched, []byte("outdated"), 0600); err != nil {
		t.Fatal(err)
	}
	driver.until(t, "Verify files after status check", func() bool {
		verify, found := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Verify files" })
		return found && !verify.Disabled()
	})
	w.Resize(fyne.NewSize(820, 480))
	windowSize := w.Canvas().Size()
	verify, ok := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Verify files" })
	if !ok || verify.Disabled() {
		t.Fatal("Verify files is not available for the selected client")
	}
	test.Tap(verify)

	var technical *widget.Button
	driver.until(t, "verification results", func() bool {
		var found bool
		technical, found = findControl(w.Content(), func(button *widget.Button) bool { return button.Text == "Technical details" })
		return found
	})
	list, ok := findControl(w.Content(), func(list *widget.List) bool { return list.Length() == len(files) })
	if !ok {
		t.Fatal("failed files are missing from the Update view")
	}
	for id, hint := range []string{"Run an update to replace this file", "Run an update to download the missing file"} {
		list.Select(id)
		if _, found := findControl(w.Content(), func(label *widget.Label) bool {
			return strings.Contains(label.Text, hint) && strings.Contains(label.Text, files[id].Path)
		}); !found {
			t.Fatalf("file %d does not show its repair instructions inline", id)
		}
		if w.Canvas().Overlays().Top() != nil {
			t.Fatalf("selecting file %d opened a modal", id)
		}
	}
	if minimum := w.Content().MinSize(); minimum.Width > windowSize.Width || minimum.Height > windowSize.Height {
		t.Fatalf("inline file inspector does not fit %v: minimum %v", windowSize, minimum)
	}
	test.Tap(technical)

	var report *widget.Entry
	driver.until(t, "failure report with every file", func() bool {
		var found bool
		report, found = findControl(w.Canvas().Overlays().Top(), func(entry *widget.Entry) bool {
			return strings.Contains(entry.Text, files[len(files)-1].Path)
		})
		return found
	})
	if after, minimum := w.Canvas().Size(), w.Content().MinSize(); after != windowSize || minimum.Width > windowSize.Width || minimum.Height > windowSize.Height {
		t.Fatalf("failed verification requires a larger window: before %v, after %v, minimum %v", windowSize, after, minimum)
	}
	if size := report.Size(); size.Width >= windowSize.Width || size.Height >= windowSize.Height {
		t.Fatalf("failure report %v does not fit within window %v", size, windowSize)
	}
	for _, object := range test.WidgetRenderer(report).Objects() {
		if viewport, ok := object.(*container.Scroll); ok && viewport.Visible() {
			before := viewport.Offset.Y
			pos := driver.AbsolutePositionForObject(report).Add(fyne.NewPos(12, 12))
			test.Scroll(w.Canvas(), pos, 0, -250)
			if viewport.Offset.Y == before {
				t.Fatal("scrolling the visible failure report did not move the file log")
			}
			return
		}
	}
	t.Fatal("failure report has no scroll viewport")
}

func TestVerifyFailureWithoutResultsDoesNotSuggestRepair(t *testing.T) {
	api := &windowTestAPI{
		statusTestAPI: statusTestAPI{token: "fixture-session"},
		manifest: launcher.Manifest{Success: true, Data: launcher.ManifestData{Games: []launcher.Game{
			{Slug: "roguelike-prod"},
		}}},
	}
	w, driver, _ := openTestWindowWithToken(t, api, nil, api.token, nil)
	driver.until(t, "signed-in Verify action", func() bool {
		verify, ok := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Verify files" })
		return ok && !verify.Disabled()
	})
	tapButton(t, w.Content(), "Verify files")
	driver.until(t, "failed check with no verification results", func() bool {
		_, empty := findControl(w.Content(), func(l *widget.Label) bool { return l.Text == "No verification results." })
		_, failed := findControl(w.Content(), func(l *widget.Label) bool { return l.Text == "Verification failed" })
		return empty && failed
	})
	if _, ok := findControl(w.Canvas().Overlays().Top(), func(e *widget.Entry) bool {
		return strings.Contains(e.Text, "no files found in manifest for game")
	}); !ok {
		t.Fatal("the available error does not explain why verification could not start")
	}
}

func TestUpdateRejectsPendingCopyUnderWrongProfileBeforeSignIn(t *testing.T) {
	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: "valid-token"}}
	w, driver, root := openTestWindowWithToken(t, api, nil, "", nil)
	if err := os.WriteFile(filepath.Join(root, ".ebonhold-ptr-needs-update"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	tapButton(t, w.Content(), "Update")
	tapButton(t, w.Content(), "Update files")
	driver.until(t, "wrong profile recovery instructions instead of a sign-in prompt", func() bool {
		_, found := findControl(w.Canvas().Overlays().Top(), func(entry *widget.Entry) bool {
			return strings.Contains(entry.Text, "Switch to the PTR profile before updating.")
		})
		return found
	})
}

func TestHomeShowsOneUpToDateStatusAfterUpdate(t *testing.T) {
	hash := md5.Sum([]byte("fixture"))
	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: "test-session"}}
	api.manifest = launcher.Manifest{Success: true, Data: launcher.ManifestData{Games: []launcher.Game{{
		Slug: "roguelike-prod", Files: []launcher.ManifestFile{{ID: "1", Path: "Wow.exe", Hash: base64.StdEncoding.EncodeToString(hash[:])}},
	}}}}
	w, driver := openTestWindow(t, api, nil)
	labelVisible := func(text string) bool {
		_, found := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == text })
		return found
	}
	driver.until(t, "signed-in update action", func() bool {
		button, found := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Update files" })
		return found && !button.Disabled()
	})
	tapButton(t, w.Content(), "Update files")
	driver.until(t, "no-change update result", func() bool { return labelVisible("Game files up to date") })
	tapButton(t, w.Content(), "Home")
	if !labelVisible("Game files up to date") || !labelVisible("Files checked: 1") {
		t.Fatal("Home does not show the no-change result and checked count")
	}
	if _, visible := findControl(w.Content(), func(text *canvas.Text) bool { return text.Text == "CLIENT UP TO DATE" }); visible {
		t.Fatal("Home repeats the up-to-date result as a badge")
	}
	if labelVisible("No files needed updating.") || labelVisible("Update complete · downloaded 0 files") {
		t.Fatal("Home repeats the up-to-date result below the heading")
	}
}

type rateLimitedDownloadAPI struct{ windowTestAPI }

func (*rateLimitedDownloadAPI) DownloadURL(context.Context, string, string) (string, error) {
	return "", &launcher.HTTPError{StatusCode: 429}
}

func TestUpdateShowsWhyAFileFailed(t *testing.T) {
	hash := md5.Sum([]byte("fixture"))
	const path = "Data/patch-5.MPQ"
	api := &rateLimitedDownloadAPI{}
	api.token = "test-session"
	api.manifest = launcher.Manifest{Success: true, Data: launcher.ManifestData{Games: []launcher.Game{{
		Slug: "roguelike-prod", Files: []launcher.ManifestFile{{ID: "1", Path: path, Hash: base64.StdEncoding.EncodeToString(hash[:])}},
	}}}}
	w, driver, _ := openTestWindowWithToken(t, api, nil, api.token, nil)
	driver.until(t, "signed-in update action", func() bool {
		button, found := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Update files" })
		return found && !button.Disabled()
	})
	tapButton(t, w.Content(), "Update files")
	driver.until(t, "download failure", func() bool {
		_, found := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Technical details" })
		return found
	})
	files, found := findControl(w.Content(), func(list *widget.List) bool { return list.Length() == 1 })
	if !found {
		t.Fatal("failed download is missing from the file pane")
	}
	files.Select(0)
	if _, found := findControl(w.Content(), func(label *widget.Label) bool {
		return strings.Contains(label.Text, path) && strings.Contains(label.Text, "HTTP 429")
	}); !found {
		t.Error("the file inspector does not explain the HTTP 429")
	}
	tapButton(t, w.Content(), "Technical details")
	if _, found := findControl(w.Canvas().Overlays().Top(), func(entry *widget.Entry) bool {
		return strings.HasPrefix(entry.Text, "Launcher version: "+launcher.BuildVersion()+"\n\n") &&
			strings.Contains(entry.Text, path+": request download link: HTTP 429")
	}); !found {
		t.Error("the copyable report must identify the build and tie the HTTP 429 to its path")
	}
	tapButton(t, w.Canvas().Overlays().Top(), "Copy details")
	copied := w.Clipboard().Content()
	if !strings.HasPrefix(copied, "Launcher version: "+launcher.BuildVersion()+"\n\n") || !strings.Contains(copied, path+": request download link: HTTP 429") {
		t.Fatalf("copied details missing build version or failure: %q", copied)
	}
}

type realmStatusTestAPI struct {
	windowTestAPI
	mu          sync.Mutex
	realmStatus launcher.RealmStatus
}

func (a *realmStatusTestAPI) RealmStatus(_ context.Context, token string) (launcher.RealmStatus, error) {
	if token != a.token {
		return launcher.RealmStatus{}, &launcher.HTTPError{StatusCode: 401}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.realmStatus, nil
}

func TestPerRealmHeaderStatusProfileSwitchAndDialog(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const token = "realm-status-token"
	api := &realmStatusTestAPI{
		windowTestAPI: windowTestAPI{statusTestAPI: statusTestAPI{token: token}},
		realmStatus: launcher.RealmStatus{
			CheckedAt: "2026-12-09T13:39:35.013Z",
			Auth:      launcher.RealmEndpointState{State: "online"},
			Realms: []launcher.RealmEntry{
				{Name: "Rogue-Lite (PTR)", State: "staff"},
				{Name: "Rogue-Lite (Live)", State: "open"},
				{Name: "Roguelite - Fresh I", State: "offline"},
			},
		},
	}

	prod, ptr := t.TempDir(), t.TempDir()
	for _, dir := range []string{prod, ptr} {
		if err := os.MkdirAll(filepath.Join(dir, "Data"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "Wow.exe"), []byte("exe"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".updaterToken"), []byte(token), 0600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs := launcher.Preferences{
		GameSlug:       launcher.DefaultGameSlug,
		ProductionRoot: prod,
		PTRRoot:        ptr,
	}
	prefs.SetDiscoveredGames([]launcher.Game{
		{Slug: launcher.DefaultGameSlug, NameSideBar: "Legacy", RealmName: "Rogue-Lite (Live)"},
		{Slug: "roguelike-fresh-1", NameSideBar: "Fresh I", RealmName: "Roguelite - Fresh I", FileSourceSlug: launcher.DefaultGameSlug},
		{Slug: launcher.PTRGameSlug, NameSideBar: "PTR", RealmName: "Rogue-Lite (PTR)"},
	})
	if err := store.Save(prefs); err != nil {
		t.Fatal(err)
	}

	base := test.NewTempApp(t)
	driver := &queuedDriver{Driver: base.Driver(), tasks: make(chan func(), 16)}
	fyne.SetCurrentApp(&queuedApp{App: base, driver: driver})
	w := &testWindowWithClipboard{Window: test.NewTempWindow(t, nil), clipboard: test.NewClipboard()}
	t.Cleanup(setupWindow(w, api, "launcher", store, prefs, nil, nil))
	w.Show()

	waitForHeader := func(want string) {
		t.Helper()
		driver.until(t, "header status "+want, func() bool {
			_, found := findControl(w.Content(), func(l *widget.Label) bool { return l.Text == want })
			return found
		})
	}
	// Production aggregates both live realms (Live open + Fresh offline -> 1/2 online).
	waitForHeader("1/2 online · Production")

	// Switching to PTR shows PTR's exact realm state.
	tapButton(t, w.Content(), "PTR")
	waitForHeader("Staff only · PTR")

	tapButton(t, w.Content(), "Production")
	waitForHeader("1/2 online · Production")

	// Clicking the header status opens the Server status breakdown dialog.
	tapTarget, ok := findControl(w.Content(), func(*statusTapTarget) bool { return true })
	if !ok {
		t.Fatal("clickable header status target not found")
	}
	test.Tap(tapTarget)
	overlay := w.Canvas().Overlays().Top()
	for _, wantRow := range []string{"Login server", "Rogue-Lite (Live)", "Roguelite - Fresh I", "Rogue-Lite (PTR)"} {
		if _, found := findControl(overlay, func(l *widget.Label) bool { return l.Text == wantRow }); !found {
			t.Fatalf("Server status dialog missing row %q", wantRow)
		}
	}

	// When both live realms are open, Production shows Online.
	api.mu.Lock()
	api.realmStatus.Realms[2].State = "open"
	api.mu.Unlock()
	tapButton(t, overlay, "Refresh")
	waitForHeader("Online · Production")

	// Refreshing when auth goes offline updates both the header and open dialog.
	api.mu.Lock()
	api.realmStatus.Auth.State = "offline"
	api.mu.Unlock()
	tapButton(t, overlay, "Refresh")
	waitForHeader("Login server offline")
	tapButton(t, overlay, "Close")
}

type staticPrompt struct {
	creds launcher.LoginCredentials
}

func (p staticPrompt) PromptLogin(context.Context, bool) (launcher.LoginCredentials, error) {
	return p.creds, nil
}

func TestSharedAutoLoginAcrossClientsUsesSavedCredentials(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const token = "shared-autologin-token"
	dir := t.TempDir()
	marker := filepath.Join(dir, "launched")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LAUNCH_TEST_MARKER", marker)
	if err := os.WriteFile(filepath.Join(dir, "bottles-cli"), []byte(`#!/bin/sh
set -eu
case "$1" in
--json) printf '%s\n' '{"Test bottle":{}}' ;;
run) printf '%s\n' "$@" > "$LAUNCH_TEST_MARKER" ;;
*) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}

	api := &signInTestAPI{windowTestAPI: &windowTestAPI{statusTestAPI: statusTestAPI{token: token}}}
	prod, ptr := t.TempDir(), t.TempDir()
	for _, folder := range []string{prod, ptr} {
		if err := os.MkdirAll(filepath.Join(folder, "Data"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "Wow.exe"), []byte("exe"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ptr, ".updaterToken"), []byte(token), 0600); err != nil {
		t.Fatal(err)
	}

	// Save encrypted login ONLY in the Production folder (not PTR).
	auth := &launcher.Authenticator{
		API:   api,
		Store: &launcher.CredentialStore{Root: prod},
		Prompt: staticPrompt{creds: launcher.LoginCredentials{
			Username:  "test-user",
			Password:  "test-password",
			Remember:  true,
			AutoLogin: true,
		}},
	}
	if _, _, err := auth.Authenticate(context.Background(), true); err != nil {
		t.Fatalf("seed remembered login in Production: %v", err)
	}

	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs := launcher.Preferences{
		ProductionRoot:   prod,
		PTRRoot:          ptr,
		ProductionLaunch: launcher.LaunchTarget{Manager: "bottles-native", ID: "Test bottle"},
		PTRLaunch:        launcher.LaunchTarget{Manager: "bottles-native", ID: "Test bottle"},
		PTRSettings:      launcher.GameSettings{SkipUpdateBeforePlay: true},
		GameSlug:         launcher.PTRGameSlug,
	}
	prefs.SetAutoLogin(true)
	prefs.SetDiscoveredGames([]launcher.Game{
		{Slug: launcher.DefaultGameSlug, NameSideBar: "Production", Realmlist: "198.51.100.10", RealmName: "Rogue-Lite (Live)"},
		{Slug: launcher.PTRGameSlug, NameSideBar: "PTR", Realmlist: "198.51.100.10", RealmName: "Rogue-Lite (PTR)"},
	})
	if err := store.Save(prefs); err != nil {
		t.Fatal(err)
	}

	base := test.NewTempApp(t)
	driver := &queuedDriver{Driver: base.Driver(), tasks: make(chan func(), 16)}
	fyne.SetCurrentApp(&queuedApp{App: base, driver: driver})
	w := &testWindowWithClipboard{Window: test.NewTempWindow(t, nil), clipboard: test.NewClipboard()}
	t.Cleanup(setupWindow(w, api, "launcher", store, prefs, nil, nil))
	w.Show()

	driver.until(t, "Play available on PTR", func() bool {
		b, found := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Play" })
		return found && !b.Disabled()
	})

	// Settings on PTR should show Auto-login checked and NOT warn about a missing saved password.
	tapButton(t, w.Content(), "Settings")
	settingsOverlay := w.Canvas().Overlays().Top()
	autoCheck, ok := findControl(settingsOverlay, func(c *widget.Check) bool { return c.Text == "Auto-login to WoW" })
	if !ok || !autoCheck.Checked {
		t.Fatalf("Auto-login checkbox not checked on PTR: ok=%v checked=%v", ok, ok && autoCheck.Checked)
	}
	if _, warned := findControl(settingsOverlay, func(l *widget.Label) bool {
		return strings.Contains(l.Text, "No saved launcher password")
	}); warned {
		t.Fatal("Settings warned about missing password even though Production has a saved login")
	}
	tapButton(t, settingsOverlay, "Cancel")

	// Launching PTR should reuse Production's saved login for -login / -password.
	tapButton(t, w.Content(), "Play")
	driver.until(t, "Bottles launch requested", func() bool {
		_, found := findControl(w.Content(), func(l *widget.Label) bool {
			return strings.HasPrefix(l.Text, "Launch requested from Bottles (native).")
		})
		return found
	})
	var gotArgs string
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if data, err := os.ReadFile(marker); err == nil {
			gotArgs = string(data)
			break
		}
	}
	if !strings.Contains(gotArgs, "-login\ntest-user\n-password\ntest-password") {
		t.Fatalf("PTR Bottles launch missing shared auto-login credentials: %q", gotArgs)
	}
}

func TestSettingsCopyAddonsAndCharacterToNewName(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const token = "copy-dialog-token"

	prod, ptr := t.TempDir(), t.TempDir()
	for _, folder := range []string{prod, ptr} {
		if err := os.MkdirAll(filepath.Join(folder, "Data"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "Wow.exe"), []byte("exe"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, ".updaterToken"), []byte(token), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for rel, content := range map[string]string{
		"Interface/AddOns/WeakAuras/init.lua":                            "wa",
		"WTF/Config.wtf":                                                 "SET gxWindow \"1\"\nSET realmName \"Rogue-Lite (Live)\"\n",
		"WTF/Account/TRASHY/SavedVariables/WeakAuras.lua":                "wa-sv",
		"WTF/Account/TRASHY/Rogue-Lite (Live)/MainChar/layout-local.txt": "layout-data",
	} {
		full := filepath.Join(prod, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs := launcher.Preferences{
		ProductionRoot: prod,
		PTRRoot:        ptr,
		GameSlug:       launcher.PTRGameSlug,
	}
	prefs.SetDiscoveredGames([]launcher.Game{
		{Slug: launcher.DefaultGameSlug, NameSideBar: "Production", RealmName: "Rogue-Lite (Live)"},
		{Slug: launcher.PTRGameSlug, NameSideBar: "PTR", RealmName: "Rogue-Lite (PTR)"},
	})
	if err := store.Save(prefs); err != nil {
		t.Fatal(err)
	}

	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: token}}
	base := test.NewTempApp(t)
	driver := &queuedDriver{Driver: base.Driver(), tasks: make(chan func(), 16)}
	fyne.SetCurrentApp(&queuedApp{App: base, driver: driver})
	w := &testWindowWithClipboard{Window: test.NewTempWindow(t, nil), clipboard: test.NewClipboard()}
	t.Cleanup(setupWindow(w, api, "launcher", store, prefs, nil, nil))
	w.Show()

	tapButton(t, w.Content(), "Settings")
	settingsOverlay := w.Canvas().Overlays().Top()
	tapButton(t, settingsOverlay, "Game")
	tapButton(t, settingsOverlay, "Copy add-ons & settings…")

	copyOverlay := w.Canvas().Overlays().Top()
	charSelect, ok := findControl(copyOverlay, func(s *widget.Select) bool {
		return len(s.Options) == 2 && s.Options[0] == "All characters (keep names)"
	})
	if !ok {
		t.Fatal("source character selector not found in Copy dialog")
	}
	charSelect.SetSelected(charSelect.Options[1])

	newNameEntry, ok := findControl(copyOverlay, func(e *widget.Entry) bool {
		return e.PlaceHolder == "Leave blank to keep the same name"
	})
	if !ok {
		t.Fatal("new character name entry not found")
	}
	newNameEntry.SetText("PTRMain")

	tapButton(t, copyOverlay, "Copy")
	driver.until(t, "copy completed summary", func() bool {
		_, found := findControl(copyOverlay, func(l *widget.Label) bool {
			return strings.HasPrefix(l.Text, "Copied ")
		})
		return found
	})

	if got, err := os.ReadFile(filepath.Join(ptr, "WTF", "Account", "TRASHY", "Rogue-Lite (PTR)", "PTRMain", "layout-local.txt")); err != nil || string(got) != "layout-data" {
		t.Fatalf("copied character layout = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(ptr, "WTF", "Config.wtf")); err != nil || !strings.Contains(string(got), `SET realmName "Rogue-Lite (PTR)"`) {
		t.Fatalf("copied Config.wtf = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(ptr, "Interface", "AddOns", "WeakAuras", "init.lua")); err != nil || string(got) != "wa" {
		t.Fatalf("copied addon = %q, %v", got, err)
	}
}

func TestSettingsDeletePTRClientFolderFreesSpaceAndPreservesProduction(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const token = "delete-ptr-token"

	prod, ptr := t.TempDir(), t.TempDir()
	for _, folder := range []string{prod, ptr} {
		if err := os.MkdirAll(filepath.Join(folder, "Data"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "Wow.exe"), []byte("exe"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, ".updaterToken"), []byte(token), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ptr, "Data", "patch.MPQ"), make([]byte, 4096), 0600); err != nil {
		t.Fatal(err)
	}

	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs := launcher.Preferences{
		ProductionRoot: prod,
		PTRRoot:        ptr,
		GameSlug:       launcher.PTRGameSlug,
	}
	if err := store.Save(prefs); err != nil {
		t.Fatal(err)
	}

	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: token}}
	base := test.NewTempApp(t)
	driver := &queuedDriver{Driver: base.Driver(), tasks: make(chan func(), 16)}
	fyne.SetCurrentApp(&queuedApp{App: base, driver: driver})
	w := &testWindowWithClipboard{Window: test.NewTempWindow(t, nil), clipboard: test.NewClipboard()}
	t.Cleanup(setupWindow(w, api, "launcher", store, prefs, nil, nil))
	w.Show()

	tapButton(t, w.Content(), "Settings")
	settingsOverlay := w.Canvas().Overlays().Top()
	tapButton(t, settingsOverlay, "Game")
	tapButton(t, settingsOverlay, "Delete PTR folder…")

	delOverlay := w.Canvas().Overlays().Top()
	driver.until(t, "folder size calculated", func() bool {
		_, found := findControl(delOverlay, func(l *widget.Label) bool {
			return strings.HasPrefix(l.Text, "Disk space to free:")
		})
		return found
	})

	delBtn, ok := findControl(delOverlay, func(b *widget.Button) bool { return b.Text == "Delete folder" })
	if !ok || !delBtn.Disabled() {
		t.Fatalf("Delete folder button should be disabled before confirmation: ok=%v", ok)
	}
	confirm, ok := findControl(delOverlay, func(c *widget.Check) bool {
		return c.Text == "I understand this permanently deletes the folder above"
	})
	if !ok {
		t.Fatal("delete confirmation checkbox not found")
	}
	test.Tap(confirm)
	if delBtn.Disabled() {
		t.Fatal("Delete folder button remained disabled after checking confirmation")
	}

	test.Tap(delBtn)
	driver.until(t, "PTR folder deleted", func() bool {
		_, err := os.Lstat(ptr)
		return os.IsNotExist(err)
	})

	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.PTRRoot != "" || loaded.ProductionRoot != prod {
		t.Fatalf("preferences after PTR delete = %+v", loaded)
	}
	if _, err := os.Stat(filepath.Join(prod, "Wow.exe")); err != nil {
		t.Fatalf("Production folder was affected: %v", err)
	}
}

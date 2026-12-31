package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func seedUIClient(t *testing.T, root, token string, extraFiles map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "Data"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Wow.exe"), []byte("exe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Data", "patch.MPQ"), make([]byte, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	if token != "" {
		if err := os.WriteFile(filepath.Join(root, ".updaterToken"), []byte(token), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for rel, content := range extraFiles {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConsolidatePromptKeepFreshCopiesLegacyCharacterAndDeletesLegacy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const token = "consolidate-token"

	legacy, fresh, ptr := t.TempDir(), t.TempDir(), t.TempDir()
	seedUIClient(t, legacy, token, map[string]string{
		"WTF/Account/ACC1/Rogue-Lite (Live)/LegacyHero/layout.txt": "legacy-ui",
	})
	seedUIClient(t, fresh, token, map[string]string{
		"WTF/Account/ACC1/Roguelite - Fresh I/FreshHero/layout.txt": "fresh-ui",
		".ebonhold-ptr-needs-update":                                "roguelike-fresh-1\n",
	})
	seedUIClient(t, ptr, token, nil)

	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs := launcher.Preferences{
		ProductionRoot:   legacy,
		PTRRoot:          ptr,
		GameSlug:         "roguelike-fresh-1",
		ProductionLaunch: launcher.LaunchTarget{Manager: "bottles-native", ID: "LegacyBottle"},
	}
	prefs.SetRootForProfile("roguelike-fresh-1", fresh)
	prefs.SetLaunchTargetForProfile("roguelike-fresh-1", launcher.LaunchTarget{Manager: "bottles-native", ID: "FreshBottle"})
	prefs.SetDiscoveredGames([]launcher.Game{
		{Slug: launcher.DefaultGameSlug, NameSideBar: "Legacy", RealmName: "Rogue-Lite (Live)"},
		{Slug: "roguelike-fresh-1", NameSideBar: "Fresh I", RealmName: "Roguelite - Fresh I", FileSourceSlug: launcher.DefaultGameSlug},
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

	overlay := w.Canvas().Overlays().Top()
	if overlay == nil {
		t.Fatal("consolidation dialog did not open on startup with 2 live copies")
	}

	// Radio pre-selects Fresh Realm because it was the last active profile.
	radio, ok := findControl(overlay, func(r *widget.RadioGroup) bool { return len(r.Options) == 2 })
	if !ok || radio.Selected != "Keep Fresh Realm" {
		t.Fatalf("radio selection = %q (ok=%v), want Keep Fresh Realm", radio.Selected, ok)
	}

	driver.until(t, "folder sizes calculated in consolidation dialog", func() bool {
		_, found := findControl(overlay, func(l *widget.Label) bool {
			return strings.Contains(l.Text, "Will delete:") && strings.Contains(l.Text, "frees ")
		})
		return found
	})

	applyBtn, ok := findControl(overlay, func(b *widget.Button) bool { return b.Text == "Keep selected & delete other" })
	if !ok || !applyBtn.Disabled() {
		t.Fatalf("apply button should stay disabled until confirmed (ok=%v)", ok)
	}
	confirm, ok := findControl(overlay, func(c *widget.Check) bool {
		return c.Text == "I understand the unchosen folder above will be permanently deleted"
	})
	if !ok {
		t.Fatal("confirmation checkbox not found")
	}
	test.Tap(confirm)
	if applyBtn.Disabled() {
		t.Fatal("apply button remained disabled after checking confirmation")
	}

	test.Tap(applyBtn)
	driver.until(t, "Legacy folder removed and dialog closed", func() bool {
		_, err := os.Lstat(legacy)
		return os.IsNotExist(err) && w.Canvas().Overlays().Top() == nil
	})

	if _, err := os.Stat(filepath.Join(fresh, "Wow.exe")); err != nil {
		t.Fatalf("kept Fresh folder was damaged: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ptr, "Wow.exe")); err != nil {
		t.Fatalf("PTR folder was damaged: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(fresh, "WTF", "Account", "ACC1", "Rogue-Lite (Live)", "LegacyHero", "layout.txt")); err != nil || string(got) != "legacy-ui" {
		t.Fatalf("Legacy character was not copied into kept Fresh folder: %q, %v", got, err)
	}
	if pending := launcher.PendingInstallSlug(fresh); pending != "" {
		t.Fatalf("stale Fresh pending marker remained: %q", pending)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ProductionRoot != fresh || loaded.PTRRoot != ptr || loaded.GameSlug != launcher.DefaultGameSlug ||
		loaded.ProductionLaunch != (launcher.LaunchTarget{Manager: "bottles-native", ID: "FreshBottle"}) ||
		len(loaded.ExtraProfiles) != 0 {
		t.Fatalf("preferences after consolidation = %+v", loaded)
	}
	if _, bannerVisible := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Choose copy…" }); bannerVisible {
		t.Fatal("consolidation banner stayed visible after cleanup")
	}
}

func TestConsolidatePromptDecideLaterShowsBannerAndAllowsKeepingLegacy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const token = "later-token"

	legacy, fresh := t.TempDir(), t.TempDir()
	seedUIClient(t, legacy, token, nil)
	seedUIClient(t, fresh, token, nil)

	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs := launcher.Preferences{
		ProductionRoot: legacy,
		GameSlug:       launcher.DefaultGameSlug,
	}
	prefs.SetRootForProfile("roguelike-fresh-1", fresh)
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

	tapButton(t, w.Canvas().Overlays().Top(), "Decide later")
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("Decide later removed legacy: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("Decide later removed fresh: %v", err)
	}

	// Banner stays visible so the user can reopen and clean up anytime.
	tapButton(t, w.Content(), "Choose copy…")
	overlay := w.Canvas().Overlays().Top()
	if overlay == nil {
		t.Fatal("clicking Choose copy… did not reopen consolidation dialog")
	}
	driver.until(t, "folder sizes calculated on reopen", func() bool {
		_, found := findControl(overlay, func(l *widget.Label) bool {
			return strings.Contains(l.Text, "Will delete:") && strings.Contains(l.Text, "frees ")
		})
		return found
	})
	confirm, ok := findControl(overlay, func(c *widget.Check) bool {
		return c.Text == "I understand the unchosen folder above will be permanently deleted"
	})
	if !ok {
		t.Fatal("confirmation checkbox not found")
	}
	test.Tap(confirm)
	tapButton(t, overlay, "Keep selected & delete other")

	driver.until(t, "Fresh folder deleted after keeping Legacy", func() bool {
		_, err := os.Lstat(fresh)
		return os.IsNotExist(err) && w.Canvas().Overlays().Top() == nil
	})
	if _, err := os.Stat(filepath.Join(legacy, "Wow.exe")); err != nil {
		t.Fatalf("kept Legacy folder was damaged: %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ProductionRoot != legacy || len(loaded.ExtraProfiles) != 0 {
		t.Fatalf("preferences after keeping Legacy = %+v", loaded)
	}
}

func TestAutoConsolidationMigratesSoleFreshCopyWithoutPrompt(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const token = "sole-fresh-token"

	fresh := t.TempDir()
	seedUIClient(t, fresh, token, nil)

	store, err := launcher.NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	prefs := launcher.Preferences{
		GameSlug: "roguelike-fresh-1",
	}
	prefs.SetRootForProfile("roguelike-fresh-1", fresh)
	prefs.SetLaunchTargetForProfile("roguelike-fresh-1", launcher.LaunchTarget{Manager: "bottles-native", ID: "OnlyBottle"})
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

	if w.Canvas().Overlays().Top() != nil {
		t.Fatal("auto-migration unexpectedly opened a modal dialog for a single live copy")
	}
	driver.until(t, "Play and startup add-on check complete after silent auto-migration", func() bool {
		b, found := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Play" })
		_, addonDone := findControl(w.Content(), func(l *widget.Label) bool {
			return strings.HasPrefix(l.Text, "Live · No add-ons installed")
		})
		return found && !b.Disabled() && addonDone
	})
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ProductionRoot != fresh || loaded.GameSlug != launcher.DefaultGameSlug ||
		loaded.ProductionLaunch != (launcher.LaunchTarget{Manager: "bottles-native", ID: "OnlyBottle"}) ||
		len(loaded.ExtraProfiles) != 0 {
		t.Fatalf("auto-migrated preferences = %+v", loaded)
	}
}

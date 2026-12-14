package launcher

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPreferencesSaveAndLoadPrivateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ebonhold-launcher", "config.json")
	store := &PreferencesStore{path: path}
	want := Preferences{
		ProductionRoot:     "/home/player/Games/Ebonhold",
		PTRRoot:            "/home/player/Games/Ebonhold-PTR",
		GameSlug:           "roguelike-prod",
		ProductionLaunch:   LaunchTarget{Manager: "steam", ID: "314159"},
		PTRLaunch:          LaunchTarget{Manager: "bottles-native", ID: "Ebonhold PTR"},
		ProductionSettings: GameSettings{Language: "frFR", HDCharacters: true},
		PTRSettings:        GameSettings{Language: "enUS", HDCreatures: true},
		LauncherLanguage:   "en",
	}
	if err := store.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() = %+v, %v; want %+v", got, err, want)
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil || dir.Mode().Perm() != 0700 {
		t.Fatalf("preferences directory mode = %v, %v", dir, err)
	}
	file, err := os.Stat(path)
	if err != nil || file.Mode().Perm() != 0600 {
		t.Fatalf("preferences file mode = %v, %v", file, err)
	}
}

func TestLegacyClientRootMigratesToProduction(t *testing.T) {
	for _, profile := range []string{"roguelike-prod", "roguelike"} {
		t.Run(profile, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			root := filepath.Join(t.TempDir(), "client")
			legacy, err := json.Marshal(map[string]string{
				"client_root": root,
				"game_slug":   profile,
				"manager":     "steam",
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, legacy, 0600); err != nil {
				t.Fatal(err)
			}
			store := &PreferencesStore{path: path}
			got, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			if got.ProductionRoot != root {
				t.Fatalf("migrated Production root = %q, want %q", got.ProductionRoot, root)
			}
			if got.PTRRoot != "" {
				t.Fatalf("legacy root was also assigned to PTR: %+v", got)
			}
			if got.ProductionLaunch.Manager != "steam" || got.PTRLaunch != (LaunchTarget{}) {
				t.Fatalf("legacy manager migrated to wrong profile: %+v", got)
			}
			if err := store.Save(got); err != nil {
				t.Fatal(err)
			}
			saved, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(saved, &fields); err != nil {
				t.Fatal(err)
			}
			if _, ok := fields["client_root"]; ok {
				t.Fatal("save retained the legacy shared-root field")
			}
		})
	}
}

func TestProfileRootsStayIsolatedWhenSwitching(t *testing.T) {
	production := t.TempDir()
	ptr := t.TempDir()
	prefs := Preferences{ProductionRoot: production, GameSlug: "roguelike-prod"}
	if got := prefs.RootForProfile(prefs.GameSlug); got != production {
		t.Fatalf("Production root = %q, want %q", got, production)
	}
	prefs.GameSlug = "roguelike"
	if got := prefs.RootForProfile(prefs.GameSlug); got != "" {
		t.Fatalf("PTR fell back to Production root %q", got)
	}
	prefs.SetRootForProfile(prefs.GameSlug, ptr)
	if err := prefs.ValidateRoots(); err != nil {
		t.Fatal(err)
	}
	prefs.GameSlug = "roguelike-prod"
	if got := prefs.RootForProfile(prefs.GameSlug); got != production {
		t.Fatalf("switching back changed Production root to %q", got)
	}
	prefs.GameSlug = "roguelike"
	if got := prefs.RootForProfile(prefs.GameSlug); got != ptr {
		t.Fatalf("switching back changed PTR root to %q", got)
	}
}

func TestPreferencesRejectSharedProfileFolders(t *testing.T) {
	production := t.TempDir()
	ptrParent := t.TempDir()
	ptr := filepath.Join(ptrParent, "ptr")
	if err := os.Symlink(production, ptr); err != nil {
		t.Fatal(err)
	}
	prefs := Preferences{ProductionRoot: production, PTRRoot: ptr}
	if err := prefs.ValidateRoots(); err == nil {
		t.Fatal("ValidateRoots accepted two paths resolving to the same folder")
	}
	if err := (&PreferencesStore{path: filepath.Join(t.TempDir(), "config.json")}).Save(prefs); err == nil {
		t.Fatal("Save accepted shared Production/PTR folder")
	}
}

func TestProfileFolderChangeInvalidatesOnlyItsLaunchTarget(t *testing.T) {
	prefs := Preferences{
		ProductionRoot: "/games/live", PTRRoot: "/games/ptr",
		ProductionLaunch: LaunchTarget{Manager: "steam", ID: "42"},
		PTRLaunch:        LaunchTarget{Manager: "bottles-native", ID: "Test Bottle"},
	}
	prefs.SetRootForProfile("roguelike", "/games/live/nested-ptr")
	if err := prefs.ValidateRoots(); err == nil {
		t.Fatal("nested client folders share writable data")
	}
	if prefs.PTRLaunch.ID != "" || prefs.PTRLaunch.Manager != "bottles-native" || prefs.ProductionLaunch.ID != "42" {
		t.Fatalf("changed folder retained or reset the wrong target: %+v", prefs)
	}
}

func TestPreferencesSaveRefusesSymlinkTarget(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "config.json")
	victim := filepath.Join(root, "victim.json")
	if err := os.WriteFile(victim, []byte(`{"client_root":"untouched"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, path); err != nil {
		t.Fatal(err)
	}
	if err := (&PreferencesStore{path: path}).Save(Preferences{ProductionRoot: "/games"}); err == nil {
		t.Fatal("Save accepted a symlink target")
	}
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != `{"client_root":"untouched"}` {
		t.Fatalf("symlink target changed: %q, %v", data, err)
	}
}

func TestManagerPresetsIncludeClientDirectoryAndQuotePaths(t *testing.T) {
	launcherPath := "/home/player/Studio's launcher/ebonhold"
	clientRoot := "/home/player/Games/Ebonhold Client"
	steam := (LaunchTarget{Manager: "steam"}).Preset(launcherPath, clientRoot, "roguelike")
	if !strings.Contains(steam, shellQuote(launcherPath)+" --client-dir="+shellQuote(clientRoot)+" --game='roguelike'") || !strings.HasSuffix(steam, "-- %command%") {
		t.Fatalf("Steam preset does not safely target the client folder: %q", steam)
	}
	bottle := "Trash's Test Bottle"
	bottles := (LaunchTarget{Manager: "bottles-flatpak", ID: bottle}).Preset(launcherPath, clientRoot, "roguelike")
	if !strings.Contains(bottles, "--client-dir="+shellQuote(clientRoot)) || !strings.Contains(bottles, "--game='roguelike'") || !strings.Contains(bottles, "--bottle="+shellQuote(bottle)) || !strings.Contains(bottles, "-e "+shellQuote(filepath.Join(clientRoot, "Wow.exe"))) {
		t.Fatalf("Bottles preset is incomplete: %q", bottles)
	}
	nativeBottles := (LaunchTarget{Manager: "bottles-native", ID: bottle}).Preset(launcherPath, clientRoot, "roguelike")
	if !strings.Contains(nativeBottles, "-e "+shellQuote(filepath.Join(clientRoot, "Wow.exe"))) {
		t.Fatalf("native Bottles preset does not use the selected game's executable: %q", nativeBottles)
	}
}

func TestExtraProfileStorageIsolationAndCopyOnWrite(t *testing.T) {
	prod := t.TempDir()
	ptr := t.TempDir()
	fresh := t.TempDir()
	path := filepath.Join(t.TempDir(), "ebonhold-launcher", "config.json")
	store := &PreferencesStore{path: path}

	prefs := Preferences{
		ProductionRoot:   prod,
		PTRRoot:          ptr,
		GameSlug:         DefaultGameSlug,
		ProductionLaunch: LaunchTarget{Manager: "steam", ID: "100"},
		PTRLaunch:        LaunchTarget{Manager: "steam", ID: "200"},
	}
	if !prefs.SetDiscoveredGames([]Game{
		{Slug: DefaultGameSlug, Realmlist: "prod.example"},
		{Slug: PTRGameSlug, Realmlist: "ptr.example"},
		{Slug: "roguelike-fresh-1", Name: "Fresh I", Realmlist: "prod.example", FileSourceSlug: DefaultGameSlug},
		{Slug: "roguelike-seasonal", Name: "Seasonal", Realmlist: "seasonal.example"},
		{Slug: "roguelike-seasonal", Name: "Duplicate"},
		{Slug: "../bad", Name: "Invalid"},
	}) {
		t.Fatal("SetDiscoveredGames returned false for initial games")
	}
	if prefs.SetDiscoveredGames([]Game{
		{Slug: DefaultGameSlug, Realmlist: "prod.example"},
		{Slug: PTRGameSlug, Realmlist: "ptr.example"},
		{Slug: "roguelike-fresh-1", Name: "Fresh I", Realmlist: "prod.example", FileSourceSlug: DefaultGameSlug},
		{Slug: "roguelike-seasonal", Name: "Seasonal", Realmlist: "seasonal.example"},
	}) {
		t.Fatal("SetDiscoveredGames reported change for identical games")
	}
	// Unified live realms sharing Production's files must not appear as separate client profiles.
	if got := strings.Join(prefs.ProfileSlugs(), ","); got != "roguelike-prod,roguelike-seasonal,roguelike" {
		t.Fatalf("ProfileSlugs() = %q", got)
	}

	// Copy-on-write check: validating a conflicting folder must not mutate prefs.
	if err := prefs.ValidateRootForProfile("roguelike-seasonal", prod); err == nil {
		t.Fatal("extra profile accepted Production folder")
	}
	if got := prefs.RootForProfile("roguelike-seasonal"); got != "" {
		t.Fatalf("ValidateRootForProfile mutated extra profile root to %q", got)
	}

	prefs.SetRootForProfile("roguelike-seasonal", fresh)
	if err := prefs.ValidateLaunchTargetForProfile("roguelike-seasonal", LaunchTarget{Manager: "steam", ID: "100"}); err == nil {
		t.Fatal("extra profile accepted Production Steam shortcut")
	}
	prefs.SetLaunchTargetForProfile("roguelike-seasonal", LaunchTarget{Manager: "steam", ID: "300"})
	prefs.SetGameSettingsForProfile("roguelike-seasonal", GameSettings{Language: "deDE", SkipUpdateBeforePlay: true})
	prefs.GameSlug = "roguelike-seasonal"

	if err := store.Save(prefs); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, prefs) {
		t.Fatalf("loaded = %+v, want %+v", loaded, prefs)
	}
	if loaded.RootForProfile("roguelike-seasonal") != fresh ||
		loaded.LaunchTargetForProfile("roguelike-seasonal") != (LaunchTarget{Manager: "steam", ID: "300"}) ||
		loaded.GameSettingsForProfile("roguelike-seasonal").ShouldUpdateBeforePlay() {
		t.Fatalf("extra profile fields not preserved: %+v", loaded)
	}
	if !loaded.GameSettingsForProfile(DefaultGameSlug).ShouldUpdateBeforePlay() {
		t.Fatal("default GameSettings should enable update check before Play")
	}
}

func TestBottlesLaunchArgumentsRespectsOptInAutoLoginAndUserFlags(t *testing.T) {
	info := DiscoveredGame{
		Slug:      "roguelike-fresh-1",
		Realmlist: "198.51.100.10",
		RealmName: "Roguelite - Fresh I",
	}
	login := LoginCredentials{Username: "player", Password: "secret-password"}

	// AutoLogin off: passes only realm flags, never credentials.
	got := BottlesLaunchArguments(GameSettings{BottlesFlags: "-windowed"}, info, login)
	want := []string{"-windowed", "-realmlist", "198.51.100.10", "-realmname", "Roguelite - Fresh I"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AutoLogin=false args = %q, want %q", got, want)
	}

	// AutoLogin on: appends -login and -password.
	got = BottlesLaunchArguments(GameSettings{AutoLogin: true}, info, login)
	want = []string{"-realmlist", "198.51.100.10", "-realmname", "Roguelite - Fresh I", "-login", "player", "-password", "secret-password"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AutoLogin=true args = %q, want %q", got, want)
	}

	// User-supplied flags are not duplicated.
	got = BottlesLaunchArguments(GameSettings{
		AutoLogin:    true,
		BottlesFlags: "-realmlist\ncustom.host\n-login\nalt",
	}, info, login)
	want = []string{"-realmlist", "custom.host", "-login", "alt", "-realmname", "Roguelite - Fresh I"}
	// Unified live client (DefaultGameSlug) omits -realmname so in-game realm
	// switching persists, while keeping -realmlist and opt-in auto-login.
	prodInfo := DiscoveredGame{
		Slug:      DefaultGameSlug,
		Realmlist: "198.51.100.10",
		RealmName: "Rogue-Lite (Live)",
	}
	got = BottlesLaunchArguments(GameSettings{AutoLogin: true}, prodInfo, login)
	want = []string{"-realmlist", "198.51.100.10", "-login", "player", "-password", "secret-password"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DefaultGameSlug args = %q, want %q", got, want)
	}
}

func TestSharedAutoLoginMigratesAndSyncsAcrossProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ebonhold-launcher", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	// Legacy config where auto_login was only saved under production_settings.
	legacyJSON := `{
		"production_root": "/games/live",
		"ptr_root": "/games/ptr",
		"game_slug": "roguelike-fresh-1",
		"production_settings": {"manage_hd": true, "auto_login": true},
		"extra_profiles": {
			"roguelike-fresh-1": {
				"root": "/games/fresh",
				"settings": {"language": "deDE", "skip_update_before_play": true}
			}
		}
	}`
	if err := os.WriteFile(path, []byte(legacyJSON), 0600); err != nil {
		t.Fatal(err)
	}
	store := &PreferencesStore{path: path}
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{DefaultGameSlug, PTRGameSlug, "roguelike-fresh-1"} {
		if !loaded.GameSettingsForProfile(slug).AutoLogin {
			t.Fatalf("expected migrated AutoLogin=true on profile %q", slug)
		}
	}

	// Disabling AutoLogin from Fresh Realm disables it across every profile while keeping per-profile fields intact.
	freshSettings := loaded.GameSettingsForProfile("roguelike-fresh-1")
	freshSettings.AutoLogin = false
	loaded.SetGameSettingsForProfile("roguelike-fresh-1", freshSettings)
	if err := store.Save(loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{DefaultGameSlug, PTRGameSlug, "roguelike-fresh-1"} {
		if reloaded.GameSettingsForProfile(slug).AutoLogin {
			t.Fatalf("expected AutoLogin=false on profile %q after shared disable", slug)
		}
	}
	if !reloaded.GameSettingsForProfile(DefaultGameSlug).ManageHD ||
		reloaded.GameSettingsForProfile("roguelike-fresh-1").Language != "deDE" ||
		reloaded.GameSettingsForProfile("roguelike-fresh-1").ShouldUpdateBeforePlay() {
		t.Fatalf("per-profile settings were altered: %+v", reloaded)
	}
}

package launcher

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedTestClient(t *testing.T, root string, extraFiles map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "Data"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Wow.exe"), []byte("wow-binary"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Data", "patch.MPQ"), make([]byte, 2048), 0600); err != nil {
		t.Fatal(err)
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

func TestConsolidateLiveClientsKeepLegacyCopiesMissingCharsAndDeletesFresh(t *testing.T) {
	legacy := t.TempDir()
	fresh := t.TempDir()
	ptr := t.TempDir()

	seedTestClient(t, legacy, map[string]string{
		"Interface/AddOns/ElvUI/init.lua":                            "elv",
		"WTF/Account/ACC1/Rogue-Lite (Live)/LegacyChar/layout.txt":   "legacy-layout",
		"WTF/Account/ACC1/Roguelite - Fresh I/SharedName/layout.txt": "keep-existing",
	})
	seedTestClient(t, fresh, map[string]string{
		"WTF/Account/ACC1/Roguelite - Fresh I/FreshChar/layout.txt":  "fresh-layout",
		"WTF/Account/ACC1/Roguelite - Fresh I/SharedName/layout.txt": "do-not-overwrite",
	})
	seedTestClient(t, ptr, nil)

	prefs := Preferences{
		ProductionRoot:     legacy,
		PTRRoot:            ptr,
		GameSlug:           "roguelike-fresh-1",
		ProductionLaunch:   LaunchTarget{Manager: "bottles-native", ID: "LegacyBottle"},
		ProductionSettings: GameSettings{Language: "enUS", ManageHD: true, HDCharacters: true},
	}
	prefs.SetRootForProfile("roguelike-fresh-1", fresh)
	prefs.SetLaunchTargetForProfile("roguelike-fresh-1", LaunchTarget{Manager: "bottles-native", ID: "FreshBottle"})
	prefs.SetDiscoveredGames([]Game{
		{Slug: DefaultGameSlug, NameSideBar: "Legacy", RealmName: "Rogue-Lite (Live)"},
		{Slug: "roguelike-fresh-1", NameSideBar: "Fresh I", RealmName: "Roguelite - Fresh I", FileSourceSlug: DefaultGameSlug},
		{Slug: PTRGameSlug, NameSideBar: "PTR", RealmName: "Rogue-Lite (PTR)"},
	})

	plan := PlanLiveConsolidation(prefs)
	if !plan.NeedsPrompt || plan.AutoMigrate || len(plan.Copies) != 2 {
		t.Fatalf("PlanLiveConsolidation = %+v", plan)
	}
	if plan.Copies[0].Slug != DefaultGameSlug || !plan.Copies[0].HasAddons || plan.Copies[0].Characters != 2 {
		t.Fatalf("Legacy copy metadata = %+v", plan.Copies[0])
	}
	if plan.Copies[1].Slug != "roguelike-fresh-1" || plan.Copies[1].HasAddons || plan.Copies[1].Characters != 2 {
		t.Fatalf("Fresh copy metadata = %+v", plan.Copies[1])
	}

	sized := PopulateLiveCopySizes(context.Background(), prefs, plan.Copies)
	for _, c := range sized {
		if !c.SizeKnown || c.SizeBytes == 0 || c.SizeError != "" {
			t.Fatalf("PopulateLiveCopySizes(%s) = %+v", c.Slug, c)
		}
	}

	res, err := ConsolidateLiveClients(context.Background(), prefs, DefaultGameSlug, ConsolidateOptions{CopyMissingCharacters: true})
	if err != nil {
		t.Fatalf("ConsolidateLiveClients failed: %v", err)
	}
	if res.KeptSlug != DefaultGameSlug || res.KeptRoot != legacy || res.CharactersCopied != 1 || res.FreedBytes == 0 {
		t.Fatalf("unexpected consolidate result: %+v", res)
	}
	if _, err := os.Lstat(fresh); !os.IsNotExist(err) {
		t.Fatalf("Fresh folder still exists after consolidation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "Wow.exe")); err != nil {
		t.Fatalf("Legacy folder was damaged: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ptr, "Wow.exe")); err != nil {
		t.Fatalf("PTR folder was damaged: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(legacy, "WTF", "Account", "ACC1", "Roguelite - Fresh I", "FreshChar", "layout.txt")); err != nil || string(got) != "fresh-layout" {
		t.Fatalf("missing Fresh character was not copied: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(legacy, "WTF", "Account", "ACC1", "Roguelite - Fresh I", "SharedName", "layout.txt")); err != nil || string(got) != "keep-existing" {
		t.Fatalf("existing character in kept folder was overwritten: %q, %v", got, err)
	}
	if res.Prefs.ProductionRoot != legacy || res.Prefs.GameSlug != DefaultGameSlug || len(res.Prefs.ExtraProfiles) != 0 || res.Prefs.PTRRoot != ptr {
		t.Fatalf("unexpected consolidated preferences: %+v", res.Prefs)
	}
}

func TestConsolidateLiveClientsKeepFreshPromotesSettingsAndClearsPendingMarker(t *testing.T) {
	legacy := t.TempDir()
	fresh := t.TempDir()
	seedTestClient(t, legacy, nil)
	seedTestClient(t, fresh, map[string]string{
		ptrInstallMarker: "roguelike-fresh-1\n",
	})

	prefs := Preferences{
		ProductionRoot:   legacy,
		GameSlug:         DefaultGameSlug,
		ProductionLaunch: LaunchTarget{Manager: "steam", ID: "100"},
		AutoLogin:        true,
	}
	prefs.SetRootForProfile("roguelike-fresh-1", fresh)
	prefs.SetLaunchTargetForProfile("roguelike-fresh-1", LaunchTarget{Manager: "bottles-native", ID: "FreshBottle"})
	prefs.SetGameSettingsForProfile("roguelike-fresh-1", GameSettings{Language: "frFR", SkipUpdateBeforePlay: true, AutoLogin: true})

	res, err := ConsolidateLiveClients(context.Background(), prefs, "roguelike-fresh-1", ConsolidateOptions{})
	if err != nil {
		t.Fatalf("ConsolidateLiveClients(keep fresh) failed: %v", err)
	}
	if _, err := os.Lstat(legacy); !os.IsNotExist(err) {
		t.Fatalf("Legacy folder still exists: %v", err)
	}
	if res.Prefs.ProductionRoot != fresh ||
		res.Prefs.ProductionLaunch != (LaunchTarget{Manager: "bottles-native", ID: "FreshBottle"}) ||
		res.Prefs.ProductionSettings.Language != "frFR" ||
		res.Prefs.ProductionSettings.ShouldUpdateBeforePlay() ||
		!res.Prefs.SharedAutoLogin() ||
		len(res.Prefs.ExtraProfiles) != 0 {
		t.Fatalf("Fresh profile was not promoted cleanly: %+v", res.Prefs)
	}
	if pending := PendingInstallSlug(fresh); pending != "" {
		t.Fatalf("stale Fresh pending install marker remained: %q", pending)
	}
}

func TestAutoLiveConsolidationPromotesSoleFreshCopyWithoutDeletion(t *testing.T) {
	fresh := t.TempDir()
	seedTestClient(t, fresh, map[string]string{
		ptrInstallMarker: "roguelike-fresh-1\n",
	})

	prefs := Preferences{
		ProductionRoot: filepath.Join(t.TempDir(), "already-deleted-legacy"),
		GameSlug:       "roguelike-fresh-1",
	}
	prefs.SetRootForProfile("roguelike-fresh-1", fresh)
	prefs.SetLaunchTargetForProfile("roguelike-fresh-1", LaunchTarget{Manager: "lutris", ID: "42"})
	prefs.SetGameSettingsForProfile("roguelike-fresh-1", GameSettings{Language: "deDE"})

	plan := PlanLiveConsolidation(prefs)
	if plan.NeedsPrompt || !plan.AutoMigrate || plan.AutoKeepSlug != "roguelike-fresh-1" {
		t.Fatalf("unexpected plan for sole existing Fresh copy: %+v", plan)
	}
	promoted, changed := ApplyAutoLiveConsolidation(&prefs)
	if !changed || promoted != "roguelike-fresh-1" {
		t.Fatalf("ApplyAutoLiveConsolidation = %q, %t", promoted, changed)
	}
	if prefs.ProductionRoot != fresh || prefs.GameSlug != DefaultGameSlug ||
		prefs.ProductionLaunch != (LaunchTarget{Manager: "lutris", ID: "42"}) ||
		prefs.ProductionSettings.Language != "deDE" || len(prefs.ExtraProfiles) != 0 {
		t.Fatalf("unexpected auto-migrated prefs: %+v", prefs)
	}
	if pending := PendingInstallSlug(fresh); pending != "" {
		t.Fatalf("stale pending marker remained: %q", pending)
	}
	if _, err := os.Stat(filepath.Join(fresh, "Wow.exe")); err != nil {
		t.Fatalf("sole Fresh folder was affected: %v", err)
	}
}

func TestConsolidateLiveClientsDetectsDynamicFileSourceSlugAndRefusesUnsafeDelete(t *testing.T) {
	legacy := t.TempDir()
	seedTestClient(t, legacy, nil)

	// An unkept copy lacking Wow.exe must be refused safely without mutating config.
	badExtra := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badExtra, "Data"), 0700); err != nil {
		t.Fatal(err)
	}

	prefs := Preferences{
		ProductionRoot: legacy,
		GameSlug:       DefaultGameSlug,
	}
	prefs.SetDiscoveredGames([]Game{
		{Slug: DefaultGameSlug, NameSideBar: "Legacy"},
		{Slug: "roguelike-season-2", NameSideBar: "Season 2", FileSourceSlug: DefaultGameSlug},
	})
	prefs.SetRootForProfile("roguelike-season-2", badExtra)

	plan := PlanLiveConsolidation(prefs)
	if !plan.NeedsPrompt || len(plan.Copies) != 2 {
		t.Fatalf("expected dynamic file_source_slug consolidation prompt, got %+v", plan)
	}
	_, err := ConsolidateLiveClients(context.Background(), prefs, DefaultGameSlug, ConsolidateOptions{})
	if err == nil || !strings.Contains(err.Error(), "Wow.exe") {
		t.Fatalf("expected refusal to delete folder without Wow.exe, got %v", err)
	}
	if _, statErr := os.Stat(badExtra); statErr != nil {
		t.Fatalf("refused folder was still removed: %v", statErr)
	}
}

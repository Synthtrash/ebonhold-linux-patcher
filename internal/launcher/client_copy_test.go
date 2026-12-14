package launcher

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyClientCopiesIndependentGameFilesAndSkipsPrivateState(t *testing.T) {
	source := t.TempDir()
	data := filepath.Join(source, "Data")
	if err := os.MkdirAll(filepath.Join(data, "Cache"), 0755); err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{
		"Wow.exe":                 "game executable",
		"Launcher.exe":            "launcher binary",
		"Data/base.MPQ":           "game data",
		"Data/Cache/private.wdb":  "cache",
		"WTF/Account/Saved.lua":   "account state",
		".launcher-token":         "secret",
		"Screenshots/private.png": "screenshot",
	} {
		full := filepath.Join(source, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	parent := t.TempDir()
	destination := filepath.Join(parent, "copy")
	if err := CopyClient(context.Background(), source, destination); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"Wow.exe": "game executable", "Launcher.exe": "launcher binary", "Data/base.MPQ": "game data"} {
		got, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(path)))
		if err != nil || string(got) != want {
			t.Fatalf("copied %s = %q, %v; want %q", path, got, err, want)
		}
	}
	if err := os.WriteFile(filepath.Join(destination, "Wow.exe"), []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(source, "Wow.exe"))
	if err != nil || string(original) != "game executable" {
		t.Fatalf("source changed through copy: %q, %v", original, err)
	}
	for _, path := range []string{"Data/Cache/private.wdb", "WTF/Account/Saved.lua", ".launcher-token", "Screenshots/private.png"} {
		if _, err := os.Lstat(filepath.Join(destination, filepath.FromSlash(path))); !os.IsNotExist(err) {
			t.Fatalf("private path %s was copied (err %v)", path, err)
		}
	}
	api := &updaterAPI{}
	u := NewUpdater(api, &Authenticator{API: api}, destination)
	ptr := manifest(nil, Game{Slug: "roguelike", Realmlist: "ptr.example", Files: []ManifestFile{
		file("1", "Data/base.MPQ", []byte("game data"), nil),
	}})
	if !PTRNeedsInstall(destination) || PTRNeedsInstall(source) {
		t.Fatal("only the new copy should require a PTR update")
	}
	if _, err := u.Run(context.Background(), ptr, "token", UpdateOptions{GameSlug: "roguelike", Verify: true}, nil); err != nil {
		t.Fatal(err)
	}
	if !PTRNeedsInstall(destination) {
		t.Fatal("verification allowed play without installing PTR")
	}
	if _, err := u.Run(context.Background(), ptr, "token", UpdateOptions{GameSlug: "roguelike"}, nil); err != nil {
		t.Fatal(err)
	}
	realm, err := os.ReadFile(filepath.Join(destination, "Data", "enUS", "realmlist.wtf"))
	if err != nil || string(realm) != "set realmlist ptr.example\n" || PTRNeedsInstall(destination) {
		t.Fatalf("updated copy is not ready for PTR: realm=%q err=%v", realm, err)
	}
}

func TestCopyClientForExtraProfileGatesUntilMatchingUpdate(t *testing.T) {
	source := t.TempDir()
	mustWrite(t, filepath.Join(source, "Wow.exe"), []byte("wow"))
	mustWrite(t, filepath.Join(source, "Data", "base.MPQ"), []byte("data"))
	destination := filepath.Join(t.TempDir(), "seasonal")

	if err := CopyClientForProfile(context.Background(), source, destination, "roguelike-seasonal"); err != nil {
		t.Fatal(err)
	}
	if got := PendingInstallSlug(destination); got != "roguelike-seasonal" {
		t.Fatalf("PendingInstallSlug = %q, want roguelike-seasonal", got)
	}
	if PTRNeedsInstall(destination) || !ProfileNeedsInstall(destination, "roguelike-seasonal") {
		t.Fatal("extra profile copy reported wrong pending install state")
	}

	api := &updaterAPI{}
	u := NewUpdater(api, &Authenticator{API: api}, destination)
	games := manifest(nil,
		Game{Slug: "roguelike-prod", Realmlist: "prod.example", Files: []ManifestFile{file("1", "Data/base.MPQ", []byte("data"), nil)}},
		Game{Slug: "roguelike-seasonal", Realmlist: "seasonal.example", Files: []ManifestFile{file("1", "Data/base.MPQ", []byte("data"), nil)}},
	)
	if _, err := u.Run(context.Background(), games, "token", UpdateOptions{GameSlug: "roguelike-prod"}, nil); err == nil {
		t.Fatal("allowed Production update on pending roguelike-seasonal copy")
	}
	if _, err := u.Run(context.Background(), games, "token", UpdateOptions{GameSlug: "roguelike-seasonal"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := PendingInstallSlug(destination); got != "" {
		t.Fatalf("pending install marker remained after update: %q", got)
	}
	realm, err := os.ReadFile(filepath.Join(destination, "Data", "enUS", "realmlist.wtf"))
	if err != nil || string(realm) != "set realmlist seasonal.example\n" {
		t.Fatalf("realmlist = %q, err=%v", realm, err)
	}

	// A stale unified Fresh pending marker is cleared when updating under Production.
	freshDest := filepath.Join(t.TempDir(), "fresh")
	if err := CopyClientForProfile(context.Background(), source, freshDest, "roguelike-fresh-1"); err != nil {
		t.Fatal(err)
	}
	freshUpdater := NewUpdater(api, &Authenticator{API: api}, freshDest)
	if _, err := freshUpdater.Run(context.Background(), games, "token", UpdateOptions{GameSlug: "roguelike-prod"}, nil); err != nil {
		t.Fatalf("Production update on pending unified Fresh copy failed: %v", err)
	}
	if got := PendingInstallSlug(freshDest); got != "" {
		t.Fatalf("stale unified Fresh marker remained after Production update: %q", got)
	}
}

func TestCopyClientWithOptionalAddonsAndSettings(t *testing.T) {
	source := t.TempDir()
	for path, contents := range map[string]string{
		"Wow.exe":                                       "wow",
		"Data/base.MPQ":                                 "data",
		"Interface/AddOns/MyAddon/init.lua":             "addon code",
		"Interface/AddOns/.ebonhold-launcher-addons.json": `{"addons":{}}`,
		"Interface/AddOns/.hidden-backup/old.lua":       "skip hidden",
		"WTF/Config.wtf":                                `SET gxWindow "1"`,
		"WTF/Account/PLAYER/macros-cache.txt":           "macros",
		".updaterToken":                                 "secret",
		"Screenshots/shot.jpg":                          "shot",
		"Cache/old.wdb":                                 "cache",
	} {
		mustWrite(t, filepath.Join(source, filepath.FromSlash(path)), []byte(contents))
	}
	destination := filepath.Join(t.TempDir(), "fresh-with-opts")
	opts := ClientCopyOptions{
		GameSlug:     "roguelike-fresh-1",
		CopyAddons:   true,
		CopySettings: true,
	}

	baseNeeded, _, err := ClientCopySpace(context.Background(), source, destination)
	if err != nil {
		t.Fatal(err)
	}
	optsNeeded, _, err := ClientCopySpaceWithOptions(context.Background(), source, destination, opts)
	if err != nil {
		t.Fatal(err)
	}
	if optsNeeded <= baseNeeded {
		t.Fatalf("ClientCopySpaceWithOptions (%d) should exceed base (%d)", optsNeeded, baseNeeded)
	}

	if err := CopyClientWithOptions(context.Background(), source, destination, opts); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"Wow.exe":                                         "wow",
		"Data/base.MPQ":                                   "data",
		"Interface/AddOns/MyAddon/init.lua":               "addon code",
		"Interface/AddOns/.ebonhold-launcher-addons.json": `{"addons":{}}`,
		"WTF/Config.wtf":                                  `SET gxWindow "1"`,
		"WTF/Account/PLAYER/macros-cache.txt":             "macros",
	} {
		got, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(path)))
		if err != nil || string(got) != want {
			t.Fatalf("copied %s = %q, %v; want %q", path, got, err, want)
		}
	}
	for _, skipped := range []string{
		".updaterToken",
		"Screenshots/shot.jpg",
		"Cache/old.wdb",
		"Interface/AddOns/.hidden-backup/old.lua",
	} {
		if _, err := os.Lstat(filepath.Join(destination, filepath.FromSlash(skipped))); !os.IsNotExist(err) {
			t.Fatalf("private or hidden path %s was copied (err %v)", skipped, err)
		}
	}
}

func TestClientCopySpaceCountsCopiedFilesWithoutCreatingDestination(t *testing.T) {
	source, parent := t.TempDir(), t.TempDir()
	for path, contents := range map[string]string{
		"Wow.exe":                "wow",
		"Client.DLL":              "dll",
		"Data/base.MPQ":          "data",
		"Data/Cache/private.wdb": "private",
		"Data/.hidden":           "hidden",
		"WTF/account.lua":        "private",
	} {
		full := filepath.Join(source, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	destination := filepath.Join(parent, "copy")
	needed, available, err := ClientCopySpace(context.Background(), source, destination)
	if err != nil {
		t.Fatal(err)
	}
	if want := uint64(len("wow") + len("dll") + len("data")); needed != want {
		t.Fatalf("needed = %d; want %d", needed, want)
	}
	if available == 0 {
		t.Fatal("destination parent reported no available space")
	}
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("preview created destination: %v", err)
	}
}

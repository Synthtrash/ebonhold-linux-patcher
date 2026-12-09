package launcher

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestClientFolder(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Data"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Wow.exe"), []byte("exe"), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverCharacterProfilesSkipsSavedVariablesAndSymlinks(t *testing.T) {
	root := makeTestClientFolder(t)
	writeTestFile(t, filepath.Join(root, "WTF", "Account", "TRASHY", "SavedVariables", "ElvUI.lua"), "global")
	writeTestFile(t, filepath.Join(root, "WTF", "Account", "TRASHY", "Rogue-Lite (Live)", "Zed", "layout-local.txt"), "zed")
	writeTestFile(t, filepath.Join(root, "WTF", "Account", "TRASHY", "Rogue-Lite (Live)", "Alpha", "layout-local.txt"), "alpha")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "WTF", "Account", "TRASHY", "Rogue-Lite (Live)", "Linked")); err != nil {
		t.Fatal(err)
	}

	got, err := DiscoverCharacterProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Character != "Alpha" || got[1].Character != "Zed" {
		t.Fatalf("DiscoverCharacterProfiles() = %+v, want [Alpha, Zed]", got)
	}
}

func TestSyncProfileDataCrossClientAndConfigRealmRewrite(t *testing.T) {
	src := makeTestClientFolder(t)
	dst := makeTestClientFolder(t)

	writeTestFile(t, filepath.Join(src, ".updaterToken"), "secret-token")
	writeTestFile(t, filepath.Join(src, "Interface", "AddOns", "ElvUI", "init.lua"), "addon-code")
	writeTestFile(t, filepath.Join(src, "Interface", "AddOns", ".ebonhold-launcher-addons.json"), `{"addons":{}}`)
	writeTestFile(t, filepath.Join(src, "Interface", "AddOns", ".hidden"), "ignore-me")
	writeTestFile(t, filepath.Join(src, "WTF", "Config.wtf"), "SET gxWindow \"1\"\nSET realmName \"Rogue-Lite (Live)\"\n")
	writeTestFile(t, filepath.Join(src, "WTF", "Account", "TRASHY", "bindings-cache.wtf"), "bind-1")
	writeTestFile(t, filepath.Join(src, "WTF", "Account", "TRASHY", "SavedVariables", "ElvUI.lua"), "acc-sv")
	writeTestFile(t, filepath.Join(src, "WTF", "Account", "TRASHY", "Rogue-Lite (Live)", "MainChar", "layout-local.txt"), "main-layout")
	writeTestFile(t, filepath.Join(src, "WTF", "Account", "TRASHY", "Rogue-Lite (Live)", "MainChar", "SavedVariables", "Details.lua"), "char-sv")
	writeTestFile(t, filepath.Join(src, "WTF", "Account", "TRASHY", "Rogue-Lite (Live)", "AltChar", "macros-cache.txt"), "alt-macros")

	res, err := SyncProfileData(context.Background(), src, dst, ProfileSyncOptions{
		CopyAddons:     true,
		CopyConfig:     true,
		CopyAccountWTF: true,
		CopyCharacters: true,
		TargetRealm:    "Roguelite - Fresh I",
	})
	if err != nil {
		t.Fatalf("SyncProfileData failed: %v", err)
	}
	if !res.AddonsCopied || !res.ConfigCopied || res.AccountsCopied != 1 || res.CharactersCopied != 2 {
		t.Fatalf("unexpected sync result: %+v", res)
	}

	// Private tokens and arbitrary dotfiles must never be copied.
	for _, forbidden := range []string{
		filepath.Join(dst, ".updaterToken"),
		filepath.Join(dst, "Interface", "AddOns", ".hidden"),
	} {
		if _, err := os.Lstat(forbidden); !os.IsNotExist(err) {
			t.Fatalf("forbidden file copied: %s", forbidden)
		}
	}

	// Config.wtf preserves graphics CVars and rewrites realmName for the destination realm.
	cfg, err := os.ReadFile(filepath.Join(dst, "WTF", "Config.wtf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg), `SET gxWindow "1"`) || !strings.Contains(string(cfg), `SET realmName "Roguelite - Fresh I"`) {
		t.Fatalf("copied Config.wtf = %q", string(cfg))
	}

	// Add-ons, account SavedVariables, and remapped character profiles exist.
	for path, want := range map[string]string{
		filepath.Join(dst, "Interface", "AddOns", "ElvUI", "init.lua"):                                        "addon-code",
		filepath.Join(dst, "Interface", "AddOns", ".ebonhold-launcher-addons.json"):                           `{"addons":{}}`,
		filepath.Join(dst, "WTF", "Account", "TRASHY", "bindings-cache.wtf"):                                  "bind-1",
		filepath.Join(dst, "WTF", "Account", "TRASHY", "SavedVariables", "ElvUI.lua"):                         "acc-sv",
		filepath.Join(dst, "WTF", "Account", "TRASHY", "Roguelite - Fresh I", "MainChar", "layout-local.txt"): "main-layout",
		filepath.Join(dst, "WTF", "Account", "TRASHY", "Roguelite - Fresh I", "AltChar", "macros-cache.txt"):  "alt-macros",
	} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q (%v), want %q", path, got, err, want)
		}
	}
}

func TestSyncProfileDataToNewCharacterAcrossAndWithinClient(t *testing.T) {
	src := makeTestClientFolder(t)
	dst := makeTestClientFolder(t)

	cp := CharacterProfile{Account: "TRASHY", Realm: "Rogue-Lite (Live)", Character: "MainChar"}
	writeTestFile(t, filepath.Join(src, "WTF", "Account", cp.Account, cp.Realm, cp.Character, "chat-cache.txt"), "chat-config")

	// Cross-client copy to a brand-new character name on a new realm.
	res, err := SyncProfileData(context.Background(), src, dst, ProfileSyncOptions{
		CopyCharacters:  true,
		SourceCharacter: &cp,
		TargetRealm:     "Roguelite - Fresh I",
		TargetCharacter: "FreshMain",
	})
	if err != nil || res.CharactersCopied != 1 {
		t.Fatalf("cross-client new-char copy = %+v, %v", res, err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "WTF", "Account", "TRASHY", "Roguelite - Fresh I", "FreshMain", "chat-cache.txt"))
	if err != nil || string(got) != "chat-config" {
		t.Fatalf("new character file = %q, %v", got, err)
	}

	// Same-client copy to a new alt character name.
	res, err = SyncProfileData(context.Background(), src, src, ProfileSyncOptions{
		CopyCharacters:  true,
		SourceCharacter: &cp,
		TargetRealm:     "Rogue-Lite (Live)",
		TargetCharacter: "NewAlt",
	})
	if err != nil || res.CharactersCopied != 1 {
		t.Fatalf("same-client new-char copy = %+v, %v", res, err)
	}
	got, err = os.ReadFile(filepath.Join(src, "WTF", "Account", "TRASHY", "Rogue-Lite (Live)", "NewAlt", "chat-cache.txt"))
	if err != nil || string(got) != "chat-config" {
		t.Fatalf("same-client alt file = %q, %v", got, err)
	}

	// Reject path traversal and same-character overwrite.
	if _, err := SyncProfileData(context.Background(), src, dst, ProfileSyncOptions{
		CopyCharacters:  true,
		SourceCharacter: &cp,
		TargetCharacter: "../escape",
	}); err == nil {
		t.Fatal("accepted path traversal in TargetCharacter")
	}
	if _, err := SyncProfileData(context.Background(), src, src, ProfileSyncOptions{
		CopyCharacters:  true,
		SourceCharacter: &cp,
		TargetRealm:     cp.Realm,
		TargetCharacter: cp.Character,
	}); err == nil {
		t.Fatal("accepted identical same-client character overwrite")
	}
}

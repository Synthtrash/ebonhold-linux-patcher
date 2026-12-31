package launcher

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImportLocalZipUntrackedScanAndRemove(t *testing.T) {
	root := t.TempDir()
	zipDir := t.TempDir()

	// Create a wrapped GitHub-style zip with non-addon folders (.github, docs) plus a real addon.
	zipBytes := makeTestZip(t, map[string]string{
		"Author-ManualMod-main/.github/workflows/ci.yml": "name: ci\n",
		"Author-ManualMod-main/ManualMod/ManualMod.toc": "## Title: |cff00ff00Manual Mod|r\n## Author: SomeDev\n## Version: 2.1\n## Notes: Hand-imported helper.\nCore.lua\n",
		"Author-ManualMod-main/ManualMod/Core.lua":      "return true\n",
	})
	zipPath := filepath.Join(zipDir, "ManualMod-2.1.zip")
	if err := os.WriteFile(zipPath, zipBytes, 0644); err != nil {
		t.Fatal(err)
	}

	// Also drop a pre-existing local addon folder directly in Interface/AddOns.
	writeAddonFile(t, root, "BagBrother", "BagBrother.toc", "## Title: BagBrother\n## Notes: Local bag tracker.\nMain.lua\n")
	writeAddonFile(t, root, "BagBrother", "Main.lua", "return 1\n")

	// And a folder that matches a tracked addon so we verify it is excluded from Untracked.
	writeAddonFile(t, root, "ElvUI", "ElvUI.toc", "## Title: ElvUI\nMain.lua\n")
	writeAddonFile(t, root, "ElvUI", "Main.lua", "return 1\n")

	manager := NewAddonManager(nil, root)
	folders, err := manager.ImportLocalZip(zipPath)
	if err != nil {
		t.Fatalf("ImportLocalZip() error = %v", err)
	}
	if len(folders) != 1 || folders[0] != "ManualMod" {
		t.Fatalf("ImportLocalZip() folders = %v, want [ManualMod]", folders)
	}
	if _, err := os.Stat(filepath.Join(root, "Interface", "AddOns", ".github")); !os.IsNotExist(err) {
		t.Fatal(".github folder should not be extracted into Interface/AddOns")
	}

	untracked, err := manager.UntrackedAddons("ElvUI")
	if err != nil {
		t.Fatalf("UntrackedAddons() error = %v", err)
	}
	if len(untracked) != 2 {
		t.Fatalf("UntrackedAddons() count = %d, want 2: %+v", len(untracked), untracked)
	}

	var importedSlug string
	foundBag, foundManual := false, false
	for _, st := range untracked {
		switch st.Addon.Name {
		case "BagBrother":
			foundBag = true
			if st.State != "UNTRACKED" {
				t.Fatalf("BagBrother state = %q, want UNTRACKED", st.State)
			}
		case "Manual Mod":
			foundManual = true
			importedSlug = st.Addon.Slug
			if st.State != "IMPORTED" || st.Addon.Author != "SomeDev" || st.Addon.Version != "2.1" {
				t.Fatalf("Manual Mod metadata = %+v, state = %q", st.Addon, st.State)
			}
		}
	}
	if !foundBag || !foundManual {
		t.Fatalf("missing expected untracked entries: %+v", untracked)
	}

	// Remove the imported zip addon cleanly.
	msgs, err := manager.RemoveImported([]string{importedSlug})
	if err != nil || len(msgs) == 0 {
		t.Fatalf("RemoveImported() = (%v, %v)", msgs, err)
	}
	if _, err := os.Stat(filepath.Join(root, "Interface", "AddOns", "ManualMod")); !os.IsNotExist(err) {
		t.Fatal("ManualMod folder still present after RemoveImported")
	}
}

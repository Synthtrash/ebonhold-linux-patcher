package launcher

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCharFile(t *testing.T, root, acc, realm, char, rel, content string) {
	t.Helper()
	full := filepath.Join(root, "WTF", "Account", acc, realm, char, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestAddOnsTxtEnableDisableConflictSuppressionAndCharCopy(t *testing.T) {
	root := t.TempDir()
	writeAddonFile(t, root, "TrashLink", "TrashLink.toc", "## Title: TrashLink\n## SavedVariables: TrashLinkDB\nMain.lua\n")
	writeAddonFile(t, root, "TrashLink", "Main.lua", "SLASH_TL1 = '/tlink'\n")
	writeAddonFile(t, root, "_ConflictDemo", "_ConflictDemo.toc", "## Title: Conflict Demo\n## SavedVariables: TrashLinkDB\nDemo.lua\n")
	writeAddonFile(t, root, "_ConflictDemo", "Demo.lua", "SLASH_CD1 = '/tlink'\n")

	writeCharFile(t, root, "TRASHY", "Fresh I", "MainChar", "AddOns.txt", "TrashLink: enabled\r\n_ConflictDemo: enabled\r\n")
	writeCharFile(t, root, "TRASHY", "Fresh I", "MainChar", "SavedVariables/Trashed.lua", "TrashedDB = { main = true }\n")
	writeCharFile(t, root, "TRASHY", "Fresh I", "MainChar", "macros-cache.txt", "MACRO 1\n")
	writeCharFile(t, root, "TRASHY", "Fresh I", "AltChar", "AddOns.txt", "TrashLink: enabled\r\n_ConflictDemo: enabled\r\n")
	writeCharFile(t, root, "TRASHY", "Fresh I", "AltChar", "SavedVariables/Trashed.lua", "TrashedDB = { alt = true }\n")

	manager := NewAddonManager(nil, root)
	chars, err := manager.ListAddonCharacters()
	if err != nil || len(chars) != 2 {
		t.Fatalf("ListAddonCharacters() = (%+v, %v), want 2", chars, err)
	}

	// Initially conflicts exist.
	conflicts, err := manager.CheckConflicts()
	if err != nil || len(conflicts) == 0 {
		t.Fatalf("expected conflicts before disable, got (%+v, %v)", conflicts, err)
	}

	// Disable _ConflictDemo on MainChar only -> All characters reports Mixed.
	mainKey := "TRASHY/Fresh I/MainChar"
	altKey := "TRASHY/Fresh I/AltChar"
	if n, err := manager.SetAddonsEnabled(mainKey, []string{"_ConflictDemo"}, false); err != nil || n != 1 {
		t.Fatalf("SetAddonsEnabled(main) = (%d, %v)", n, err)
	}
	allStates, err := manager.AddonStates("", []string{"_ConflictDemo", "TrashLink"})
	if err != nil || allStates["_conflictdemo"] != AddonMixed || allStates["trashlink"] != AddonEnabled {
		t.Fatalf("AddonStates(all) = %+v, err = %v", allStates, err)
	}

	// Checking conflicts scoped to MainChar skips disabled _ConflictDemo -> 0 conflicts!
	disabledMain, err := manager.DisabledFolders(mainKey)
	if err != nil {
		t.Fatal(err)
	}
	conflictsMain, err := manager.CheckConflicts(disabledMain...)
	if err != nil || len(conflictsMain) != 0 {
		t.Fatalf("expected 0 conflicts on MainChar after disabling _ConflictDemo, got %+v", conflictsMain)
	}

	// Copy MainChar's AddOns.txt + SavedVariables + Macros to AltChar!
	copied, err := manager.CopyCharacterSettings(mainKey, []string{altKey}, CharacterCopyOptions{
		AddOnsList:     true,
		SavedVariables: true,
		MacrosAndBinds: true,
	})
	if err != nil || copied != 1 {
		t.Fatalf("CopyCharacterSettings() = (%d, %v)", copied, err)
	}

	// AltChar now has _ConflictDemo disabled, MainChar's Trashed.lua, and macros-cache.txt!
	allStates, err = manager.AddonStates("", []string{"_ConflictDemo"})
	if err != nil || allStates["_conflictdemo"] != AddonDisabled {
		t.Fatalf("expected _ConflictDemo disabled across all characters after copy, got %+v", allStates)
	}
	gotSV, err := os.ReadFile(filepath.Join(root, "WTF", "Account", "TRASHY", "Fresh I", "AltChar", "SavedVariables", "Trashed.lua"))
	if err != nil || !strings.Contains(string(gotSV), "main = true") {
		t.Fatalf("AltChar SavedVariables/Trashed.lua = %q, err = %v", gotSV, err)
	}
	if _, err := os.Stat(filepath.Join(root, "WTF", "Account", "TRASHY", "Fresh I", "AltChar", "macros-cache.txt")); err != nil {
		t.Fatalf("AltChar macros-cache.txt missing: %v", err)
	}
}

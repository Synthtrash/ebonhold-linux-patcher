package launcher

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAddonFile(t *testing.T, root, folder, rel, content string) {
	t.Helper()
	full := filepath.Join(root, "Interface", "AddOns", folder, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckConflictsDetectsRealCollisionsAndIgnoresSafeHooks(t *testing.T) {
	root := t.TempDir()

	// 1. EbonAPI-AutoCallboard declares X-EbonAPI-Legacy: AutoCallboard, while AutoCallboard is also installed.
	writeAddonFile(t, root, "EbonAPI", "EbonAPI.toc", "## Title: EbonAPI\n## SavedVariables: EbonAPIDB\nCore.lua\n")
	writeAddonFile(t, root, "EbonAPI", "Core.lua", "GameTooltip:HookScript('OnTooltipSetItem', function() end)\n")

	writeAddonFile(t, root, "EbonAPI-AutoCallboard", "EbonAPI-AutoCallboard.toc",
		"## Title: EbonAPI - AutoCallboard\n## Dependencies: EbonAPI\n## X-Part-Of: EbonAPI\n## X-EbonAPI-Legacy: AutoCallboard\n## SavedVariables: EbonAPIDB\nMain.lua\n")
	writeAddonFile(t, root, "EbonAPI-AutoCallboard", "Main.lua", "SLASH_AC1 = '/cb'\n")

	writeAddonFile(t, root, "AutoCallboard", "AutoCallboard.toc",
		"## Title: AutoCallboard\n## SavedVariables: SharedClashDB\nMain.lua\n")
	writeAddonFile(t, root, "AutoCallboard", "Main.lua", "SLASH_LEGACYCB1 = '/cb'\n")

	// 2. Two unrelated addons share SavedVariable SharedClashDB; BadAddon also overwrites ProjectEbonhold.onEventReceived
	//    and uses destructive SetScript on GameTooltip:OnTooltipSetItem, and depends on MissingLib.
	writeAddonFile(t, root, "BadAddon", "BadAddon.toc",
		"## Title: BadAddon\n## SavedVariables: SharedClashDB\n## Dependencies: MissingLib\nCore.lua\nLibs/Ace3.lua\n")
	writeAddonFile(t, root, "BadAddon", "Core.lua", strings.Join([]string{
		"-- SLASH_IGNORED1 = '/ignored'",
		"ProjectEbonhold.onEventReceived = function() end",
		"GameTooltip:SetScript('OnTooltipSetItem', function() end)",
	}, "\n"))
	// Embedded Libs/ path should be ignored so shared libraries do not cause false positives.
	writeAddonFile(t, root, "BadAddon", "Libs/Ace3.lua", "SLASH_LIB1 = '/libcmd'\n")

	writeAddonFile(t, root, "GoodAddon", "GoodAddon.toc", "## Title: GoodAddon\nCore.lua\nLibs/Ace3.lua\n")
	writeAddonFile(t, root, "GoodAddon", "Core.lua", "GameTooltip:HookScript('OnShow', function() end)\n")
	writeAddonFile(t, root, "GoodAddon", "Libs/Ace3.lua", "SLASH_LIB1 = '/libcmd'\n")

	manager := NewAddonManager(nil, root)
	conflicts, err := manager.CheckConflicts()
	if err != nil {
		t.Fatalf("CheckConflicts() error = %v", err)
	}

	has := func(kind, target string) bool {
		for _, c := range conflicts {
			if c.Kind == kind && c.Target == target {
				return true
			}
		}
		return false
	}

	for _, want := range [][2]string{
		{"legacy_duplicate", "AutoCallboard"},
		{"missing_dependency", "MissingLib"},
		{"saved_variables", "SharedClashDB"},
		{"destructive_hook", "ProjectEbonhold.onEventReceived"},
		{"destructive_hook", "GameTooltip:OnTooltipSetItem"},
		{"slash_command", "/cb"},
	} {
		if !has(want[0], want[1]) {
			t.Errorf("missing expected conflict (%s, %s); got %+v", want[0], want[1], conflicts)
		}
	}

	// Suite-internal EbonAPIDB, commented slash command, Libs/ slash command, and additive HookScript(OnShow) must NOT fire.
	for _, unwanted := range [][2]string{
		{"saved_variables", "EbonAPIDB"},
		{"slash_command", "/ignored"},
		{"slash_command", "/libcmd"},
		{"destructive_hook", "GameTooltip:OnShow"},
	} {
		if has(unwanted[0], unwanted[1]) {
			t.Errorf("unexpected false-positive conflict (%s, %s); got %+v", unwanted[0], unwanted[1], conflicts)
		}
	}
}

package launcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type AddonConflictSeverity string

const (
	ConflictHigh   AddonConflictSeverity = "high"
	ConflictMedium AddonConflictSeverity = "medium"
)

// AddonConflict describes a static compatibility issue detected across installed
// folders under Interface/AddOns.
type AddonConflict struct {
	Severity AddonConflictSeverity `json:"severity"`
	Kind     string                `json:"kind"`
	Target   string                `json:"target"`
	Addons   []string              `json:"addons"`
	Summary  string                `json:"summary"`
}

const (
	maxConflictLuaBytes = 2 << 20
	maxConflictLuaFiles = 96
)

var (
	reSlashCmdAssign  = regexp.MustCompile(`(?m)\bSLASH_[A-Za-z0-9_]+\d+\s*=\s*["'](/[A-Za-z0-9_-]+)["']`)
	reSharedSetScript = regexp.MustCompile(`\b(GameTooltip|ItemRefTooltip|MerchantFrame|PlayerTalentFrame|CharacterFrame|SpellBookFrame|QuestLogFrame|WorldMapFrame|Minimap|ChatFrame1|UIParent|ContainerFrame1|BankFrame|AuctionFrame|MailFrame|TradeFrame|GossipFrame|LootFrame)\s*:\s*(SetScript|HookScript)\s*\(\s*["'](On[A-Za-z]+)["']`)
	reEbonholdAssign  = regexp.MustCompile(`(?m)\bProjectEbonhold\.([A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)?)\s*=\s*([^=\n]+)`)
)

type scannedAddon struct {
	folder        string
	suite         string
	savedVars     []string
	deps          []string
	legacyReplaces []string
	slashCmds     map[string]bool
	setScripts    map[string]bool
	hookScripts   map[string]bool
	ebonholdWrites map[string]bool
}

// CheckConflicts performs a fast read-only static scan of Interface/AddOns to flag
// duplicate SavedVariables, missing dependencies, EbonAPI legacy duplicates,
// colliding slash commands, and destructive overwrites on shared frames or APIs.
// Folders listed in disabledFolders are skipped so disabling one half of a clash clears it.
func (m *AddonManager) CheckConflicts(disabledFolders ...string) ([]AddonConflict, error) {
	addonsDir, err := m.addonsDir(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(addonsDir)
	if err != nil {
		return nil, err
	}

	disabledLower := make(map[string]bool, len(disabledFolders))
	for _, f := range disabledFolders {
		if clean := strings.ToLower(strings.TrimSpace(f)); clean != "" {
			disabledLower[clean] = true
		}
	}

	installedLower := make(map[string]string, len(entries))
	var folders []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !safeFolder(name) {
			continue
		}
		info, statErr := os.Lstat(filepath.Join(addonsDir, name))
		if statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		lower := strings.ToLower(name)
		if disabledLower[lower] {
			continue
		}
		installedLower[lower] = name
		if strings.HasPrefix(lower, "blizzard_") || lower == "projectebonhold" {
			continue
		}
		folders = append(folders, name)
	}
	sort.Strings(folders)

	addons := make([]scannedAddon, 0, len(folders))
	for _, folder := range folders {
		scanned, ok := scanInstalledAddon(addonsDir, folder)
		if ok {
			addons = append(addons, scanned)
		}
	}

	var conflicts []AddonConflict

	// 1. Legacy duplicate modules (e.g. ## X-EbonAPI-Legacy: AutoCallboard while AutoCallboard is also installed).
	for _, a := range addons {
		for _, legacy := range a.legacyReplaces {
			if other, exists := installedLower[strings.ToLower(legacy)]; exists && !strings.EqualFold(other, a.folder) {
				pair := sortedPair(a.folder, other)
				conflicts = append(conflicts, AddonConflict{
					Severity: ConflictHigh,
					Kind:     "legacy_duplicate",
					Target:   other,
					Addons:   pair,
					Summary:  fmt.Sprintf("%s replaces legacy add-on %s, but both are installed.", a.folder, other),
				})
			}
		}
	}

	// 2. Missing hard dependencies (Dependencies / RequiredDeps).
	for _, a := range addons {
		for _, dep := range a.deps {
			lower := strings.ToLower(dep)
			if strings.HasPrefix(lower, "blizzard_") || lower == "projectebonhold" {
				continue
			}
			if _, exists := installedLower[lower]; !exists {
				conflicts = append(conflicts, AddonConflict{
					Severity: ConflictHigh,
					Kind:     "missing_dependency",
					Target:   dep,
					Addons:   []string{a.folder},
					Summary:  fmt.Sprintf("%s requires %s, which is not installed.", a.folder, dep),
				})
			}
		}
	}

	// 3. Duplicate SavedVariables across unrelated addons.
	savedOwners := make(map[string][]scannedAddon)
	savedDisplay := make(map[string]string)
	for _, a := range addons {
		seen := make(map[string]bool, len(a.savedVars))
		for _, sv := range a.savedVars {
			key := strings.ToLower(sv)
			if seen[key] {
				continue
			}
			seen[key] = true
			savedOwners[key] = append(savedOwners[key], a)
			if savedDisplay[key] == "" {
				savedDisplay[key] = sv
			}
		}
	}
	for key, owners := range savedOwners {
		if len(owners) < 2 || allSameSuite(owners) {
			continue
		}
		names := addonNames(owners)
		conflicts = append(conflicts, AddonConflict{
			Severity: ConflictHigh,
			Kind:     "saved_variables",
			Target:   savedDisplay[key],
			Addons:   names,
			Summary:  fmt.Sprintf("%s both declare SavedVariable %s and will overwrite each other's settings.", strings.Join(names, " and "), savedDisplay[key]),
		})
	}

	// 4. Destructive overwrites on ProjectEbonhold.* handlers.
	ebonholdOwners := make(map[string][]scannedAddon)
	for _, a := range addons {
		for field := range a.ebonholdWrites {
			if strings.EqualFold(field, "onEventReceived") {
				conflicts = append(conflicts, AddonConflict{
					Severity: ConflictHigh,
					Kind:     "destructive_hook",
					Target:   "ProjectEbonhold.onEventReceived",
					Addons:   []string{a.folder},
					Summary:  fmt.Sprintf("%s directly reassigns ProjectEbonhold.onEventReceived, which breaks other Ebonhold add-ons.", a.folder),
				})
				continue
			}
			ebonholdOwners[field] = append(ebonholdOwners[field], a)
		}
	}
	for field, owners := range ebonholdOwners {
		if len(owners) < 2 || allSameSuite(owners) {
			continue
		}
		names := addonNames(owners)
		conflicts = append(conflicts, AddonConflict{
			Severity: ConflictHigh,
			Kind:     "destructive_hook",
			Target:   "ProjectEbonhold." + field,
			Addons:   names,
			Summary:  fmt.Sprintf("%s both overwrite ProjectEbonhold.%s.", strings.Join(names, " and "), field),
		})
	}

	// 5. Destructive SetScript collisions on shared Blizzard/Ebonhold frames.
	// Additive HookScript+HookScript is safe; SetScript+SetScript or SetScript+HookScript clashes.
	setOwners := make(map[string][]scannedAddon)
	hookOwners := make(map[string][]scannedAddon)
	for _, a := range addons {
		for target := range a.setScripts {
			setOwners[target] = append(setOwners[target], a)
		}
		for target := range a.hookScripts {
			hookOwners[target] = append(hookOwners[target], a)
		}
	}
	for target, setters := range setOwners {
		combined := append([]scannedAddon(nil), setters...)
		seen := make(map[string]bool, len(combined))
		for _, s := range combined {
			seen[s.folder] = true
		}
		for _, h := range hookOwners[target] {
			if !seen[h.folder] {
				combined = append(combined, h)
				seen[h.folder] = true
			}
		}
		if len(combined) < 2 || allSameSuite(combined) {
			continue
		}
		names := addonNames(combined)
		setterNames := addonNames(setters)
		conflicts = append(conflicts, AddonConflict{
			Severity: ConflictHigh,
			Kind:     "destructive_hook",
			Target:   target,
			Addons:   names,
			Summary:  fmt.Sprintf("%s uses SetScript on %s, which can wipe handlers from %s.", strings.Join(setterNames, ", "), target, strings.Join(names, ", ")),
		})
	}

	// 6. Duplicate slash commands.
	slashOwners := make(map[string][]scannedAddon)
	for _, a := range addons {
		for cmd := range a.slashCmds {
			slashOwners[cmd] = append(slashOwners[cmd], a)
		}
	}
	for cmd, owners := range slashOwners {
		if len(owners) < 2 || allSameSuite(owners) {
			continue
		}
		names := addonNames(owners)
		conflicts = append(conflicts, AddonConflict{
			Severity: ConflictMedium,
			Kind:     "slash_command",
			Target:   cmd,
			Addons:   names,
			Summary:  fmt.Sprintf("%s both register slash command %s.", strings.Join(names, " and "), cmd),
		})
	}

	sort.Slice(conflicts, func(i, j int) bool {
		if conflicts[i].Severity != conflicts[j].Severity {
			return conflicts[i].Severity == ConflictHigh
		}
		if conflicts[i].Kind != conflicts[j].Kind {
			return conflicts[i].Kind < conflicts[j].Kind
		}
		if conflicts[i].Target != conflicts[j].Target {
			return conflicts[i].Target < conflicts[j].Target
		}
		return strings.Join(conflicts[i].Addons, ",") < strings.Join(conflicts[j].Addons, ",")
	})
	return conflicts, nil
}

func scanInstalledAddon(addonsDir, folder string) (scannedAddon, bool) {
	dir := filepath.Join(addonsDir, folder)
	tocPath := findAddonTOC(dir, folder)
	if tocPath == "" {
		return scannedAddon{}, false
	}
	data, err := os.ReadFile(tocPath)
	if err != nil {
		return scannedAddon{}, false
	}
	a := scannedAddon{
		folder:         folder,
		slashCmds:      make(map[string]bool),
		setScripts:     make(map[string]bool),
		hookScripts:    make(map[string]bool),
		ebonholdWrites: make(map[string]bool),
	}
	var luaFiles []string
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "##") {
			key, val, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "##")), ":")
			if !ok {
				continue
			}
			key = strings.ToLower(strings.TrimSpace(key))
			val = strings.TrimSpace(val)
			switch key {
			case "savedvariables", "savedvariablespercharacter":
				a.savedVars = append(a.savedVars, splitCSVTokens(val)...)
			case "dependencies", "requireddeps":
				a.deps = append(a.deps, splitCSVTokens(val)...)
			case "x-ebonapi-legacy":
				a.legacyReplaces = append(a.legacyReplaces, splitCSVTokens(val)...)
			case "x-part-of":
				a.suite = strings.ToLower(val)
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		rel := strings.ReplaceAll(line, "\\", "/")
		if !strings.HasSuffix(strings.ToLower(rel), ".lua") || !validArchivePath(rel) || isEmbeddedLibPath(rel) {
			continue
		}
		luaFiles = append(luaFiles, rel)
	}

	scanned := 0
	for _, rel := range luaFiles {
		if scanned >= maxConflictLuaFiles {
			break
		}
		full := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxConflictLuaBytes {
			continue
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		scanned++
		code := stripLuaComments(string(raw))
		for _, match := range reSlashCmdAssign.FindAllStringSubmatch(code, -1) {
			a.slashCmds[strings.ToLower(match[1])] = true
		}
		for _, match := range reSharedSetScript.FindAllStringSubmatch(code, -1) {
			target := match[1] + ":" + match[3]
			if match[2] == "SetScript" {
				a.setScripts[target] = true
			} else {
				a.hookScripts[target] = true
			}
		}
		for _, match := range reEbonholdAssign.FindAllStringSubmatch(code, -1) {
			rhs := strings.TrimSpace(match[2])
			if rhs == "" || strings.HasPrefix(rhs, "=") {
				continue
			}
			a.ebonholdWrites[match[1]] = true
		}
	}
	return a, true
}

func findAddonTOC(dir, folder string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	want := strings.ToLower(folder + ".toc")
	first := ""
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		lower := strings.ToLower(entry.Name())
		if !strings.HasSuffix(lower, ".toc") {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		if lower == want {
			return full
		}
		if first == "" {
			first = full
		}
	}
	return first
}

func splitCSVTokens(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		clean := strings.TrimSpace(part)
		if clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

func isEmbeddedLibPath(rel string) bool {
	for _, seg := range strings.Split(strings.ToLower(rel), "/") {
		switch seg {
		case "lib", "libs", "libraries", "embeds":
			return true
		}
	}
	return false
}

func stripLuaComments(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	var quote byte
	escaped := false
	for i := 0; i < len(src); {
		c := src[i]
		if quote != 0 {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote || c == '\n' {
				quote = 0
			}
			i++
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			out.WriteByte(c)
			i++
			continue
		}
		if c == '-' && i+1 < len(src) && src[i+1] == '-' {
			// Check for long bracket block comment: --[=*[ ... ]=*]
			if i+2 < len(src) && src[i+2] == '[' {
				j := i + 3
				for j < len(src) && src[j] == '=' {
					j++
				}
				if j < len(src) && src[j] == '[' {
					closing := "]" + strings.Repeat("=", j-(i+3)) + "]"
					end := strings.Index(src[j+1:], closing)
					if end < 0 {
						break
					}
					i = j + 1 + end + len(closing)
					out.WriteByte(' ')
					continue
				}
			}
			// Single-line comment until newline.
			nl := strings.IndexByte(src[i:], '\n')
			if nl < 0 {
				break
			}
			i += nl
			continue
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}

func allSameSuite(addons []scannedAddon) bool {
	if len(addons) < 2 {
		return true
	}
	suiteOf := func(a scannedAddon) string {
		if a.suite != "" {
			return a.suite
		}
		return strings.ToLower(a.folder)
	}
	first := suiteOf(addons[0])
	for _, a := range addons[1:] {
		if suiteOf(a) != first {
			return false
		}
	}
	return true
}

func addonNames(addons []scannedAddon) []string {
	names := make([]string, 0, len(addons))
	for _, a := range addons {
		names = append(names, a.folder)
	}
	sort.Strings(names)
	return names
}

func sortedPair(a, b string) []string {
	if a <= b {
		return []string{a, b}
	}
	return []string{b, a}
}

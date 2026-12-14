package launcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// LiveClientCopy describes one configured live-realm client folder (such as
// Legacy or Fresh Realm) that can be consolidated into the single Production
// client.
type LiveClientCopy struct {
	Slug          string
	Name          string
	Root          string
	Exists        bool
	ValidClient   bool
	Launch        LaunchTarget
	Settings      GameSettings
	SizeBytes     int64
	SizeKnown     bool
	SizeError     string
	Characters    int
	HasAddons     bool
	HasSavedLogin bool
}

// LiveConsolidationPlan describes how existing live-realm profiles in
// Preferences should be unified into a single Production client.
type LiveConsolidationPlan struct {
	Copies       []LiveClientCopy
	ExtraSlugs   []string
	NeedsPrompt  bool
	AutoMigrate  bool
	AutoKeepSlug string
}

// ConsolidateOptions controls optional non-destructive steps performed before
// removing unkept live client copies.
type ConsolidateOptions struct {
	// CopyMissingCharacters copies WTF character profiles from removed live
	// copies into the kept folder when that account/realm/character folder does
	// not already exist in the kept folder.
	CopyMissingCharacters bool
}

// ConsolidateResult summarizes a completed live client consolidation.
type ConsolidateResult struct {
	Prefs            Preferences
	KeptSlug         string
	KeptName         string
	KeptRoot         string
	DeletedFolders   []string
	FreedBytes       int64
	CharactersCopied int
}

// LiveCopyDisplayName returns a concise label for a live-realm profile during
// consolidation (e.g. "Legacy", "Fresh Realm").
func LiveCopyDisplayName(prefs Preferences, slug string) string {
	switch slug {
	case "", DefaultGameSlug:
		return "Legacy"
	default:
		if info, ok := prefs.DiscoveredGameInfo(slug); ok {
			if IsKnownUnifiedLiveSlug(slug) || strings.EqualFold(info.Name, "Fresh I") {
				return "Fresh Realm"
			}
			if info.Name != "" {
				return info.Name
			}
		}
		if IsKnownUnifiedLiveSlug(slug) {
			return "Fresh Realm"
		}
		return slug
	}
}

func unifiedLiveExtraSlugs(prefs Preferences) []string {
	var slugs []string
	for slug := range prefs.ExtraProfiles {
		if prefs.IsUnifiedLiveSlug(slug) {
			slugs = append(slugs, slug)
		}
	}
	slices.Sort(slugs)
	return slugs
}

func inspectLiveCopyMetadata(prefs Preferences, slug, rawRoot string) LiveClientCopy {
	copyInfo := LiveClientCopy{
		Slug:     slug,
		Name:     LiveCopyDisplayName(prefs, slug),
		Launch:   prefs.LaunchTargetForProfile(slug),
		Settings: prefs.GameSettingsForProfile(slug),
	}
	trimmed := strings.TrimSpace(rawRoot)
	if trimmed == "" {
		return copyInfo
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		copyInfo.Root = trimmed
		return copyInfo
	}
	copyInfo.Root = filepath.Clean(abs)
	info, err := os.Lstat(copyInfo.Root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return copyInfo
	}
	copyInfo.Exists = true

	dataInfo, dataErr := os.Lstat(filepath.Join(copyInfo.Root, "Data"))
	wowInfo, wowErr := os.Lstat(filepath.Join(copyInfo.Root, "Wow.exe"))
	if dataErr == nil && dataInfo.IsDir() && dataInfo.Mode()&os.ModeSymlink == 0 &&
		wowErr == nil && wowInfo.Mode().IsRegular() && wowInfo.Mode()&os.ModeSymlink == 0 {
		copyInfo.ValidClient = true
	}

	if chars, err := DiscoverCharacterProfiles(copyInfo.Root); err == nil {
		copyInfo.Characters = len(chars)
	}
	if addonsDir, found, err := findCaseInsensitiveDir(copyInfo.Root, "Interface", "AddOns"); err == nil && found {
		if entries, err := os.ReadDir(addonsDir); err == nil {
			for _, entry := range entries {
				if !strings.HasPrefix(entry.Name(), ".") {
					copyInfo.HasAddons = true
					break
				}
			}
		}
	}
	copyInfo.HasSavedLogin = (&CredentialStore{Root: copyInfo.Root}).HasSavedSignIn()
	return copyInfo
}

// PlanLiveConsolidation inspects Preferences and the filesystem to determine
// whether the user has 2+ live client copies (requiring a prompt) or a single
// live copy that can be migrated silently into Production.
func PlanLiveConsolidation(prefs Preferences) LiveConsolidationPlan {
	extraSlugs := unifiedLiveExtraSlugs(prefs)
	if len(extraSlugs) == 0 {
		if prefs.IsUnifiedLiveSlug(prefs.GameSlug) {
			return LiveConsolidationPlan{
				AutoMigrate:  true,
				AutoKeepSlug: DefaultGameSlug,
			}
		}
		return LiveConsolidationPlan{}
	}

	plan := LiveConsolidationPlan{ExtraSlugs: extraSlugs}
	candidateSlugs := append([]string{DefaultGameSlug}, extraSlugs...)
	seenResolved := make(map[string]bool, len(candidateSlugs))
	var existing []LiveClientCopy

	for _, slug := range candidateSlugs {
		rawRoot := strings.TrimSpace(prefs.RootForProfile(slug))
		if rawRoot == "" {
			continue
		}
		item := inspectLiveCopyMetadata(prefs, slug, rawRoot)
		if item.Exists {
			resolved, err := resolvedRoot(item.Root)
			if err != nil {
				resolved = item.Root
			}
			if seenResolved[resolved] {
				continue
			}
			seenResolved[resolved] = true
			existing = append(existing, item)
		}
		plan.Copies = append(plan.Copies, item)
	}

	switch len(existing) {
	case 0:
		plan.AutoMigrate = true
		if strings.TrimSpace(prefs.ProductionRoot) != "" {
			plan.AutoKeepSlug = DefaultGameSlug
		} else {
			plan.AutoKeepSlug = extraSlugs[0]
			for _, slug := range extraSlugs {
				if strings.TrimSpace(prefs.RootForProfile(slug)) != "" {
					plan.AutoKeepSlug = slug
					break
				}
			}
		}
	case 1:
		plan.AutoMigrate = true
		plan.AutoKeepSlug = existing[0].Slug
		plan.Copies = existing
	default:
		plan.NeedsPrompt = true
		plan.Copies = existing
	}
	return plan
}

// PopulateLiveCopySizes calculates disk usage for each copy in copies without
// blocking startup or modifying the filesystem.
func PopulateLiveCopySizes(ctx context.Context, prefs Preferences, copies []LiveClientCopy) []LiveClientCopy {
	out := make([]LiveClientCopy, len(copies))
	for i, item := range copies {
		out[i] = item
		if !item.Exists || item.Root == "" {
			continue
		}
		protected := prefs.ProtectedRootsExcept(item.Slug)
		size, err := ClientFolderSize(ctx, item.Root, protected)
		if ctx.Err() != nil {
			return out
		}
		if err != nil {
			out[i].SizeError = err.Error()
			// Still report raw folder size for display when possible.
			if rawSize, rawErr := folderByteSize(ctx, item.Root); rawErr == nil {
				out[i].SizeBytes = rawSize
				out[i].SizeKnown = true
			}
			continue
		}
		out[i].SizeBytes = size
		out[i].SizeKnown = true
	}
	return out
}

// ApplyAutoLiveConsolidation silently migrates Preferences when at most one
// live client folder exists on disk (no files are deleted).
func ApplyAutoLiveConsolidation(prefs *Preferences) (promotedSlug string, changed bool) {
	plan := PlanLiveConsolidation(*prefs)
	if !plan.AutoMigrate {
		return "", false
	}
	sharedAuto := prefs.SharedAutoLogin()
	if plan.AutoKeepSlug != "" && plan.AutoKeepSlug != DefaultGameSlug {
		if cfg, ok := prefs.ExtraProfiles[plan.AutoKeepSlug]; ok {
			prefs.ProductionRoot = cfg.Root
			prefs.ProductionLaunch = cfg.Launch
			prefs.ProductionSettings = cfg.Settings
			if sharedAuto {
				prefs.SetAutoLogin(true)
			}
			if strings.TrimSpace(cfg.Root) != "" {
				_ = clearStaleLiveInstallMarker(cfg.Root, plan.AutoKeepSlug)
			}
			promotedSlug = plan.AutoKeepSlug
		}
	}
	for _, slug := range plan.ExtraSlugs {
		prefs.DeleteExtraProfile(slug)
	}
	if prefs.IsUnifiedLiveSlug(prefs.GameSlug) {
		prefs.GameSlug = DefaultGameSlug
	}
	return promotedSlug, true
}

// ConsolidateLiveClients keeps keepSlug as the single Production client,
// optionally copies missing WTF character profiles from the removed live
// copies into the kept client, permanently deletes the unkept live client
// folders, and returns the updated Preferences.
func ConsolidateLiveClients(ctx context.Context, prefs Preferences, keepSlug string, opts ConsolidateOptions) (ConsolidateResult, error) {
	plan := PlanLiveConsolidation(prefs)
	if len(plan.Copies) == 0 {
		return ConsolidateResult{}, errors.New("no duplicate live game folders found to consolidate")
	}

	var keepCopy *LiveClientCopy
	for i := range plan.Copies {
		if plan.Copies[i].Slug == keepSlug {
			keepCopy = &plan.Copies[i]
			break
		}
	}
	if keepCopy == nil {
		return ConsolidateResult{}, fmt.Errorf("selected copy %q is not available", keepSlug)
	}
	if !keepCopy.Exists || strings.TrimSpace(keepCopy.Root) == "" {
		return ConsolidateResult{}, errors.New("selected game folder does not exist")
	}
	keepResolved, err := resolvedRoot(keepCopy.Root)
	if err != nil {
		return ConsolidateResult{}, fmt.Errorf("resolve kept game folder: %w", err)
	}

	// Build protected roots: never allow deleting the kept copy, PTR, or any
	// unrelated non-unified profile folder.
	exclude := append([]string{DefaultGameSlug}, plan.ExtraSlugs...)
	protected := append([]string{keepCopy.Root}, prefs.ProtectedRootsExcept(exclude...)...)

	var toRemove []LiveClientCopy
	for _, item := range plan.Copies {
		if item.Slug == keepSlug || !item.Exists || strings.TrimSpace(item.Root) == "" {
			continue
		}
		itemResolved, err := resolvedRoot(item.Root)
		if err == nil && itemResolved == keepResolved {
			continue
		}
		toRemove = append(toRemove, item)
	}

	result := ConsolidateResult{
		KeptSlug: keepCopy.Slug,
		KeptName: keepCopy.Name,
		KeptRoot: keepCopy.Root,
	}

	// Copy missing character profiles before removing anything on disk.
	if opts.CopyMissingCharacters {
		for _, rem := range toRemove {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			chars, err := DiscoverCharacterProfiles(rem.Root)
			if err != nil {
				return result, fmt.Errorf("inspect character profiles in %s: %w", rem.Name, err)
			}
			for _, cp := range chars {
				if err := ctx.Err(); err != nil {
					return result, err
				}
				destChar := filepath.Join(keepCopy.Root, "WTF", "Account", cp.Account, cp.Realm, cp.Character)
				if _, statErr := os.Lstat(destChar); statErr == nil {
					continue
				} else if !errors.Is(statErr, os.ErrNotExist) {
					return result, statErr
				}
				copyCP := cp
				syncRes, err := SyncProfileData(ctx, rem.Root, keepCopy.Root, ProfileSyncOptions{
					CopyCharacters:  true,
					SourceCharacter: &copyCP,
				})
				if err != nil {
					return result, fmt.Errorf("copy character %s from %s: %w", cp.Label(), rem.Name, err)
				}
				result.CharactersCopied += syncRes.CharactersCopied
			}
		}
	}

	// Delete each unkept live folder using DeleteClientFolder's safety guards.
	for _, rem := range toRemove {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if _, statErr := os.Lstat(rem.Root); errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		freed, err := DeleteClientFolder(ctx, rem.Root, protected)
		if err != nil {
			return result, fmt.Errorf("remove %s folder: %w", rem.Name, err)
		}
		result.FreedBytes += freed
		result.DeletedFolders = append(result.DeletedFolders, rem.Root)
	}

	next := prefs
	sharedAuto := next.SharedAutoLogin()
	if keepSlug != DefaultGameSlug {
		if cfg, ok := next.ExtraProfiles[keepSlug]; ok {
			next.ProductionRoot = cfg.Root
			next.ProductionLaunch = cfg.Launch
			next.ProductionSettings = cfg.Settings
		}
		_ = clearStaleLiveInstallMarker(keepCopy.Root, keepSlug)
	}
	for _, slug := range plan.ExtraSlugs {
		next.DeleteExtraProfile(slug)
	}
	if sharedAuto {
		next.SetAutoLogin(true)
	}
	if next.IsUnifiedLiveSlug(next.GameSlug) {
		next.GameSlug = DefaultGameSlug
	}
	if err := next.ValidateRoots(); err != nil {
		return result, err
	}
	result.Prefs = next
	return result, nil
}

func clearStaleLiveInstallMarker(root, expectedSlug string) error {
	install, err := openInstallation(root)
	if err != nil {
		return err
	}
	defer install.Close()
	pending, err := pendingInstallSlugIn(install)
	if err != nil || pending == "" || pending != expectedSlug {
		return err
	}
	if err := install.Remove(ptrInstallMarker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

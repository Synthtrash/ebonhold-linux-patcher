package launcher

import (
	"archive/zip"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const AddonSourceLocal = "local"

var (
	reWoWColorStart = regexp.MustCompile(`\|[cC][0-9a-fA-F]{8}`)
	reWoWColorEnd   = regexp.MustCompile(`\|[rR]`)
)

type tocMeta struct {
	title   string
	author  string
	version string
	notes   string
}

func stripWoWColorCodes(s string) string {
	s = reWoWColorStart.ReplaceAllString(s, "")
	s = reWoWColorEnd.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func readAddonTOCMeta(addonsDir, folder string) tocMeta {
	tocPath := findAddonTOC(filepath.Join(addonsDir, folder), folder)
	if tocPath == "" {
		return tocMeta{}
	}
	data, err := os.ReadFile(tocPath)
	if err != nil {
		return tocMeta{}
	}
	var meta tocMeta
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "##") {
			continue
		}
		key, val, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "##")), ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = stripWoWColorCodes(val)
		switch key {
		case "title":
			if meta.title == "" {
				meta.title = val
			}
		case "author":
			if meta.author == "" {
				meta.author = val
			}
		case "version":
			if meta.version == "" {
				meta.version = val
			}
		case "notes":
			if meta.notes == "" {
				meta.notes = val
			}
		}
	}
	return meta
}

func makeImportedSlug(base string) string {
	var b strings.Builder
	b.WriteString("import-")
	for _, r := range strings.ToLower(strings.TrimSpace(base)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || out == "import" {
		out = fmt.Sprintf("import-%d", time.Now().Unix())
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// ImportLocalZip validates and unpacks a local .zip archive into Interface/AddOns,
// tracking it under the Untracked category so it can be cleanly removed later.
func (m *AddonManager) ImportLocalZip(zipPath string) ([]string, error) {
	if strings.TrimSpace(zipPath) == "" {
		return nil, errors.New("choose a .zip archive to import")
	}
	info, err := os.Lstat(zipPath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("archive must be a regular, non-symlink .zip file")
	}
	if info.Size() > maxGitHubAddonZipBytes {
		return nil, errors.New("add-on archive exceeds size limit")
	}

	addonsDir, unlock, err := m.locked()
	if err != nil {
		return nil, err
	}
	defer unlock()

	state, err := m.loadState()
	if err != nil {
		return nil, err
	}

	archive, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("could not open zip archive: %w", err)
	}
	stage, err := os.MkdirTemp(addonsDir, ".ebonhold-addon-stage.")
	if err != nil {
		archive.Close()
		return nil, err
	}
	defer os.RemoveAll(stage)

	folders, extractErr := extractGitHubZip(archive, stage, GitHubAddonEntry{})
	archiveErr := archive.Close()
	if extractErr != nil {
		return nil, extractErr
	}
	if archiveErr != nil {
		return nil, archiveErr
	}

	primaryFolder := folders[0]
	slug := makeImportedSlug(primaryFolder)
	for _, folder := range folders {
		if !safeFolder(folder) {
			return nil, errors.New("unsafe addon folder")
		}
		target := filepath.Join(addonsDir, folder)
		destInfo, statErr := os.Lstat(target)
		if statErr == nil && (destInfo.Mode()&os.ModeSymlink != 0 || !destInfo.IsDir()) {
			return nil, errors.New("unsafe addon destination")
		}
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return nil, statErr
		}
		if sharedFolderExcludingAll(state, 0, "", slug, folder) {
			return nil, fmt.Errorf("folder %s is already managed by another add-on", folder)
		}
	}

	old := state.ImportedAddons[slug]
	replace := make([]string, 0, len(folders)+len(old.Folders))
	for _, folder := range folders {
		replace = appendUnique(replace, folder)
	}
	for _, folder := range old.Folders {
		if !safeFolder(folder) {
			return nil, errors.New("unsafe addon state folder")
		}
		if !containsFolder(folders, folder) && !sharedFolderExcludingAll(state, 0, "", slug, folder) {
			replace = appendUnique(replace, folder)
		}
	}

	backup, err := os.MkdirTemp(addonsDir, ".ebonhold-addon-backup.")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(backup)

	var moved, installed []string
	rollback := func() {
		for _, folder := range installed {
			_ = os.RemoveAll(filepath.Join(addonsDir, folder))
		}
		for i := len(moved) - 1; i >= 0; i-- {
			folder := moved[i]
			_ = os.Rename(filepath.Join(backup, folder), filepath.Join(addonsDir, folder))
		}
	}
	for _, folder := range replace {
		target := filepath.Join(addonsDir, folder)
		if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			rollback()
			return nil, err
		}
		if err := os.Rename(target, filepath.Join(backup, folder)); err != nil {
			rollback()
			return nil, err
		}
		moved = append(moved, folder)
	}
	for _, folder := range folders {
		if err := os.Rename(filepath.Join(stage, folder), filepath.Join(addonsDir, folder)); err != nil {
			rollback()
			return nil, err
		}
		installed = append(installed, folder)
	}

	meta := readAddonTOCMeta(addonsDir, primaryFolder)
	displayName := meta.title
	if displayName == "" {
		displayName = primaryFolder
	}
	candidate := cloneAddonState(state)
	candidate.ImportedAddons[slug] = importedAddonRecord{
		Name:       displayName,
		SourceFile: filepath.Base(zipPath),
		ImportedAt: time.Now().UTC().Format(time.RFC3339),
		Folders:    folders,
	}
	if err := m.saveState(candidate); err != nil {
		rollback()
		return nil, err
	}
	return folders, nil
}

// RemoveImported moves imported untracked add-on folders into .ebonhold-removed-addons.
func (m *AddonManager) RemoveImported(slugs []string) ([]string, error) {
	if len(slugs) == 0 {
		return nil, errors.New("no imported addon IDs provided")
	}
	addonsDir, unlock, err := m.locked()
	if err != nil {
		return nil, err
	}
	defer unlock()

	state, err := m.loadState()
	if err != nil {
		return nil, err
	}
	backupRoot, err := m.removedAddonBackupRoot()
	if err != nil {
		return nil, err
	}

	var messages []string
	seen := make(map[string]bool, len(slugs))
	for _, raw := range slugs {
		slug := strings.ToLower(strings.TrimSpace(raw))
		if seen[slug] {
			continue
		}
		seen[slug] = true
		record, ok := state.ImportedAddons[slug]
		if !ok {
			return messages, fmt.Errorf("imported addon %q is not installed via the launcher", raw)
		}
		if !safeFolder(slug) {
			return messages, errors.New("unsafe addon name in state")
		}
		for _, folder := range record.Folders {
			if !safeFolder(folder) {
				return messages, errors.New("unsafe addon state folder")
			}
		}

		restoreDir, moved, err := m.moveImportedAddonToBackup(addonsDir, backupRoot, state, slug, record, &messages)
		if err != nil {
			return messages, err
		}
		candidate := cloneAddonState(state)
		delete(candidate.ImportedAddons, slug)
		if err := m.saveState(candidate); err != nil {
			for i := len(moved) - 1; i >= 0; i-- {
				_ = os.Rename(filepath.Join(restoreDir, moved[i]), filepath.Join(addonsDir, moved[i]))
			}
			_ = os.Remove(restoreDir)
			return messages, err
		}
		state = candidate
		if restoreDir != "" {
			messages = append(messages, "Restore location: "+restoreDir)
		}
	}
	return messages, nil
}

func (m *AddonManager) moveImportedAddonToBackup(addonsDir, backupRoot string, state addonState, slug string, record importedAddonRecord, messages *[]string) (string, []string, error) {
	var restoreDir string
	var moved []string
	rollback := func() {
		for i := len(moved) - 1; i >= 0; i-- {
			folder := moved[i]
			_ = os.Rename(filepath.Join(restoreDir, folder), filepath.Join(addonsDir, folder))
		}
		if restoreDir != "" {
			_ = os.Remove(restoreDir)
		}
	}

	for _, folder := range record.Folders {
		if sharedFolderExcludingAll(state, 0, "", slug, folder) {
			*messages = append(*messages, folder+" is shared; left in place")
			continue
		}
		source := filepath.Join(addonsDir, folder)
		info, err := os.Lstat(source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			rollback()
			return "", nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			rollback()
			return "", nil, errors.New("unsafe addon folder")
		}
		if restoreDir == "" {
			restoreDir, err = createAddonRestoreDir(backupRoot, slug)
			if err != nil {
				rollback()
				return "", nil, err
			}
		}
		if err := os.Rename(source, filepath.Join(restoreDir, folder)); err != nil {
			rollback()
			return "", nil, err
		}
		moved = append(moved, folder)
		*messages = append(*messages, fmt.Sprintf("Moved %s to %s", folder, restoreDir))
	}
	return restoreDir, moved, nil
}

// UntrackedAddons returns imported .zip add-ons plus any local folders inside
// Interface/AddOns that are not accounted for by tracked official or GitHub add-ons.
func (m *AddonManager) UntrackedAddons(trackedNames ...string) ([]AddonStatus, error) {
	addonsDir, err := m.addonsDir(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	state, err := m.loadState()
	if err != nil {
		return nil, err
	}

	ownedLower := make(map[string]bool)
	for _, record := range state.Addons {
		for _, folder := range record.Folders {
			ownedLower[strings.ToLower(folder)] = true
		}
	}
	for _, record := range state.GitHubAddons {
		for _, folder := range record.Folders {
			ownedLower[strings.ToLower(folder)] = true
		}
	}
	for _, name := range trackedNames {
		if clean := strings.ToLower(strings.TrimSpace(name)); clean != "" {
			ownedLower[clean] = true
		}
	}

	var out []AddonStatus
	for slug, record := range state.ImportedAddons {
		for _, folder := range record.Folders {
			ownedLower[strings.ToLower(folder)] = true
		}
		var meta tocMeta
		if len(record.Folders) > 0 {
			meta = readAddonTOCMeta(addonsDir, record.Folders[0])
		}
		desc := meta.notes
		if desc == "" && record.SourceFile != "" {
			desc = fmt.Sprintf("Imported from %s (%s).", record.SourceFile, strings.Join(record.Folders, ", "))
		}
		stateLabel := "IMPORTED"
		detail := ""
		if !m.managedAddonComplete(addonsDir, addonRecord{Name: record.Name, UpdatedAt: record.ImportedAt, Folders: record.Folders}) {
			stateLabel = "MISSING FILES"
			detail = "folder removed outside launcher"
		}
		out = append(out, AddonStatus{
			Addon: Addon{
				Source:      AddonSourceLocal,
				Slug:        slug,
				Name:        record.Name,
				Author:      meta.author,
				Version:     meta.version,
				Description: desc,
				UpdatedAt:   record.ImportedAt,
				Folders:     append([]string(nil), record.Folders...),
			},
			State:  stateLabel,
			Detail: detail,
		})
	}

	entries, err := os.ReadDir(addonsDir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		folder := entry.Name()
		if strings.HasPrefix(folder, ".") || !safeFolder(folder) {
			continue
		}
		lower := strings.ToLower(folder)
		if strings.HasPrefix(lower, "blizzard_") || lower == "projectebonhold" || ownedLower[lower] {
			continue
		}
		info, statErr := os.Lstat(filepath.Join(addonsDir, folder))
		if statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		meta := readAddonTOCMeta(addonsDir, folder)
		name := meta.title
		if name == "" {
			name = folder
		}
		desc := meta.notes
		if desc == "" {
			desc = fmt.Sprintf("Local folder %s in Interface/AddOns (not tracked for automatic updates).", folder)
		}
		out = append(out, AddonStatus{
			Addon: Addon{
				Source:      AddonSourceLocal,
				Slug:        "local-" + lower,
				Name:        name,
				Author:      meta.author,
				Version:     meta.version,
				Description: desc,
				Folders:     []string{folder},
			},
			State: "UNTRACKED",
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Addon.Name) < strings.ToLower(out[j].Addon.Name)
	})
	return out, nil
}

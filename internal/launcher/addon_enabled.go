package launcher

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// AddonCharacter identifies a character profile directory under WTF/Account/<Account>/<Realm>/<Name>.
type AddonCharacter struct {
	Account string `json:"account"`
	Realm   string `json:"realm"`
	Name    string `json:"name"`
	Dir     string `json:"dir"`
}

func (c AddonCharacter) Key() string {
	return c.Account + "/" + c.Realm + "/" + c.Name
}

func (c AddonCharacter) Label() string {
	if c.Realm != "" {
		return c.Name + " · " + c.Realm
	}
	return c.Name
}

// AddonEnableState describes whether an addon's folders are enabled in AddOns.txt.
type AddonEnableState string

const (
	AddonEnabled  AddonEnableState = "enabled"
	AddonDisabled AddonEnableState = "disabled"
	AddonMixed    AddonEnableState = "mixed"
)

// CharacterCopyOptions selects which per-character WoW settings to copy to target alts.
type CharacterCopyOptions struct {
	AddOnsList     bool // AddOns.txt
	SavedVariables bool // SavedVariables/*.lua
	MacrosAndBinds bool // macros-cache.txt, bindings-cache.wtf
	ChatAndLayout  bool // chat-cache.txt, layout-local.txt, config-cache.wtf
}

// ListAddonCharacters discovers WoW 3.3.5a character folders under WTF/Account.
func (m *AddonManager) ListAddonCharacters() ([]AddonCharacter, error) {
	accountRoot := filepath.Join(m.root, "WTF", "Account")
	info, err := os.Lstat(accountRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("unsafe WTF/Account directory")
	}

	accounts, err := os.ReadDir(accountRoot)
	if err != nil {
		return nil, err
	}
	var out []AddonCharacter
	for _, acc := range accounts {
		accName := acc.Name()
		if strings.HasPrefix(accName, ".") || !safeFolder(accName) {
			continue
		}
		accPath := filepath.Join(accountRoot, accName)
		if !isRealDir(accPath) {
			continue
		}
		realms, err := os.ReadDir(accPath)
		if err != nil {
			continue
		}
		for _, realm := range realms {
			realmName := realm.Name()
			if strings.HasPrefix(realmName, ".") || strings.EqualFold(realmName, "SavedVariables") || !safeFolder(realmName) {
				continue
			}
			realmPath := filepath.Join(accPath, realmName)
			if !isRealDir(realmPath) {
				continue
			}
			chars, err := os.ReadDir(realmPath)
			if err != nil {
				continue
			}
			for _, ch := range chars {
				charName := ch.Name()
				if strings.HasPrefix(charName, ".") || strings.EqualFold(charName, "SavedVariables") || !safeFolder(charName) {
					continue
				}
				charPath := filepath.Join(realmPath, charName)
				if !isRealDir(charPath) {
					continue
				}
				out = append(out, AddonCharacter{
					Account: accName,
					Realm:   realmName,
					Name:    charName,
					Dir:     charPath,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !strings.EqualFold(out[i].Name, out[j].Name) {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		if !strings.EqualFold(out[i].Realm, out[j].Realm) {
			return strings.ToLower(out[i].Realm) < strings.ToLower(out[j].Realm)
		}
		return strings.ToLower(out[i].Account) < strings.ToLower(out[j].Account)
	})
	return out, nil
}

func isRealDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

// parseAddOnsTxt reads FolderName: enabled|disabled entries.
// Unlisted folders default to enabled in WoW 3.3.5a.
func parseAddOnsTxt(path string) (map[string]bool, error) {
	result := make(map[string]bool)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxGameConfig {
		return nil, errors.New("unsafe AddOns.txt file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		name, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		folder := strings.TrimSpace(name)
		state := strings.ToLower(strings.TrimSpace(val))
		if folder == "" {
			continue
		}
		switch state {
		case "enabled":
			result[strings.ToLower(folder)] = true
		case "disabled":
			result[strings.ToLower(folder)] = false
		}
	}
	return result, nil
}

// AddonStates returns the enable state per lowercased folder name for either a single
// character key (Account/Realm/Name) or across all characters when characterKey == "".
func (m *AddonManager) AddonStates(characterKey string, folders []string) (map[string]AddonEnableState, error) {
	chars, err := m.ListAddonCharacters()
	if err != nil {
		return nil, err
	}
	selected := filterCharacters(chars, characterKey)
	out := make(map[string]AddonEnableState, len(folders))
	if len(selected) == 0 {
		for _, f := range folders {
			out[strings.ToLower(f)] = AddonEnabled
		}
		return out, nil
	}

	maps := make([]map[string]bool, 0, len(selected))
	for _, ch := range selected {
		st, err := parseAddOnsTxt(filepath.Join(ch.Dir, "AddOns.txt"))
		if err != nil {
			continue
		}
		maps = append(maps, st)
	}
	for _, folder := range folders {
		lower := strings.ToLower(folder)
		var sawEnabled, sawDisabled bool
		for _, st := range maps {
			enabled, ok := st[lower]
			if !ok || enabled {
				sawEnabled = true
			} else {
				sawDisabled = true
			}
		}
		switch {
		case sawEnabled && sawDisabled:
			out[lower] = AddonMixed
		case sawDisabled:
			out[lower] = AddonDisabled
		default:
			out[lower] = AddonEnabled
		}
	}
	return out, nil
}

// DisabledFolders returns the folders that are currently disabled for characterKey
// (or disabled across all characters when characterKey == "").
func (m *AddonManager) DisabledFolders(characterKey string) ([]string, error) {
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
	var folders []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, ".") && safeFolder(name) && isRealDir(filepath.Join(addonsDir, name)) {
			folders = append(folders, name)
		}
	}
	states, err := m.AddonStates(characterKey, folders)
	if err != nil {
		return nil, err
	}
	var disabled []string
	for _, f := range folders {
		if states[strings.ToLower(f)] == AddonDisabled {
			disabled = append(disabled, f)
		}
	}
	return disabled, nil
}

// SetAddonsEnabled updates AddOns.txt for the selected character (or all characters
// when characterKey == "") to enable or disable the given addon folders.
func (m *AddonManager) SetAddonsEnabled(characterKey string, folders []string, enabled bool) (int, error) {
	cleanFolders := make([]string, 0, len(folders))
	for _, f := range folders {
		f = strings.TrimSpace(f)
		if !safeFolder(f) {
			return 0, fmt.Errorf("unsafe addon folder %q", f)
		}
		cleanFolders = appendUnique(cleanFolders, f)
	}
	if len(cleanFolders) == 0 {
		return 0, errors.New("no add-on folders provided")
	}

	chars, err := m.ListAddonCharacters()
	if err != nil {
		return 0, err
	}
	targets := filterCharacters(chars, characterKey)
	if len(targets) == 0 {
		return 0, errors.New("no WoW character folders found in WTF/Account yet; log in once first")
	}

	updated := 0
	for _, ch := range targets {
		if err := updateAddOnsTxtFile(filepath.Join(ch.Dir, "AddOns.txt"), cleanFolders, enabled); err != nil {
			return updated, fmt.Errorf("%s: %w", ch.Label(), err)
		}
		updated++
	}
	return updated, nil
}

func filterCharacters(chars []AddonCharacter, key string) []AddonCharacter {
	if strings.TrimSpace(key) == "" {
		return chars
	}
	for _, ch := range chars {
		if ch.Key() == key {
			return []AddonCharacter{ch}
		}
	}
	return nil
}

func updateAddOnsTxtFile(path string, folders []string, enabled bool) error {
	var old []byte
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxGameConfig {
			return errors.New("unsafe AddOns.txt file")
		}
		old, err = os.ReadFile(path)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	eol := "\r\n"
	if len(old) > 0 && bytes.IndexByte(old, '\n') >= 0 && !bytes.Contains(old, []byte("\r\n")) {
		eol = "\n"
	}
	stateWord := "disabled"
	if enabled {
		stateWord = "enabled"
	}

	wantIndex := make(map[string]int, len(folders))
	for i, f := range folders {
		wantIndex[strings.ToLower(f)] = i
	}
	written := make([]bool, len(folders))

	var out bytes.Buffer
	if len(old) > 0 {
		body := bytes.TrimPrefix(old, []byte("\xef\xbb\xbf"))
		if len(body) != len(old) {
			out.Write([]byte("\xef\xbb\xbf"))
		}
		lines := strings.Split(string(body), "\n")
		for idx, rawLine := range lines {
			trimmed := strings.TrimRight(rawLine, "\r")
			if idx == len(lines)-1 && trimmed == "" {
				continue
			}
			name, _, ok := strings.Cut(trimmed, ":")
			if ok {
				if pos, match := wantIndex[strings.ToLower(strings.TrimSpace(name))]; match {
					if !written[pos] {
						out.WriteString(strings.TrimSpace(name))
						out.WriteString(": ")
						out.WriteString(stateWord)
						out.WriteString(eol)
						written[pos] = true
					}
					continue
				}
			}
			out.WriteString(trimmed)
			out.WriteString(eol)
		}
	}
	for i, f := range folders {
		if written[i] {
			continue
		}
		out.WriteString(f)
		out.WriteString(": ")
		out.WriteString(stateWord)
		out.WriteString(eol)
	}

	if bytes.Equal(old, out.Bytes()) {
		return nil
	}
	return writeAtomicTextFile(path, out.Bytes(), 0644)
}

// CopyCharacterSettings copies selected per-character settings from sourceKey to
// each character in targetKeys, backing up overwritten target files first.
func (m *AddonManager) CopyCharacterSettings(sourceKey string, targetKeys []string, opts CharacterCopyOptions) (int, error) {
	if !opts.AddOnsList && !opts.SavedVariables && !opts.MacrosAndBinds && !opts.ChatAndLayout {
		return 0, errors.New("select at least one setting type to copy")
	}
	chars, err := m.ListAddonCharacters()
	if err != nil {
		return 0, err
	}
	byKey := make(map[string]AddonCharacter, len(chars))
	for _, ch := range chars {
		byKey[ch.Key()] = ch
	}
	src, ok := byKey[sourceKey]
	if !ok {
		return 0, errors.New("choose a valid source character")
	}
	var targets []AddonCharacter
	seen := make(map[string]bool, len(targetKeys))
	for _, key := range targetKeys {
		if key == sourceKey || seen[key] {
			continue
		}
		ch, exists := byKey[key]
		if !exists {
			return 0, fmt.Errorf("unknown target character %q", key)
		}
		seen[key] = true
		targets = append(targets, ch)
	}
	if len(targets) == 0 {
		return 0, errors.New("select at least one target character")
	}

	var singleFiles []string
	if opts.AddOnsList {
		singleFiles = append(singleFiles, "AddOns.txt")
	}
	if opts.MacrosAndBinds {
		singleFiles = append(singleFiles, "macros-cache.txt", "bindings-cache.wtf")
	}
	if opts.ChatAndLayout {
		singleFiles = append(singleFiles, "chat-cache.txt", "layout-local.txt", "config-cache.wtf")
	}

	stamp := time.Now().Format("20060102-150405")
	copiedChars := 0
	for _, dst := range targets {
		backupDir := filepath.Join(dst.Dir, ".ebonhold-char-backup-"+stamp)
		backupCreated := false
		ensureBackup := func() error {
			if backupCreated {
				return nil
			}
			if err := os.MkdirAll(backupDir, 0700); err != nil {
				return err
			}
			backupCreated = true
			return nil
		}

		for _, name := range singleFiles {
			srcPath := filepath.Join(src.Dir, name)
			info, err := os.Lstat(srcPath)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			dstPath := filepath.Join(dst.Dir, name)
			if existing, err := os.Lstat(dstPath); err == nil && existing.Mode().IsRegular() && existing.Mode()&os.ModeSymlink == 0 {
				if err := ensureBackup(); err != nil {
					return copiedChars, err
				}
				if err := copyRegularFile(dstPath, filepath.Join(backupDir, name)); err != nil {
					return copiedChars, err
				}
			}
			if err := copyRegularFile(srcPath, dstPath); err != nil {
				return copiedChars, err
			}
		}

		if opts.SavedVariables {
			srcSV := filepath.Join(src.Dir, "SavedVariables")
			if isRealDir(srcSV) {
				entries, err := os.ReadDir(srcSV)
				if err != nil {
					return copiedChars, err
				}
				dstSV := filepath.Join(dst.Dir, "SavedVariables")
				if err := os.MkdirAll(dstSV, 0755); err != nil {
					return copiedChars, err
				}
				for _, entry := range entries {
					name := entry.Name()
					if !safeFolder(name) || (!strings.HasSuffix(strings.ToLower(name), ".lua") && !strings.HasSuffix(strings.ToLower(name), ".lua.bak")) {
						continue
					}
					srcFile := filepath.Join(srcSV, name)
					info, err := os.Lstat(srcFile)
					if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
						continue
					}
					dstFile := filepath.Join(dstSV, name)
					if existing, err := os.Lstat(dstFile); err == nil && existing.Mode().IsRegular() && existing.Mode()&os.ModeSymlink == 0 {
						if err := ensureBackup(); err != nil {
							return copiedChars, err
						}
						if err := os.MkdirAll(filepath.Join(backupDir, "SavedVariables"), 0700); err != nil {
							return copiedChars, err
						}
						if err := copyRegularFile(dstFile, filepath.Join(backupDir, "SavedVariables", name)); err != nil {
							return copiedChars, err
						}
					}
					if err := copyRegularFile(srcFile, dstFile); err != nil {
						return copiedChars, err
					}
				}
			}
		}
		copiedChars++
	}
	return copiedChars, nil
}

func copyRegularFile(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	data, err := io.ReadAll(io.LimitReader(src, 32<<20))
	if err != nil {
		return err
	}
	return writeAtomicTextFile(dstPath, data, 0644)
}

func writeAtomicTextFile(path string, data []byte, perm os.FileMode) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("unsafe target file %q", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ebonhold-wtf.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

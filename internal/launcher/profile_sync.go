package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// CharacterProfile identifies a WoW character settings folder under
// WTF/Account/<Account>/<Realm>/<Character>.
type CharacterProfile struct {
	Account   string
	Realm     string
	Character string
}

// Label returns a human-readable label for UI selectors.
func (c CharacterProfile) Label() string {
	if c.Realm != "" && c.Account != "" {
		return fmt.Sprintf("%s · %s (%s)", c.Character, c.Realm, c.Account)
	}
	if c.Realm != "" {
		return fmt.Sprintf("%s · %s", c.Character, c.Realm)
	}
	return c.Character
}

// ProfileSyncOptions controls what is copied between client folders (or between
// character profiles inside the same client folder).
type ProfileSyncOptions struct {
	CopyAddons      bool
	CopyConfig      bool
	CopyAccountWTF  bool
	CopyCharacters  bool
	SourceCharacter *CharacterProfile
	TargetRealm     string
	TargetCharacter string
}

// ProfileSyncResult summarizes what SyncProfileData copied.
type ProfileSyncResult struct {
	AddonsCopied     bool
	ConfigCopied     bool
	AccountsCopied   int
	CharactersCopied int
	FilesCopied      int
}

func validWTFPathSegment(name string) bool {
	if name == "" || len(name) > 128 || name == "." || name == ".." {
		return false
	}
	if !utf8.ValidString(name) || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	return true
}

// DiscoverCharacterProfiles lists WoW character profile folders found under
// root/WTF/Account/<Account>/<Realm>/<Character>.
func DiscoverCharacterProfiles(root string) ([]CharacterProfile, error) {
	if strings.TrimSpace(root) == "" {
		return nil, nil
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	accountRoot := filepath.Join(absRoot, "WTF", "Account")
	info, err := os.Lstat(accountRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("WTF/Account directory is unsafe")
	}

	accounts, err := os.ReadDir(accountRoot)
	if err != nil {
		return nil, err
	}
	var profiles []CharacterProfile
	for _, accEntry := range accounts {
		accName := accEntry.Name()
		if !validWTFPathSegment(accName) {
			continue
		}
		accPath := filepath.Join(accountRoot, accName)
		accInfo, err := os.Lstat(accPath)
		if err != nil || !accInfo.IsDir() || accInfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		realms, err := os.ReadDir(accPath)
		if err != nil {
			continue
		}
		for _, realmEntry := range realms {
			realmName := realmEntry.Name()
			if !validWTFPathSegment(realmName) || strings.EqualFold(realmName, "SavedVariables") {
				continue
			}
			realmPath := filepath.Join(accPath, realmName)
			realmInfo, err := os.Lstat(realmPath)
			if err != nil || !realmInfo.IsDir() || realmInfo.Mode()&os.ModeSymlink != 0 {
				continue
			}
			chars, err := os.ReadDir(realmPath)
			if err != nil {
				continue
			}
			for _, charEntry := range chars {
				charName := charEntry.Name()
				if !validWTFPathSegment(charName) || strings.EqualFold(charName, "SavedVariables") {
					continue
				}
				charPath := filepath.Join(realmPath, charName)
				charInfo, err := os.Lstat(charPath)
				if err != nil || !charInfo.IsDir() || charInfo.Mode()&os.ModeSymlink != 0 {
					continue
				}
				profiles = append(profiles, CharacterProfile{
					Account:   accName,
					Realm:     realmName,
					Character: charName,
				})
			}
		}
	}
	slices.SortFunc(profiles, func(a, b CharacterProfile) int {
		if c := strings.Compare(strings.ToLower(a.Character), strings.ToLower(b.Character)); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.Realm), strings.ToLower(b.Realm)); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.Account), strings.ToLower(b.Account))
	})
	return profiles, nil
}

// SyncProfileData copies selected add-ons, WTF/Config.wtf, account-level WTF
// settings, and character profiles from source into destination.
//
// Private launcher credentials and caches are never copied, symlinks are
// rejected, and every destination file is replaced atomically. When source and
// destination are the same client folder, only copying a specific
// SourceCharacter to a different target realm or character name is allowed.
func SyncProfileData(ctx context.Context, source, destination string, opts ProfileSyncOptions) (ProfileSyncResult, error) {
	if !opts.CopyAddons && !opts.CopyConfig && !opts.CopyAccountWTF && !opts.CopyCharacters {
		return ProfileSyncResult{}, errors.New("select at least one item to copy")
	}
	src, err := filepath.Abs(strings.TrimSpace(source))
	if err != nil {
		return ProfileSyncResult{}, err
	}
	dst, err := filepath.Abs(strings.TrimSpace(destination))
	if err != nil {
		return ProfileSyncResult{}, err
	}
	src, dst = filepath.Clean(src), filepath.Clean(dst)
	if err := checkClientRoot(src); err != nil {
		return ProfileSyncResult{}, fmt.Errorf("invalid source client: %w", err)
	}
	if err := checkClientRoot(dst); err != nil {
		return ProfileSyncResult{}, fmt.Errorf("invalid destination client: %w", err)
	}
	sameClient := src == dst
	if !sameClient && (inside(src, dst) || inside(dst, src)) {
		return ProfileSyncResult{}, errors.New("source and destination folders cannot overlap")
	}

	targetRealm := strings.TrimSpace(opts.TargetRealm)
	if targetRealm != "" && !validWTFPathSegment(targetRealm) {
		return ProfileSyncResult{}, errors.New("target realm name contains invalid path characters")
	}
	targetChar := strings.TrimSpace(opts.TargetCharacter)
	if targetChar != "" {
		if opts.SourceCharacter == nil {
			return ProfileSyncResult{}, errors.New("choose a specific source character to copy to a new character name")
		}
		if !validWTFPathSegment(targetChar) {
			return ProfileSyncResult{}, errors.New("target character name contains invalid path characters")
		}
	}
	if sameClient {
		if opts.CopyAddons || opts.CopyConfig || opts.CopyAccountWTF || !opts.CopyCharacters || opts.SourceCharacter == nil {
			return ProfileSyncResult{}, errors.New("within the same client folder, choose a specific character to copy to a new character or realm")
		}
		dstRealm := opts.SourceCharacter.Realm
		if targetRealm != "" {
			dstRealm = targetRealm
		}
		dstChar := opts.SourceCharacter.Character
		if targetChar != "" {
			dstChar = targetChar
		}
		if strings.EqualFold(dstRealm, opts.SourceCharacter.Realm) && strings.EqualFold(dstChar, opts.SourceCharacter.Character) {
			return ProfileSyncResult{}, errors.New("enter a different target character or realm name")
		}
	}

	unlock, err := lockFile(filepath.Join(dst, installationLock), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return ProfileSyncResult{}, err
	}
	defer unlock()

	var result ProfileSyncResult

	if opts.CopyAddons {
		srcAddons, found, err := findCaseInsensitiveDir(src, "Interface", "AddOns")
		if err != nil {
			return result, err
		}
		if found {
			dstAddons := filepath.Join(dst, "Interface", "AddOns")
			n, err := syncTreeAtomic(ctx, srcAddons, dstAddons, true)
			if err != nil {
				return result, fmt.Errorf("copy add-ons: %w", err)
			}
			result.AddonsCopied = true
			result.FilesCopied += n
		}
	}

	if opts.CopyConfig {
		srcWTF, found, err := findCaseInsensitiveDir(src, "WTF")
		if err != nil {
			return result, err
		}
		if found {
			cfgPath := filepath.Join(srcWTF, "Config.wtf")
			cfgInfo, err := os.Lstat(cfgPath)
			if err == nil {
				if !cfgInfo.Mode().IsRegular() || cfgInfo.Mode()&os.ModeSymlink != 0 {
					return result, errors.New("source WTF/Config.wtf is not a regular file")
				}
				if cfgInfo.Size() > maxGameConfig {
					return result, errors.New("source WTF/Config.wtf exceeds size limit")
				}
				dstWTF := filepath.Join(dst, "WTF")
				if err := ensureSafeDir(dstWTF); err != nil {
					return result, err
				}
				if err := copyFileAtomic(ctx, cfgPath, filepath.Join(dstWTF, "Config.wtf")); err != nil {
					return result, fmt.Errorf("copy WTF/Config.wtf: %w", err)
				}
				if targetRealm != "" && !strings.ContainsAny(targetRealm, `"\`) {
					installation, err := openInstallation(dst)
					if err != nil {
						return result, err
					}
					_, cvarErr := writeGameCVars(installation, []gameCVar{{name: "realmName", value: targetRealm}}, false, nil)
					installation.Close()
					if cvarErr != nil {
						return result, fmt.Errorf("update realmName in copied Config.wtf: %w", cvarErr)
					}
				}
				result.ConfigCopied = true
				result.FilesCopied++
			} else if !errors.Is(err, os.ErrNotExist) {
				return result, err
			}
		}
	}

	if opts.CopyAccountWTF {
		srcAccountRoot, found, err := findCaseInsensitiveDir(src, "WTF", "Account")
		if err != nil {
			return result, err
		}
		if found {
			accounts, err := os.ReadDir(srcAccountRoot)
			if err != nil {
				return result, err
			}
			for _, acc := range accounts {
				if err := ctx.Err(); err != nil {
					return result, err
				}
				accName := acc.Name()
				if !validWTFPathSegment(accName) {
					continue
				}
				accSrc := filepath.Join(srcAccountRoot, accName)
				accInfo, err := os.Lstat(accSrc)
				if err != nil || !accInfo.IsDir() || accInfo.Mode()&os.ModeSymlink != 0 {
					continue
				}
				accDst := filepath.Join(dst, "WTF", "Account", accName)
				n, err := syncAccountLevelWTF(ctx, accSrc, accDst)
				if err != nil {
					return result, fmt.Errorf("copy account WTF (%s): %w", accName, err)
				}
				if n > 0 {
					result.AccountsCopied++
					result.FilesCopied += n
				}
			}
		}
	}

	if opts.CopyCharacters {
		var targets []CharacterProfile
		if opts.SourceCharacter != nil {
			cp := *opts.SourceCharacter
			if !validWTFPathSegment(cp.Account) || !validWTFPathSegment(cp.Realm) || !validWTFPathSegment(cp.Character) {
				return result, errors.New("invalid source character profile")
			}
			targets = []CharacterProfile{cp}
		} else {
			discovered, err := DiscoverCharacterProfiles(src)
			if err != nil {
				return result, err
			}
			targets = discovered
		}
		for _, cp := range targets {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			charSrc := filepath.Join(src, "WTF", "Account", cp.Account, cp.Realm, cp.Character)
			info, err := os.Lstat(charSrc)
			if err != nil {
				return result, fmt.Errorf("source character %s: %w", cp.Label(), err)
			}
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return result, fmt.Errorf("unsafe source character directory: %s", cp.Label())
			}
			dstRealm := cp.Realm
			if targetRealm != "" {
				dstRealm = targetRealm
			}
			dstChar := cp.Character
			if opts.SourceCharacter != nil && targetChar != "" {
				dstChar = targetChar
			}
			charDst := filepath.Join(dst, "WTF", "Account", cp.Account, dstRealm, dstChar)
			n, err := syncTreeAtomic(ctx, charSrc, charDst, false)
			if err != nil {
				return result, fmt.Errorf("copy character %s: %w", cp.Label(), err)
			}
			result.CharactersCopied++
			result.FilesCopied += n
		}
	}

	return result, nil
}

func findCaseInsensitiveDir(root string, segments ...string) (string, bool, error) {
	cur := root
	for _, seg := range segments {
		entries, err := os.ReadDir(cur)
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		matched := ""
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), seg) {
				matched = entry.Name()
				break
			}
		}
		if matched == "" {
			return "", false, nil
		}
		next := filepath.Join(cur, matched)
		info, err := os.Lstat(next)
		if err != nil {
			return "", false, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", false, fmt.Errorf("unsafe directory: %s", next)
		}
		cur = next
	}
	return cur, true, nil
}

func ensureSafeDir(path string) error {
	clean := filepath.Clean(path)
	if info, err := os.Lstat(clean); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("destination path is not a regular directory: %s", clean)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(clean)
	if parent != clean {
		if err := ensureSafeDir(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(clean, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("destination path is not a regular directory: %s", clean)
	}
	return nil
}

func syncAccountLevelWTF(ctx context.Context, accSrc, accDst string) (int, error) {
	if err := ensureSafeDir(accDst); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(accSrc)
	if err != nil {
		return 0, err
	}
	copied := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return copied, err
		}
		name := entry.Name()
		if !validWTFPathSegment(name) {
			continue
		}
		from := filepath.Join(accSrc, name)
		to := filepath.Join(accDst, name)
		info, err := os.Lstat(from)
		if err != nil {
			return copied, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return copied, fmt.Errorf("symlink in WTF folder: %s", from)
		}
		if info.IsDir() {
			if strings.EqualFold(name, "SavedVariables") {
				n, err := syncTreeAtomic(ctx, from, to, false)
				if err != nil {
					return copied, err
				}
				copied += n
			}
			continue
		}
		if info.Mode().IsRegular() {
			if err := copyFileAtomic(ctx, from, to); err != nil {
				return copied, err
			}
			copied++
		}
	}
	return copied, nil
}

func syncTreeAtomic(ctx context.Context, srcDir, dstDir string, allowAddonState bool) (int, error) {
	if err := ensureSafeDir(dstDir); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return 0, err
	}
	copied := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return copied, err
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") && !(allowAddonState && name == ".ebonhold-launcher-addons.json") {
			continue
		}
		if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			continue
		}
		from := filepath.Join(srcDir, name)
		to := filepath.Join(dstDir, name)
		info, err := os.Lstat(from)
		if err != nil {
			return copied, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return copied, fmt.Errorf("symlink in copied folder: %s", from)
		}
		if info.IsDir() {
			n, err := syncTreeAtomic(ctx, from, to, false)
			if err != nil {
				return copied, err
			}
			copied += n
		} else if info.Mode().IsRegular() {
			if err := copyFileAtomic(ctx, from, to); err != nil {
				return copied, err
			}
			copied++
		}
	}
	return copied, nil
}

func copyFileAtomic(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dstInfo, err := os.Lstat(dst); err == nil {
		if dstInfo.Mode()&os.ModeSymlink != 0 || dstInfo.IsDir() {
			return fmt.Errorf("unsafe destination file: %s", dst)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	inInfo, err := in.Stat()
	if err != nil {
		return err
	}
	if !inInfo.Mode().IsRegular() {
		return fmt.Errorf("unsupported source file: %s", src)
	}
	dir := filepath.Dir(dst)
	if err := ensureSafeDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ebonhold-copy-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	buf := make([]byte, 128<<10)
	for {
		if err := ctx.Err(); err != nil {
			_ = tmp.Close()
			return err
		}
		n, readErr := in.Read(buf)
		if n > 0 {
			if _, err := tmp.Write(buf[:n]); err != nil {
				_ = tmp.Close()
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = tmp.Close()
			return readErr
		}
	}
	if err := tmp.Chmod(0644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

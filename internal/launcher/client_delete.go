package launcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func validateDeletableClientRoot(root string, protectedRoots []string) (string, error) {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return "", errors.New("client folder path must be absolute")
	}
	clean := filepath.Clean(trimmed)
	if clean == "/" || clean == "." {
		return "", errors.New("refusing to delete a root directory")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanHome := filepath.Clean(home)
		if clean == cleanHome || inside(clean, cleanHome) {
			return "", errors.New("refusing to delete the home directory or its parent")
		}
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("client folder must be a real, non-symlink directory")
	}
	if !ownedByCurrentUser(info) {
		return "", errors.New("client folder is not owned by the current user")
	}
	dataInfo, err := os.Lstat(filepath.Join(clean, "Data"))
	if err != nil || !dataInfo.IsDir() || dataInfo.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("refusing to delete a folder without a real Data/ directory")
	}
	wowInfo, err := os.Lstat(filepath.Join(clean, "Wow.exe"))
	if err != nil || !wowInfo.Mode().IsRegular() || wowInfo.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("refusing to delete a folder without a regular Wow.exe")
	}
	resolvedTarget, err := resolvedRoot(clean)
	if err != nil {
		return "", err
	}
	for _, other := range protectedRoots {
		if strings.TrimSpace(other) == "" {
			continue
		}
		resolvedOther, err := resolvedRoot(other)
		if err != nil {
			continue
		}
		if resolvedTarget == resolvedOther || inside(resolvedTarget, resolvedOther) || inside(resolvedOther, resolvedTarget) {
			return "", errors.New("refusing to delete a folder shared with or overlapping another profile")
		}
	}
	return clean, nil
}

func folderByteSize(ctx context.Context, dir string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return total, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			sub, err := folderByteSize(ctx, path)
			if err != nil {
				return total, err
			}
			total += sub
		} else if info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total, nil
}

// ClientFolderSize validates that root is an isolated WoW client folder and
// returns the total size in bytes of regular files inside it.
func ClientFolderSize(ctx context.Context, root string, protectedRoots []string) (int64, error) {
	clean, err := validateDeletableClientRoot(root, protectedRoots)
	if err != nil {
		return 0, err
	}
	return folderByteSize(ctx, clean)
}

// DeleteClientFolder permanently removes an isolated WoW client folder (such as
// a PTR or extra realm copy) after verifying it is a real, user-owned client
// directory that does not overlap any path in protectedRoots.
func DeleteClientFolder(ctx context.Context, root string, protectedRoots []string) (int64, error) {
	clean, err := validateDeletableClientRoot(root, protectedRoots)
	if err != nil {
		return 0, err
	}
	unlock, err := lockFile(filepath.Join(clean, installationLock), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return 0, err
	}
	size, sizeErr := folderByteSize(ctx, clean)
	unlock()
	if sizeErr != nil {
		return 0, sizeErr
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// Re-verify root is still a non-symlink directory immediately before removal.
	info, err := os.Lstat(clean)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return 0, errors.New("client folder changed before deletion")
	}
	if err := os.RemoveAll(clean); err != nil {
		return 0, fmt.Errorf("remove client folder: %w", err)
	}
	return size, nil
}

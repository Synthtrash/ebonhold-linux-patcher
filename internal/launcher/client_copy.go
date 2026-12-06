package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const ptrInstallMarker = ".ebonhold-ptr-needs-update"

// PendingInstallSlug returns the game slug that must complete its first update
// in root before playing, or "" when no initial install is pending.
func PendingInstallSlug(root string) string {
	path := filepath.Join(root, ptrInstallMarker)
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		return PTRGameSlug
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return PTRGameSlug
	}
	data, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return PTRGameSlug
	}
	slug := strings.TrimSpace(string(data))
	if ValidGameSlug(slug) {
		return slug
	}
	return PTRGameSlug
}

// PTRNeedsInstall reports whether a local Production copy still needs its first PTR update.
func PTRNeedsInstall(root string) bool {
	return PendingInstallSlug(root) == PTRGameSlug
}

// ProfileNeedsInstall reports whether root is a fresh copy awaiting its first update for gameSlug.
func ProfileNeedsInstall(root, gameSlug string) bool {
	pending := PendingInstallSlug(root)
	return pending != "" && pending == gameSlug
}

func pendingInstallSlugIn(install *os.Root) (string, error) {
	info, err := install.Lstat(ptrInstallMarker)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("unsafe pending install marker")
	}
	f, err := install.Open(ptrInstallMarker)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return "", err
	}
	slug := strings.TrimSpace(string(data))
	if ValidGameSlug(slug) {
		return slug, nil
	}
	return PTRGameSlug, nil
}

// ClientCopyOptions configures an independent copy of a Production client.
type ClientCopyOptions struct {
	GameSlug     string
	CopyAddons   bool
	CopySettings bool
}

// CopyClient makes an independent copy of a Production client for PTR.
// The destination must not exist. The copy needs its first PTR update before Play.
func CopyClient(ctx context.Context, source, destination string) error {
	return CopyClientForProfile(ctx, source, destination, PTRGameSlug)
}

// CopyClientForProfile makes an independent copy of a Production client for gameSlug.
// The destination must not exist. The copy needs its first update for gameSlug before Play.
func CopyClientForProfile(ctx context.Context, source, destination, gameSlug string) error {
	return CopyClientWithOptions(ctx, source, destination, ClientCopyOptions{GameSlug: gameSlug})
}

// CopyClientWithOptions makes an independent copy of a Production client using opts.
// Private launcher credentials, Cache, Screenshots, and Logs are never copied.
func CopyClientWithOptions(ctx context.Context, source, destination string, opts ClientCopyOptions) error {
	gameSlug := opts.GameSlug
	if gameSlug == "" {
		gameSlug = PTRGameSlug
	}
	if !ValidGameSlug(gameSlug) || gameSlug == DefaultGameSlug {
		return errors.New("invalid target game profile for client copy")
	}
	src, dst, entries, err := prepareClientCopy(source, destination)
	if err != nil {
		return err
	}

	parent := filepath.Dir(dst)
	stage, err := os.MkdirTemp(parent, ".ebonhold-client-copy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := walkClient(ctx, src, entries, stage, opts, func(from, to string, info os.FileInfo) error {
		if info.IsDir() {
			return os.MkdirAll(to, info.Mode().Perm()|0700)
		}
		return copyFile(ctx, from, to)
	}); err != nil {
		return err
	}
	var marker []byte
	if gameSlug != PTRGameSlug {
		marker = []byte(gameSlug + "\n")
	}
	if err := os.WriteFile(filepath.Join(stage, ptrInstallMarker), marker, 0600); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return errors.New("destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return nil
}

// ClientCopySpace estimates bytes from copied file lengths and reports free
// bytes available to the caller on the destination filesystem. Filesystem
// allocation and metadata overhead are not included; it does not create destination.
func ClientCopySpace(ctx context.Context, source, destination string) (needed, available uint64, err error) {
	return ClientCopySpaceWithOptions(ctx, source, destination, ClientCopyOptions{})
}

// ClientCopySpaceWithOptions estimates copied bytes including any optional folders selected in opts.
func ClientCopySpaceWithOptions(ctx context.Context, source, destination string, opts ClientCopyOptions) (needed, available uint64, err error) {
	src, dst, entries, err := prepareClientCopy(source, destination)
	if err != nil {
		return 0, 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	var stat unix.Statfs_t
	if err := unix.Statfs(filepath.Dir(dst), &stat); err != nil {
		return 0, 0, err
	}
	blockSize := stat.Frsize
	if blockSize <= 0 {
		blockSize = stat.Bsize
	}
	if blockSize <= 0 {
		return 0, 0, errors.New("could not determine free space")
	}
	bytesPerBlock := uint64(blockSize)
	if stat.Bavail > ^uint64(0)/bytesPerBlock {
		available = ^uint64(0)
	} else {
		available = stat.Bavail * bytesPerBlock
	}
	err = walkClient(ctx, src, entries, "", opts, func(_ string, _ string, info os.FileInfo) error {
		if info.IsDir() {
			return nil
		}
		size := uint64(info.Size())
		if needed > ^uint64(0)-size {
			return errors.New("client copy size overflows uint64")
		}
		needed += size
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return needed, available, nil
}

func prepareClientCopy(source, destination string) (src, dst string, entries []os.DirEntry, err error) {
	src, err = filepath.Abs(source)
	if err != nil {
		return "", "", nil, err
	}
	dst, err = filepath.Abs(destination)
	if err != nil {
		return "", "", nil, err
	}
	src, dst = filepath.Clean(src), filepath.Clean(dst)
	if src == dst || inside(src, dst) || inside(dst, src) {
		return "", "", nil, errors.New("source and destination must be separate folders")
	}
	if err := checkClientRoot(src); err != nil {
		return "", "", nil, fmt.Errorf("invalid source client: %w", err)
	}
	if err := checkDestinationPath(dst); err != nil {
		return "", "", nil, err
	}
	if _, err := os.Lstat(dst); err == nil {
		return "", "", nil, errors.New("destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", nil, err
	}
	entries, err = os.ReadDir(src)
	if err != nil {
		return "", "", nil, err
	}
	hasData, hasWow := false, false
	for _, entry := range entries {
		if entry.Name() == "Data" && entry.IsDir() {
			hasData = true
		}
		if entry.Name() == "Wow.exe" && entry.Type()&os.ModeSymlink == 0 && !entry.IsDir() {
			hasWow = true
		}
	}
	if !hasData || !hasWow {
		return "", "", nil, errors.New("source must contain Data and Wow.exe")
	}
	return src, dst, entries, nil
}

func walkClient(ctx context.Context, source string, entries []os.DirEntry, destination string, opts ClientCopyOptions, visit func(string, string, os.FileInfo) error) error {
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		from, to := filepath.Join(source, name), filepath.Join(destination, name)
		switch {
		case name == "Data" && entry.IsDir():
			if err := walkClientData(ctx, from, to, visit); err != nil {
				return err
			}
		case opts.CopyAddons && strings.EqualFold(name, "Interface") && entry.IsDir():
			if err := walkClientAddons(ctx, from, to, visit); err != nil {
				return err
			}
		case opts.CopySettings && strings.EqualFold(name, "WTF") && entry.IsDir():
			if err := walkOptionalDir(ctx, from, to, false, visit); err != nil {
				return err
			}
		case entry.Type()&os.ModeSymlink == 0 && !entry.IsDir() && isGameBinary(name):
			info, err := os.Lstat(from)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("unsupported client file: %s", from)
			}
			if err := visit(from, to, info); err != nil {
				return err
			}
		}
	}
	return nil
}

func walkClientAddons(ctx context.Context, interfaceSrc, interfaceDst string, visit func(string, string, os.FileInfo) error) error {
	info, err := os.Lstat(interfaceSrc)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsafe Interface directory: %s", interfaceSrc)
	}
	entries, err := os.ReadDir(interfaceSrc)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !strings.EqualFold(entry.Name(), "AddOns") || !entry.IsDir() {
			continue
		}
		addonsSrc := filepath.Join(interfaceSrc, entry.Name())
		addonsDst := filepath.Join(interfaceDst, entry.Name())
		if err := walkOptionalDir(ctx, addonsSrc, addonsDst, true, visit); err != nil {
			return err
		}
	}
	return nil
}

func walkOptionalDir(ctx context.Context, source, destination string, allowAddonState bool, visit func(string, string, os.FileInfo) error) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsafe client directory: %s", source)
	}
	if err := visit(source, destination, info); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") && !(allowAddonState && name == ".ebonhold-launcher-addons.json") {
			continue
		}
		from, to := filepath.Join(source, name), filepath.Join(destination, name)
		child, err := os.Lstat(from)
		if err != nil {
			return err
		}
		if child.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in copied folder: %s", from)
		}
		if child.IsDir() {
			if err := walkOptionalDir(ctx, from, to, false, visit); err != nil {
				return err
			}
		} else if child.Mode().IsRegular() {
			if err := visit(from, to, child); err != nil {
				return err
			}
		} else {
			return fmt.Errorf("unsupported file in copied folder: %s", from)
		}
	}
	return nil
}

func walkClientData(ctx context.Context, source, destination string, visit func(string, string, os.FileInfo) error) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsafe game data directory: %s", source)
	}
	if err := visit(source, destination, info); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if excludedClientData(entry.Name()) {
			continue
		}
		from, to := filepath.Join(source, entry.Name()), filepath.Join(destination, entry.Name())
		child, err := os.Lstat(from)
		if err != nil {
			return err
		}
		if child.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in game data: %s", from)
		}
		if child.IsDir() {
			if err := walkClientData(ctx, from, to, visit); err != nil {
				return err
			}
		} else if child.Mode().IsRegular() {
			if err := visit(from, to, child); err != nil {
				return err
			}
		} else {
			return fmt.Errorf("unsupported game data file: %s", from)
		}
	}
	return nil
}

func inside(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

func checkClientRoot(root string) error {
	current := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(filepath.Clean(root), current), current) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in source path: %s", current)
		}
		if current != filepath.Clean(root) && !info.IsDir() {
			return fmt.Errorf("non-directory in source path: %s", current)
		}
	}
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("must be a directory")
	}
	return nil
}

func checkDestinationPath(path string) error {
	current := filepath.Clean(path)
	for {
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return fmt.Errorf("destination path has an unsafe component: %s", current)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
		current = parent
	}
}

func isGameBinary(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".exe" || ext == ".dll"
}

func excludedClientData(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(name, ".") || lower == "cache" || lower == "screenshots" || lower == "interface" || lower == "wtf" || lower == "logs" || lower == "backup" || lower == "backups"
}

func copyFile(ctx context.Context, source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsupported client file: %s", source)
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()|0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, contextReader{ctx: ctx, reader: in})
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

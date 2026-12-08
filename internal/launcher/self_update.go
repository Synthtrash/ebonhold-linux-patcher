package launcher

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	maxSelfUpdateSHA256Bytes  = 4 << 10
	maxSelfUpdateSigBytes     = 512
	maxSelfUpdateArchiveBytes = 128 << 20
	maxSelfUpdateBinaryBytes  = 128 << 20
)

// CanSelfUpdate reports whether the running launcher executable can be safely
// replaced in place by the current user.
func CanSelfUpdate(executablePath string) (string, bool) {
	if os.Getenv("FLATPAK_ID") != "" || os.Getenv("APPIMAGE") != "" {
		return "", false
	}
	if strings.TrimSpace(executablePath) == "" {
		return "", false
	}
	abs, err := filepath.Abs(executablePath)
	if err != nil {
		return "", false
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	info, err := os.Lstat(realPath)
	if err != nil || !info.Mode().IsRegular() || !ownedByCurrentUser(info) {
		return "", false
	}
	dir := filepath.Dir(realPath)
	dirInfo, err := os.Lstat(dir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || !ownedByCurrentUser(dirInfo) {
		return "", false
	}
	if dirInfo.Mode().Perm()&0022 != 0 {
		return "", false
	}
	if unix.Access(dir, unix.W_OK|unix.X_OK) != nil {
		return "", false
	}
	return realPath, true
}

func allowedReleaseRedirectHost(host, extraAllowedHost string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if extraAllowedHost != "" && strings.EqualFold(h, extraAllowedHost) {
		return true
	}
	if h == "github.com" || h == "api.github.com" {
		return true
	}
	if prefix, ok := strings.CutSuffix(h, ".githubusercontent.com"); ok && prefix != "" && !strings.HasPrefix(prefix, ".") && !strings.HasSuffix(prefix, ".") {
		return true
	}
	return false
}

func releaseHTTPClient(base *http.Client, extraAllowedHost string) *http.Client {
	if base == nil {
		base = &http.Client{}
	}
	client := *base
	client.Timeout = 0
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || req.URL.User != nil {
			return errors.New("refusing an insecure HTTP redirect")
		}
		if !allowedReleaseRedirectHost(req.URL.Hostname(), extraAllowedHost) {
			return errors.New("refusing redirect to an untrusted host")
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if len(via) > 0 && via[0].Referer() == "" {
			req.Header.Del("Referer")
		}
		return nil
	}
	return &client
}

var releaseHTTPBaseClient = &http.Client{}

// SelfUpdate downloads the release archive, SHA-256 checksum, and Ed25519
// signature, verifies both before extraction, and atomically replaces
// executablePath using pinned directory descriptors.
func SelfUpdate(ctx context.Context, info ReleaseInfo, executablePath string, onProgress func(written, total int64)) (string, error) {
	pubKey, err := ParseReleasePublicKey(releasePublicKeyB64)
	if err != nil {
		return "", errors.New("automatic updates are disabled because this build has no release signing key")
	}
	if !hasReleaseURLPrefix(info.AssetURL, releaseDownloadPfx) ||
		!hasReleaseURLPrefix(info.SHA256URL, releaseDownloadPfx) ||
		!hasReleaseURLPrefix(info.SigURL, releaseDownloadPfx) {
		return "", errors.New("release download URL is not from the official repository")
	}
	return selfUpdate(ctx, releaseHTTPBaseClient, pubKey, "", info, executablePath, onProgress)
}

func selfUpdate(ctx context.Context, client *http.Client, pubKey ed25519.PublicKey, extraAllowedHost string, info ReleaseInfo, executablePath string, onProgress func(written, total int64)) (string, error) {
	if len(pubKey) != ed25519.PublicKeySize {
		return "", errors.New("automatic updates require a valid release signing key")
	}
	realPath, ok := CanSelfUpdate(executablePath)
	if !ok {
		return "", errors.New("the launcher folder is not writable for automatic updates")
	}
	if _, _, validVer := parseSemver(info.Version); !validVer ||
		info.AssetName == "" || !strings.HasSuffix(info.AssetName, ".tar.gz") ||
		strings.ContainsAny(info.AssetName, "/\\") ||
		requireHTTPS(info.AssetURL) != nil || requireHTTPS(info.SHA256URL) != nil || requireHTTPS(info.SigURL) != nil {
		return "", errors.New("release update metadata is incomplete or invalid")
	}
	expectedBinary := strings.TrimSuffix(info.AssetName, ".tar.gz")
	if expectedBinary != "ebonhold-launcher-linux-amd64" && expectedBinary != "ebonhold-launcher-linux-amd64-wayland" {
		return "", errors.New("unexpected launcher binary name in release")
	}

	httpClient := releaseHTTPClient(client, extraAllowedHost)

	wantDigest, err := fetchReleaseSHA256(ctx, httpClient, info.SHA256URL, info.AssetName)
	if err != nil {
		return "", err
	}
	sigB64, err := fetchReleaseSignature(ctx, httpClient, info.SigURL)
	if err != nil {
		return "", err
	}
	// Verify the Ed25519 signature over the advertised digest before downloading the full archive.
	if err := VerifyReleaseSignature(pubKey, info.Version, info.AssetName, wantDigest, sigB64); err != nil {
		return "", err
	}

	dir := filepath.Dir(realPath)
	base := filepath.Base(realPath)
	installRoot, err := openInstallation(dir)
	if err != nil {
		return "", fmt.Errorf("pin launcher directory: %w", err)
	}
	defer installRoot.Close()

	dirFD, err := openUpdateDir(installRoot, ".", os.O_RDONLY, false)
	if err != nil {
		return "", fmt.Errorf("open launcher directory: %w", err)
	}
	defer dirFD.Close()

	var dirStat unix.Stat_t
	if err := unix.Fstat(int(dirFD.Fd()), &dirStat); err != nil {
		return "", fmt.Errorf("check launcher directory: %w", err)
	}
	if dirStat.Uid != uint32(os.Geteuid()) || dirStat.Mode&0022 != 0 {
		return "", errors.New("launcher directory is not private to the current user")
	}
	if err := unix.Flock(int(dirFD.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return "", errors.New("another launcher update is already in progress")
		}
		return "", fmt.Errorf("lock launcher directory: %w", err)
	}
	defer unix.Flock(int(dirFD.Fd()), unix.LOCK_UN)

	at := int(dirFD.Fd())
	stageName := ".ebonhold-self-update-" + rand.Text()
	if err := unix.Mkdirat(at, stageName, 0700); err != nil {
		return "", fmt.Errorf("create private staging directory: %w", err)
	}
	defer unix.Unlinkat(at, stageName, unix.AT_REMOVEDIR)

	stageFD, err := unix.Openat(at, stageName, updateDirectoryFlags|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", fmt.Errorf("open private staging directory: %w", err)
	}
	defer unix.Close(stageFD)

	var stageStat unix.Stat_t
	if err := unix.Fstat(stageFD, &stageStat); err != nil {
		return "", fmt.Errorf("check private staging directory: %w", err)
	}
	if stageStat.Uid != uint32(os.Geteuid()) || stageStat.Mode&0022 != 0 {
		return "", errors.New("staging directory is not private")
	}

	const (
		archiveEntry = "archive.tar.gz"
		payloadEntry = "payload"
	)
	archiveRawFD, err := unix.Openat(stageFD, archiveEntry, os.O_CREATE|os.O_EXCL|os.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return "", fmt.Errorf("create staged archive file: %w", err)
	}
	defer unix.Unlinkat(stageFD, archiveEntry, 0)
	archiveFile := os.NewFile(uintptr(archiveRawFD), archiveEntry)
	defer archiveFile.Close()

	gotDigest, err := downloadReleaseArchive(ctx, httpClient, info.AssetURL, archiveFile, onProgress)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(gotDigest), []byte(wantDigest)) != 1 {
		return "", errors.New("downloaded archive checksum did not match the release SHA-256")
	}
	// Re-verify the Ed25519 signature over the actual downloaded digest before unpacking.
	if err := VerifyReleaseSignature(pubKey, info.Version, info.AssetName, gotDigest, sigB64); err != nil {
		return "", err
	}
	if _, err := archiveFile.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("rewind staged archive: %w", err)
	}

	if err := extractLauncherBinaryAt(archiveFile, stageFD, payloadEntry, expectedBinary); err != nil {
		return "", err
	}
	defer unix.Unlinkat(stageFD, payloadEntry, 0)

	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := checkUpdateDirectory(installRoot, ".", dirFD); err != nil {
		return "", errors.New("launcher directory changed during update")
	}
	var targetStat unix.Stat_t
	if err := unix.Fstatat(at, base, &targetStat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return "", errors.New("launcher executable disappeared during update")
	}
	if targetStat.Mode&unix.S_IFMT != unix.S_IFREG || targetStat.Uid != uint32(os.Geteuid()) {
		return "", errors.New("launcher executable changed during update")
	}
	if err := unix.Renameat(stageFD, payloadEntry, at, base); err != nil {
		return "", fmt.Errorf("replace launcher executable: %w", err)
	}
	return realPath, nil
}

func fetchReleaseSHA256(ctx context.Context, client *http.Client, shaURL, assetName string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, shaURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("could not download the release checksum")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release checksum returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSelfUpdateSHA256Bytes+1))
	if err != nil || len(data) > maxSelfUpdateSHA256Bytes {
		return "", errors.New("invalid release checksum file")
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		digest := strings.ToLower(fields[0])
		if len(digest) != 64 {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		if len(fields) >= 2 {
			name := strings.TrimPrefix(fields[1], "*")
			if name != assetName {
				continue
			}
		}
		return digest, nil
	}
	return "", errors.New("release checksum did not contain a valid SHA-256 digest")
}

func fetchReleaseSignature(ctx context.Context, client *http.Client, sigURL string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, sigURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("could not download the release signature")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release signature returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSelfUpdateSigBytes+1))
	if err != nil || len(data) > maxSelfUpdateSigBytes {
		return "", errors.New("invalid release signature file")
	}
	sig := strings.TrimSpace(string(data))
	if sig == "" {
		return "", errors.New("release signature file is empty")
	}
	return sig, nil
}

func downloadReleaseArchive(ctx context.Context, client *http.Client, assetURL string, dst io.Writer, onProgress func(written, total int64)) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, assetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("could not download the launcher update")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("launcher download returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxSelfUpdateArchiveBytes {
		return "", errors.New("launcher archive exceeds the size limit")
	}
	hasher := sha256.New()
	meter := &downloadMeterWriter{dst: dst, hash: hasher, onBytes: onProgress}
	if resp.ContentLength > 0 {
		meter.SetContentLength(resp.ContentLength)
	}
	n, err := io.Copy(meter, io.LimitReader(resp.Body, maxSelfUpdateArchiveBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("launcher download did not complete")
	}
	if n > maxSelfUpdateArchiveBytes {
		return "", errors.New("launcher archive exceeds the size limit")
	}
	if onProgress != nil {
		onProgress(n, max(resp.ContentLength, n))
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func extractLauncherBinaryAt(archive io.Reader, stageFD int, payloadEntry, expectedBinary string) error {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return errors.New("downloaded release is not a valid gzip archive")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("downloaded release archive is corrupted")
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name != expectedBinary {
			continue
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size <= 0 || hdr.Size > maxSelfUpdateBinaryBytes {
			return errors.New("launcher binary in archive is invalid")
		}
		fd, err := unix.Openat(stageFD, payloadEntry, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0700)
		if err != nil {
			return err
		}
		staged := os.NewFile(uintptr(fd), payloadEntry)
		n, copyErr := io.Copy(staged, io.LimitReader(tr, maxSelfUpdateBinaryBytes+1))
		chmodErr := staged.Chmod(0755)
		syncErr := staged.Sync()
		closeErr := staged.Close()
		if copyErr != nil || n != hdr.Size || chmodErr != nil || syncErr != nil || closeErr != nil {
			_ = unix.Unlinkat(stageFD, payloadEntry, 0)
			return errors.New("could not extract updated launcher binary")
		}
		return nil
	}
	return fmt.Errorf("release archive did not contain %s", expectedBinary)
}

// RelaunchGUI starts the updated launcher executable in desktop mode.
func RelaunchGUI(executablePath string) error {
	cmd := exec.Command(executablePath, "--gui")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Start()
}

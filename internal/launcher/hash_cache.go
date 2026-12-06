package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	hashCacheVersion  = 1
	hashCacheMaxBytes = 4 << 20
	hashCacheRacyAge  = 25 * time.Millisecond
)

type cachedFileHash struct {
	Size      int64  `json:"size"`
	ModTimeNS int64  `json:"mtime_ns"`
	CTimeNS   int64  `json:"ctime_ns"`
	Inode     uint64 `json:"inode"`
	Device    uint64 `json:"dev"`
	MD5       string `json:"md5"`
}

type hashCacheData struct {
	Version int                       `json:"version"`
	Files   map[string]cachedFileHash `json:"files"`
}

// hashCache keeps a best-effort local stat-to-MD5 cache outside the game folder
// so Update and Check-for-updates-before-Play avoid re-reading gigabytes of
// unchanged MPQ/client files from disk. Verify always bypasses this cache.
type hashCache struct {
	path  string
	mu    sync.Mutex
	files map[string]cachedFileHash
	dirty bool
}

func loadHashCache(root string) *hashCache {
	cache := &hashCache{files: make(map[string]cachedFileHash)}
	path, err := hashCachePath(root)
	if err != nil {
		return cache
	}
	cache.path = path
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return cache
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !ownedByCurrentUser(info) || info.Size() > hashCacheMaxBytes {
		return cache
	}
	raw, err := io.ReadAll(io.LimitReader(f, hashCacheMaxBytes+1))
	if err != nil || len(raw) > hashCacheMaxBytes {
		return cache
	}
	var data hashCacheData
	if err := json.Unmarshal(raw, &data); err != nil || data.Version != hashCacheVersion || data.Files == nil {
		return cache
	}
	cache.files = data.Files
	return cache
}

func hashCachePath(root string) (string, error) {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		resolved = root
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", err
	}
	base := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return "", errors.New("cache directory unavailable")
		}
		base = filepath.Join(home, ".cache")
	}
	sum := sha256.Sum256([]byte(resolved))
	dir := filepath.Join(base, savedLoginStateDir)
	return filepath.Join(dir, "hash-cache-"+hex.EncodeToString(sum[:8])+".json"), nil
}

func fileFingerprint(info os.FileInfo) (cachedFileHash, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() {
		return cachedFileHash{}, false
	}
	return cachedFileHash{
		Size:      info.Size(),
		ModTimeNS: info.ModTime().UnixNano(),
		CTimeNS:   stat.Ctim.Nano(),
		Inode:     stat.Ino,
		Device:    uint64(stat.Dev),
	}, true
}

// Lookup returns a cached MD5 when the file's stat fingerprint matches and is
// outside the coarse-mtime racy window.
func (c *hashCache) Lookup(rel string, info os.FileInfo, now time.Time) (string, bool) {
	if c == nil {
		return "", false
	}
	fp, ok := fileFingerprint(info)
	if !ok {
		return "", false
	}
	// Avoid trusting a cached hash for a file whose mtime/ctime could still
	// collide with a same-tick in-place write.
	if now.Sub(info.ModTime()) < hashCacheRacyAge {
		return "", false
	}
	c.mu.Lock()
	entry, found := c.files[rel]
	c.mu.Unlock()
	if !found || entry.MD5 == "" {
		return "", false
	}
	if entry.Size != fp.Size || entry.ModTimeNS != fp.ModTimeNS || entry.CTimeNS != fp.CTimeNS ||
		entry.Inode != fp.Inode || entry.Device != fp.Device {
		return "", false
	}
	return entry.MD5, true
}

func (c *hashCache) Store(rel string, info os.FileInfo, md5Hex string) {
	if c == nil || md5Hex == "" {
		return
	}
	fp, ok := fileFingerprint(info)
	if !ok {
		return
	}
	fp.MD5 = md5Hex
	c.mu.Lock()
	if prev, exists := c.files[rel]; !exists || prev != fp {
		c.files[rel] = fp
		c.dirty = true
	}
	c.mu.Unlock()
}

func (c *hashCache) Delete(rel string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if _, exists := c.files[rel]; exists {
		delete(c.files, rel)
		c.dirty = true
	}
	c.mu.Unlock()
}

// Save persists changes best-effort; failures never fail an update.
func (c *hashCache) Save() {
	if c == nil || c.path == "" {
		return
	}
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return
	}
	snapshot := make(map[string]cachedFileHash, len(c.files))
	for k, v := range c.files {
		snapshot[k] = v
	}
	c.dirty = false
	c.mu.Unlock()

	raw, err := json.Marshal(hashCacheData{Version: hashCacheVersion, Files: snapshot})
	if err != nil || len(raw) > hashCacheMaxBytes {
		return
	}
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".hash-cache-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpPath, c.path); err == nil {
		cleanup = false
	}
}

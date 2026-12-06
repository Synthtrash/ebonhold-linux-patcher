package launcher

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func b64MD5(data []byte) string {
	sum := md5.Sum(data)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func TestUpdaterHashCacheSkipsUnchangedFilesAndVerifyBypasses(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	dataDir := filepath.Join(root, "Data")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	patchV1 := []byte("patch-4-v1-contents")
	patchV2 := []byte("patch-4-v2-updated-contents")
	dllV1 := []byte("ebonhold-dll-v1")

	patchPath := filepath.Join(dataDir, "patch-4.MPQ")
	dllPath := filepath.Join(root, "ebonhold.dll")
	if err := os.WriteFile(patchPath, patchV1, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dllPath, dllV1, 0644); err != nil {
		t.Fatal(err)
	}
	// Age files past the racy-clean window so the cache is eligible on subsequent checks.
	past := time.Now().Add(-5 * time.Second)
	for _, p := range []string{patchPath, dllPath} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	var hashReads atomic.Int32
	origHash := hashFileForCheck
	hashFileForCheck = func(ctx context.Context, path string) (string, error) {
		hashReads.Add(1)
		return origHash(ctx, path)
	}
	t.Cleanup(func() { hashFileForCheck = origHash })

	api := &updaterAPI{
		data:     map[string][]byte{"1": patchV1, "2": dllV1},
		urlCalls: map[string]int{},
	}
	manifest := Manifest{
		Success: true,
		Data: ManifestData{
			Games: []Game{{
				Slug: DefaultGameSlug,
				Files: []ManifestFile{
					{ID: "1", Path: "Data/patch-4.MPQ", Hash: b64MD5(patchV1)},
					{ID: "2", Path: "ebonhold.dll", Hash: b64MD5(dllV1)},
				},
			}},
		},
	}
	updater := NewUpdater(api, nil, root)

	// 1. Cold cache: hashes both files from disk and stores them outside root.
	res, err := updater.Run(context.Background(), manifest, "tok", UpdateOptions{GameSlug: DefaultGameSlug}, nil)
	if err != nil {
		t.Fatalf("first update failed: %v", err)
	}
	if res.Current != 2 || res.Downloaded != 0 || hashReads.Load() != 2 {
		t.Fatalf("cold update: current=%d downloaded=%d hashReads=%d, want 2/0/2", res.Current, res.Downloaded, hashReads.Load())
	}
	// Cache must never write inside the game folder.
	if _, err := os.Stat(filepath.Join(root, "hash-cache.json")); !os.IsNotExist(err) {
		t.Fatalf("unexpected cache file in game root: %v", err)
	}

	// 2. Warm cache with unchanged files & manifest: zero disk MD5 reads.
	hashReads.Store(0)
	res, err = updater.Run(context.Background(), manifest, "tok", UpdateOptions{GameSlug: DefaultGameSlug}, nil)
	if err != nil {
		t.Fatalf("second update failed: %v", err)
	}
	if res.Current != 2 || res.Downloaded != 0 || hashReads.Load() != 0 {
		t.Fatalf("warm update: current=%d downloaded=%d hashReads=%d, want 2/0/0", res.Current, res.Downloaded, hashReads.Load())
	}

	// 3. Server updates patch-4.MPQ in manifest: cache hit detects mismatch immediately
	//    with zero disk reads, downloads v2, and records v2 in cache.
	api.data["1"] = patchV2
	manifest.Data.Games[0].Files[0].Hash = b64MD5(patchV2)
	hashReads.Store(0)
	res, err = updater.Run(context.Background(), manifest, "tok", UpdateOptions{GameSlug: DefaultGameSlug}, nil)
	if err != nil {
		t.Fatalf("patch update failed: %v", err)
	}
	if res.Mismatched != 1 || res.Downloaded != 1 || hashReads.Load() != 0 {
		t.Fatalf("manifest bump update: mismatched=%d downloaded=%d hashReads=%d, want 1/1/0", res.Mismatched, res.Downloaded, hashReads.Load())
	}
	gotPatch, err := os.ReadFile(patchPath)
	if err != nil || string(gotPatch) != string(patchV2) {
		t.Fatalf("patch-4.MPQ = %q (err=%v), want %q", gotPatch, err, patchV2)
	}

	// 4. After the 25ms racy window passes, the freshly downloaded file hits the
	//    post-download cache entry directly with zero disk reads.
	time.Sleep(hashCacheRacyAge + 10*time.Millisecond)
	hashReads.Store(0)
	res, err = updater.Run(context.Background(), manifest, "tok", UpdateOptions{GameSlug: DefaultGameSlug}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Current != 2 || hashReads.Load() != 0 {
		t.Fatalf("post-download warm update: current=%d hashReads=%d, want 2/0", res.Current, hashReads.Load())
	}

	// 5. Local file modification invalidates cache entry and triggers repair.
	if err := os.WriteFile(dllPath, []byte("corrupted-dll-bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	hashReads.Store(0)
	res, err = updater.Run(context.Background(), manifest, "tok", UpdateOptions{GameSlug: DefaultGameSlug}, nil)
	if err != nil {
		t.Fatalf("repair update failed: %v", err)
	}
	if res.Mismatched != 1 || res.Downloaded != 1 || hashReads.Load() != 1 {
		t.Fatalf("local edit repair: mismatched=%d downloaded=%d hashReads=%d, want 1/1/1", res.Mismatched, res.Downloaded, hashReads.Load())
	}

	// 6. Verify always bypasses the hash cache and reads every file from disk.
	hashReads.Store(0)
	res, err = updater.Run(context.Background(), manifest, "tok", UpdateOptions{GameSlug: DefaultGameSlug, Verify: true}, nil)
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if res.Current != 2 || hashReads.Load() != 2 {
		t.Fatalf("verify: current=%d hashReads=%d, want 2/2", res.Current, hashReads.Load())
	}
}

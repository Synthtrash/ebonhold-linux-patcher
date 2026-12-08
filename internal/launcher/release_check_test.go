package launcher

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsNewerRelease(t *testing.T) {
	cases := []struct {
		current, latest string
		want            bool
	}{
		{"v2.1.0", "v2.2.0", true},
		{"v2.1.0", "v2.1.1", true},
		{"v2.1.0", "v3.0.0", true},
		{"v2.2.0-rc.1", "v2.2.0", true},
		{"v2.1.0", "v2.1.0", false},
		{"v2.2.0", "v2.1.9", false},
		{"v2.1.0", "v2.2.0-rc.1", false},
		{"dev", "v2.2.0", false},
		{"local-dev", "v2.2.0", false},
		{"commit-9ab5f183994a", "v2.2.0", false},
	}
	for _, tc := range cases {
		if got := isNewerRelease(tc.current, tc.latest); got != tc.want {
			t.Errorf("isNewerRelease(%q, %q) = %v, want %v", tc.current, tc.latest, got, tc.want)
		}
	}
}

func TestCheckLatestRelease(t *testing.T) {
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"tag_name":"v2.2.0",
			"html_url":"https://github.com/Synthtrash/ebonhold-linux-patcher/releases/tag/v2.2.0",
			"body":"Added visual upgrades and auto-update.",
			"draft":false,
			"prerelease":false,
			"assets":[
				{"name":"ebonhold-launcher-linux-amd64-wayland.tar.gz","browser_download_url":"https://github.com/Synthtrash/ebonhold-linux-patcher/releases/download/v2.2.0/ebonhold-launcher-linux-amd64-wayland.tar.gz"},
				{"name":"ebonhold-launcher-linux-amd64-wayland.tar.gz.sha256","browser_download_url":"https://github.com/Synthtrash/ebonhold-linux-patcher/releases/download/v2.2.0/ebonhold-launcher-linux-amd64-wayland.tar.gz.sha256"},
				{"name":"ebonhold-launcher-linux-amd64-wayland.tar.gz.sig","browser_download_url":"https://github.com/Synthtrash/ebonhold-linux-patcher/releases/download/v2.2.0/ebonhold-launcher-linux-amd64-wayland.tar.gz.sig"}
			]
		}`))
	}))
	defer server.Close()

	if _, ok := checkLatestRelease(context.Background(), server.Client(), server.URL, "dev", true); ok || calls != 0 {
		t.Fatalf("dev build should skip check without HTTP calls: ok=%v calls=%d", ok, calls)
	}
	info, ok := checkLatestRelease(context.Background(), server.Client(), server.URL, "v2.1.0", true)
	if !ok || info.Version != "v2.2.0" || info.URL != "https://github.com/Synthtrash/ebonhold-linux-patcher/releases/tag/v2.2.0" || info.AssetName != "ebonhold-launcher-linux-amd64-wayland.tar.gz" || info.AssetURL == "" || info.SHA256URL == "" || info.SigURL == "" {
		t.Fatalf("got (%+v, %v)", info, ok)
	}
	if _, ok := checkLatestRelease(context.Background(), server.Client(), server.URL, "v2.2.0", true); ok {
		t.Fatal("same version should not report update")
	}
}

func TestCheckLatestReleaseRequiresSignatureAsset(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"tag_name":"v2.3.0",
			"html_url":"https://github.com/synthtrash/ebonhold-linux-patcher/releases/tag/v2.3.0",
			"assets":[
				{"name":"ebonhold-launcher-linux-amd64.tar.gz","browser_download_url":"https://github.com/synthtrash/ebonhold-linux-patcher/releases/download/v2.3.0/ebonhold-launcher-linux-amd64.tar.gz"},
				{"name":"ebonhold-launcher-linux-amd64.tar.gz.sha256","browser_download_url":"https://github.com/synthtrash/ebonhold-linux-patcher/releases/download/v2.3.0/ebonhold-launcher-linux-amd64.tar.gz.sha256"}
			]
		}`))
	}))
	defer server.Close()

	info, ok := checkLatestRelease(context.Background(), server.Client(), server.URL, "v2.1.0", false)
	if !ok || info.AssetURL != "" || info.SHA256URL != "" || info.SigURL != "" {
		t.Fatalf("expected missing .sig asset to disable self-update assets, got (%+v, %v)", info, ok)
	}
}

func TestCheckLatestReleaseSanitizesForeignURL(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"tag_name":"v2.3.0",
			"html_url":"https://evil.example/payload",
			"assets":[
				{"name":"ebonhold-launcher-linux-amd64.tar.gz","browser_download_url":"https://evil.example/bad.tar.gz"},
				{"name":"ebonhold-launcher-linux-amd64.tar.gz.sha256","browser_download_url":"https://evil.example/bad.tar.gz.sha256"},
				{"name":"ebonhold-launcher-linux-amd64.tar.gz.sig","browser_download_url":"https://evil.example/bad.tar.gz.sig"}
			]
		}`))
	}))
	defer server.Close()

	info, ok := checkLatestRelease(context.Background(), server.Client(), server.URL, "v2.1.0", false)
	if !ok || info.URL != releasesBaseURL+"latest" || info.AssetURL != "" || info.SHA256URL != "" || info.SigURL != "" {
		t.Fatalf("expected sanitized URLs and rejected foreign assets, got (%+v, %v)", info, ok)
	}
}

func TestHasReleaseURLPrefixCaseInsensitive(t *testing.T) {
	valid := []string{
		"https://github.com/Synthtrash/ebonhold-linux-patcher/releases/download/v2.3.1/ebonhold-launcher-linux-amd64-wayland.tar.gz",
		"https://github.com/synthtrash/ebonhold-linux-patcher/releases/download/v2.3.1/ebonhold-launcher-linux-amd64-wayland.tar.gz",
	}
	for _, raw := range valid {
		if !hasReleaseURLPrefix(raw, releaseDownloadPfx) {
			t.Errorf("expected %q to match %q", raw, releaseDownloadPfx)
		}
	}
	invalid := []string{
		"http://github.com/Synthtrash/ebonhold-linux-patcher/releases/download/v2.3.1/a.tar.gz",
		"https://user@github.com/Synthtrash/ebonhold-linux-patcher/releases/download/v2.3.1/a.tar.gz",
		"https://github.com.evil.example/Synthtrash/ebonhold-linux-patcher/releases/download/v2.3.1/a.tar.gz",
		"https://github.com/other/ebonhold-linux-patcher/releases/download/v2.3.1/a.tar.gz",
	}
	for _, raw := range invalid {
		if hasReleaseURLPrefix(raw, releaseDownloadPfx) {
			t.Errorf("expected %q to be rejected", raw)
		}
	}
}

func TestAllowedReleaseRedirectHost(t *testing.T) {
	allowed := []string{
		"github.com",
		"api.github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
	}
	for _, host := range allowed {
		if !allowedReleaseRedirectHost(host, "") {
			t.Errorf("expected %q to be allowed", host)
		}
	}
	denied := []string{
		"",
		"evil.example",
		"githubusercontent.com",
		".githubusercontent.com",
		"github.com.evil.example",
		"evilgithubusercontent.com",
	}
	for _, host := range denied {
		if allowedReleaseRedirectHost(host, "") {
			t.Errorf("expected %q to be denied", host)
		}
	}
}

func makeTarGz(t *testing.T, name string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0755,
		Size:     int64(len(payload)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReleaseSignatureRoundTripAndTamperChecks(t *testing.T) {
	pubB64, privB64, err := GenerateReleaseKeypair()
	if err != nil {
		t.Fatal(err)
	}
	pubKey, err := ParseReleasePublicKey(pubB64)
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "ebonhold-launcher-linux-amd64-wayland.tar.gz")
	if err := os.WriteFile(archivePath, []byte("release-archive-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	sigB64, digest, err := SignReleaseArchive(privB64, "v2.2.0", archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReleaseSignature(pubKey, "v2.2.0", filepath.Base(archivePath), digest, sigB64); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	// Version tag replay must fail.
	if err := VerifyReleaseSignature(pubKey, "v2.3.0", filepath.Base(archivePath), digest, sigB64); err == nil {
		t.Fatal("expected version mismatch to fail signature verification")
	}
	// Cross-backend asset swap must fail.
	if err := VerifyReleaseSignature(pubKey, "v2.2.0", "ebonhold-launcher-linux-amd64.tar.gz", digest, sigB64); err == nil {
		t.Fatal("expected asset name swap to fail signature verification")
	}
	// Digest mismatch must fail.
	if err := VerifyReleaseSignature(pubKey, "v2.2.0", filepath.Base(archivePath), strings.Repeat("a", 64), sigB64); err == nil {
		t.Fatal("expected digest mismatch to fail signature verification")
	}
	// Wrong key must fail.
	otherPubB64, _, err := GenerateReleaseKeypair()
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _ := ParseReleasePublicKey(otherPubB64)
	if err := VerifyReleaseSignature(otherPub, "v2.2.0", filepath.Base(archivePath), digest, sigB64); err == nil {
		t.Fatal("expected wrong public key to fail signature verification")
	}
}

func TestSelfUpdateFailsClosedWithoutEmbeddedPublicKey(t *testing.T) {
	if !ReleaseSignatureConfigured() {
		t.Fatal("expected embedded release public key to be valid by default")
	}
	prev := releasePublicKeyB64
	releasePublicKeyB64 = ""
	t.Cleanup(func() { releasePublicKeyB64 = prev })

	if ReleaseSignatureConfigured() {
		t.Fatal("expected empty key to report unconfigured")
	}
	info := ReleaseInfo{
		Version:   "v2.2.0",
		AssetName: "ebonhold-launcher-linux-amd64-wayland.tar.gz",
		AssetURL:  releaseDownloadPfx + "v2.2.0/ebonhold-launcher-linux-amd64-wayland.tar.gz",
		SHA256URL: releaseDownloadPfx + "v2.2.0/ebonhold-launcher-linux-amd64-wayland.tar.gz.sha256",
		SigURL:    releaseDownloadPfx + "v2.2.0/ebonhold-launcher-linux-amd64-wayland.tar.gz.sig",
	}
	if _, err := SelfUpdate(context.Background(), info, "/nonexistent", nil); err == nil || !strings.Contains(err.Error(), "signing key") {
		t.Fatalf("expected missing signing key error, got %v", err)
	}
}

func TestSelfUpdateVerifiesSignatureSHA256RedirectsAndReplacesBinary(t *testing.T) {
	const assetName = "ebonhold-launcher-linux-amd64-wayland.tar.gz"
	const binaryName = "ebonhold-launcher-linux-amd64-wayland"
	newBinary := []byte("#!/bin/sh\necho new-version\n")
	archive := makeTarGz(t, binaryName, newBinary)
	sum := sha256.Sum256(archive)
	digestHex := hex.EncodeToString(sum[:])
	shaText := fmt.Sprintf("%s  %s\n", digestHex, assetName)

	pubB64, privB64, err := GenerateReleaseKeypair()
	if err != nil {
		t.Fatal(err)
	}
	pubKey, err := ParseReleasePublicKey(pubB64)
	if err != nil {
		t.Fatal(err)
	}
	privKey, err := ParseReleasePrivateKey(privB64)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := ReleaseSigningPayload("v2.2.0", assetName, digestHex)
	if err != nil {
		t.Fatal(err)
	}
	validSig := base64.StdEncoding.EncodeToString(ed25519.Sign(privKey, payload))
	badSigBytes := ed25519.Sign(privKey, payload)
	badSigBytes[0] ^= 0xff
	tamperedSig := base64.StdEncoding.EncodeToString(badSigBytes)

	var (
		serveTamperedArchive bool
		serveBadSig          bool
		redirectToForeign    bool
		archiveDownloads     int
	)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + assetName:
			archiveDownloads++
			if redirectToForeign {
				http.Redirect(w, r, "https://evil.example/payload.tar.gz", http.StatusFound)
				return
			}
			if serveTamperedArchive {
				_, _ = w.Write([]byte("tampered-archive-payload"))
				return
			}
			_, _ = w.Write(archive)
		case "/" + assetName + ".sha256":
			_, _ = w.Write([]byte(shaText))
		case "/" + assetName + ".sig":
			if serveBadSig {
				_, _ = w.Write([]byte(tamperedSig + "\n"))
				return
			}
			_, _ = w.Write([]byte(validSig + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	parsedServer, _ := url.Parse(server.URL)
	serverHost := parsedServer.Hostname()

	dir := t.TempDir()
	realExe := filepath.Join(dir, binaryName)
	if err := os.WriteFile(realExe, []byte("old-binary"), 0755); err != nil {
		t.Fatal(err)
	}
	symlinkExe := filepath.Join(dir, "ebonhold-launcher")
	if err := os.Symlink(realExe, symlinkExe); err != nil {
		t.Fatal(err)
	}

	info := ReleaseInfo{
		Version:   "v2.2.0",
		AssetName: assetName,
		AssetURL:  server.URL + "/" + assetName,
		SHA256URL: server.URL + "/" + assetName + ".sha256",
		SigURL:    server.URL + "/" + assetName + ".sig",
	}

	// Tampered signature fails BEFORE downloading the archive.
	serveBadSig = true
	if _, err := selfUpdate(context.Background(), server.Client(), pubKey, serverHost, info, symlinkExe, nil); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("expected signature verification error, got %v", err)
	}
	if archiveDownloads != 0 {
		t.Fatalf("bad signature should reject before downloading archive, got %d downloads", archiveDownloads)
	}
	serveBadSig = false

	// Version replay (signed for v2.2.0, claimed as v2.9.0) fails before download.
	replayInfo := info
	replayInfo.Version = "v2.9.0"
	if _, err := selfUpdate(context.Background(), server.Client(), pubKey, serverHost, replayInfo, symlinkExe, nil); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("expected version replay to fail signature check, got %v", err)
	}
	if archiveDownloads != 0 {
		t.Fatalf("version replay should reject before downloading archive, got %d downloads", archiveDownloads)
	}

	// Redirect to untrusted host must be blocked.
	redirectToForeign = true
	if _, err := selfUpdate(context.Background(), server.Client(), pubKey, serverHost, info, symlinkExe, nil); err == nil {
		t.Fatal("expected redirect to untrusted host to fail")
	}
	redirectToForeign = false

	// Tampered archive bytes fail SHA-256 check and leave existing executable untouched.
	serveTamperedArchive = true
	if _, err := selfUpdate(context.Background(), server.Client(), pubKey, serverHost, info, symlinkExe, nil); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
	if got, _ := os.ReadFile(realExe); string(got) != "old-binary" {
		t.Fatalf("checksum mismatch modified binary: %q", got)
	}
	serveTamperedArchive = false

	// Valid signature + checksum replaces symlink target atomically via pinned dirfd.
	var sawProgress bool
	updatedPath, err := selfUpdate(context.Background(), server.Client(), pubKey, serverHost, info, symlinkExe, func(written, _ int64) {
		if written > 0 {
			sawProgress = true
		}
	})
	if err != nil {
		t.Fatalf("selfUpdate failed: %v", err)
	}
	if updatedPath != realExe || !sawProgress {
		t.Fatalf("updatedPath=%q sawProgress=%v", updatedPath, sawProgress)
	}
	if got, err := os.ReadFile(realExe); err != nil || !bytes.Equal(got, newBinary) {
		t.Fatalf("replaced binary = %q, %v", got, err)
	}
	// Ensure no leftover staging directories or lock files remain.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected only binary and symlink in dir, got %d entries", len(entries))
	}
}

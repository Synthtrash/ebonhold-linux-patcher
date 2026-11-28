package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func TestSignReleaseCLIRoundTrip(t *testing.T) {
	pubB64, privB64, err := launcher.GenerateReleaseKeypair()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "ebonhold-launcher-linux-amd64-wayland.tar.gz")
	if err := os.WriteFile(archivePath, []byte("test-archive-contents"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELEASE_SIGNING_KEY", privB64)
	if err := run([]string{"sign", "v2.5.0", archivePath}); err != nil {
		t.Fatalf("sign failed: %v", err)
	}
	sigPath := archivePath + ".sig"
	if err := run([]string{"verify", pubB64, "v2.5.0", archivePath, sigPath}); err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if err := run([]string{"verify", pubB64, "v2.5.1", archivePath, sigPath}); err == nil {
		t.Fatal("expected verify to fail on mismatched version")
	}
	if err := run([]string{"pubkey"}); err != nil {
		t.Fatalf("pubkey failed: %v", err)
	}
}

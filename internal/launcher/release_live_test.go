//go:build live_release_test

package launcher

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiveGitHubReleaseSelfUpdate(t *testing.T) {
	expectedTag := strings.TrimSpace(os.Getenv("EXPECTED_RELEASE_TAG"))
	for _, tc := range []struct {
		name    string
		wayland bool
	}{
		{name: "x11", wayland: false},
		{name: "wayland", wayland: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info, ok := CheckLatestRelease(context.Background(), "v0.0.1", tc.wayland)
			if !ok {
				t.Fatal("CheckLatestRelease returned no update against live GitHub Releases")
			}
			if expectedTag != "" && info.Version != expectedTag {
				t.Fatalf("latest GitHub release = %q, want %q", info.Version, expectedTag)
			}
			if info.AssetURL == "" || info.SHA256URL == "" || info.SigURL == "" {
				t.Fatalf("live release is missing signed self-update assets: %+v", info)
			}

			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			exePath := filepath.Join(dir, strings.TrimSuffix(ExpectedReleaseAssetName(tc.wayland), ".tar.gz"))
			if err := os.WriteFile(exePath, []byte("placeholder"), 0755); err != nil {
				t.Fatal(err)
			}

			updatedPath, err := SelfUpdate(context.Background(), info, exePath, nil)
			if err != nil {
				t.Fatalf("live SelfUpdate failed: %v", err)
			}
			if updatedPath != exePath {
				t.Fatalf("updatedPath = %q, want %q", updatedPath, exePath)
			}

			out, err := exec.Command(updatedPath, "--version").Output()
			if err != nil {
				var stderr []byte
				if exitErr, ok := err.(*exec.ExitError); ok {
					stderr = exitErr.Stderr
				}
				t.Fatalf("updated binary --version failed: %v (%s)", err, stderr)
			}
			wantVersion := "ebonhold-launcher " + info.Version
			if got := strings.TrimSpace(string(out)); got != wantVersion {
				t.Fatalf("updated binary --version = %q, want %q", got, wantVersion)
			}
		})
	}
}

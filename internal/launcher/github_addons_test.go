package launcher

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEmbeddedGitHubAddonCatalogIncludesCuratedRepos(t *testing.T) {
	entries, err := EmbeddedGitHubAddonCatalog()
	if err != nil {
		t.Fatalf("EmbeddedGitHubAddonCatalog() error = %v", err)
	}
	want := map[string]string{
		"trashed": "Synthtrash/Trashed",
		"ebonapi": "Siphelis/EbonAPI",
	}
	for _, entry := range entries {
		if want[entry.ID] == entry.Repo {
			delete(want, entry.ID)
		}
	}
	if len(want) != 0 {
		t.Fatalf("embedded catalog missing curated repos %v (got %+v)", want, entries)
	}
}

func TestGitHubAddonsCheckInstallUpdateAndRemove(t *testing.T) {
	root := t.TempDir()
	releaseTag := "v1.4.0"
	releasePublished := "2026-12-28T16:22:00Z"
	releaseZip := makeTestZip(t, map[string]string{
		"Trashed/Trashed.toc": "## Title: Trashed!\n",
		"Trashed/Core.lua":    "return 'v1.4.0'\n",
	})
	sourceZip := makeTestZip(t, map[string]string{
		"Synthtrash-SourceAddon-abc123/README.md":               "# ignored\n",
		"Synthtrash-SourceAddon-abc123/SourceAddon/Source.toc":  "## Title: SourceAddon\n",
		"Synthtrash-SourceAddon-abc123/SourceAddon/Main.lua":    "return true\n",
	})

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			_ = json.NewEncoder(w).Encode(GitHubAddonCatalog{
				SchemaVersion: 1,
				Addons: []GitHubAddonEntry{
					{
						ID:           "trashed",
						Name:         "Trashed! Combat Analysis",
						Author:       "Synthtrash",
						Repo:         "Synthtrash/Trashed",
						AssetPattern: "Trashed-*.zip",
						Folders:      []string{"Trashed"},
					},
					{
						ID:      "source-addon",
						Name:    "Source Addon",
						Author:  "Synthtrash",
						Repo:    "Synthtrash/SourceAddon",
						Folders: []string{"SourceAddon"},
					},
				},
			})
		case "/repos/Synthtrash/Trashed/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     releaseTag,
				"published_at": releasePublished,
				"assets": []map[string]any{
					{
						"name":                 "Trashed-" + releaseTag + ".zip",
						"size":                 len(releaseZip),
						"browser_download_url": srv.URL + "/downloads/trashed.zip",
					},
				},
			})
		case "/downloads/trashed.zip":
			_, _ = w.Write(releaseZip)
		case "/repos/Synthtrash/SourceAddon/releases/latest":
			http.NotFound(w, r)
		case "/repos/Synthtrash/SourceAddon/zipball":
			_, _ = w.Write(sourceZip)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewGitHubAddonClientForTest(srv.URL+"/catalog.json", srv.URL, srv.Client())
	manager := NewAddonManager(nil, root)

	// Initial check: neither addon installed.
	statuses, err := manager.CheckGitHub(context.Background(), client)
	if err != nil {
		t.Fatalf("CheckGitHub() error = %v", err)
	}
	if len(statuses) != 2 {
		t.Fatalf("got %d statuses, want 2", len(statuses))
	}
	for _, st := range statuses {
		if st.State != "NOT INSTALLED" {
			t.Fatalf("%s state = %q, want NOT INSTALLED", st.Addon.Slug, st.State)
		}
	}

	// Install both release-asset zip and source zipball.
	if err := manager.InstallGitHub(context.Background(), client, []string{"trashed", "source-addon"}); err != nil {
		t.Fatalf("InstallGitHub() error = %v", err)
	}
	gotCore, err := os.ReadFile(filepath.Join(root, "Interface", "AddOns", "Trashed", "Core.lua"))
	if err != nil || !strings.Contains(string(gotCore), "v1.4.0") {
		t.Fatalf("Trashed/Core.lua = %q, err = %v", gotCore, err)
	}
	if _, err := os.Stat(filepath.Join(root, "Interface", "AddOns", "SourceAddon", "Source.toc")); err != nil {
		t.Fatalf("SourceAddon/Source.toc missing after zipball strip: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Interface", "AddOns", "README.md")); !os.IsNotExist(err) {
		t.Fatalf("repo-level README.md should not be extracted into AddOns")
	}

	// Re-check: both current.
	statuses, err = manager.CheckGitHub(context.Background(), client)
	if err != nil {
		t.Fatalf("CheckGitHub() after install error = %v", err)
	}
	for _, st := range statuses {
		if st.State != "CURRENT" {
			t.Fatalf("%s state = %q, want CURRENT", st.Addon.Slug, st.State)
		}
	}

	// Bump release version -> detects UPDATE AVAILABLE and upgrades cleanly.
	releaseTag = "v1.4.1"
	releasePublished = "2026-12-31T20:00:00Z"
	releaseZip = makeTestZip(t, map[string]string{
		"Trashed/Trashed.toc": "## Title: Trashed!\n",
		"Trashed/Core.lua":    "return 'v1.4.1'\n",
	})
	statuses, err = manager.CheckGitHub(context.Background(), client)
	if err != nil {
		t.Fatalf("CheckGitHub() after bump error = %v", err)
	}
	for _, st := range statuses {
		if st.Addon.Slug == "trashed" && st.State != "UPDATE AVAILABLE" {
			t.Fatalf("trashed state after bump = %q, want UPDATE AVAILABLE", st.State)
		}
	}
	if err := manager.InstallGitHub(context.Background(), client, []string{"trashed"}); err != nil {
		t.Fatalf("InstallGitHub() upgrade error = %v", err)
	}
	gotCore, err = os.ReadFile(filepath.Join(root, "Interface", "AddOns", "Trashed", "Core.lua"))
	if err != nil || !strings.Contains(string(gotCore), "v1.4.1") {
		t.Fatalf("upgraded Trashed/Core.lua = %q, err = %v", gotCore, err)
	}

	// Remove moves folder to .ebonhold-removed-addons and clears managed state.
	msgs, err := manager.RemoveGitHub([]string{"trashed"})
	if err != nil {
		t.Fatalf("RemoveGitHub() error = %v", err)
	}
	if len(msgs) == 0 {
		t.Fatal("expected restore location messages from RemoveGitHub")
	}
	if _, err := os.Stat(filepath.Join(root, "Interface", "AddOns", "Trashed")); !os.IsNotExist(err) {
		t.Fatalf("Trashed folder still present after RemoveGitHub")
	}
	installed, err := manager.InstalledGitHub()
	if err != nil || len(installed) != 1 || installed[0].Addon.Slug != "source-addon" {
		t.Fatalf("InstalledGitHub() after remove = %+v, err = %v", installed, err)
	}
}

func TestGitHubAddonsFallbackToEmbeddedWhenRemoteFails(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	client := NewGitHubAddonClientForTest(srv.URL+"/catalog.json", srv.URL, srv.Client())
	entries, err := client.FetchCatalog(context.Background())
	if err != nil {
		t.Fatalf("FetchCatalog() fallback error = %v", err)
	}
	if len(entries) == 0 || entries[0].ID != "ebonapi" {
		t.Fatalf("expected embedded fallback catalog, got %+v", entries)
	}
}

func TestCustomGitHubAddonParseMultiFolderAndZipballFilter(t *testing.T) {
	cases := map[string]string{
		"ExampleDev/MultiSuite":                                 "ExampleDev/MultiSuite",
		"https://github.com/ExampleDev/MultiSuite/releases/latest": "ExampleDev/MultiSuite",
		"https://github.com/Synthtrash/Trashed.git":             "Synthtrash/Trashed",
	}
	for input, want := range cases {
		got, err := ParseGitHubRepoInput(input)
		if err != nil || got != want {
			t.Fatalf("ParseGitHubRepoInput(%q) = (%q, %v), want (%q, nil)", input, got, err, want)
		}
	}
	if _, err := ParseGitHubRepoInput("https://example.com/owner/repo"); err == nil {
		t.Fatal("expected non-GitHub URL to be rejected")
	}

	var prefs Preferences
	custom, err := prefs.AddCustomGitHubAddon("https://github.com/PlayerOne/CustomSuite/releases/latest", "Custom Suite")
	if err != nil {
		t.Fatalf("AddCustomGitHubAddon() error = %v", err)
	}
	if !custom.Custom || custom.Repo != "PlayerOne/CustomSuite" {
		t.Fatalf("unexpected custom entry: %+v", custom)
	}

	root := t.TempDir()
	suiteZip := makeTestZip(t, map[string]string{
		"SuiteCore/SuiteCore.toc":               "## Title: SuiteCore\n",
		"SuiteCore-Bars/SuiteCore-Bars.toc":     "## Title: Bars\n",
		"SuiteCore-Tabs/SuiteCore-Tabs.toc":     "## Title: Tabs\n",
	})
	customZip := makeTestZip(t, map[string]string{
		"PlayerOne-CustomSuite-deadbeef/.github/workflows/ci.yml": "name: ci\n",
		"PlayerOne-CustomSuite-deadbeef/docs/README.md":           "# docs\n",
		"PlayerOne-CustomSuite-deadbeef/CustomCore/CustomCore.toc": "## Title: CustomCore\n",
		"PlayerOne-CustomSuite-deadbeef/CustomCore/Main.lua":      "return 1\n",
	})

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			_ = json.NewEncoder(w).Encode(GitHubAddonCatalog{
				SchemaVersion: 1,
				Addons: []GitHubAddonEntry{
					{ID: "multisuite", Name: "MultiSuite", Author: "ExampleDev", Repo: "ExampleDev/MultiSuite", AssetPattern: "MultiSuite-*.zip"},
				},
			})
		case "/repos/ExampleDev/MultiSuite/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v3.4.0",
				"published_at": "2026-12-29T20:18:35Z",
				"assets": []map[string]any{
					{"name": "MultiSuite-3.4.0.zip", "size": len(suiteZip), "browser_download_url": srv.URL + "/dl/multisuite.zip"},
				},
			})
		case "/dl/multisuite.zip":
			_, _ = w.Write(suiteZip)
		case "/repos/PlayerOne/CustomSuite/releases/latest":
			http.NotFound(w, r)
		case "/repos/PlayerOne/CustomSuite/zipball":
			_, _ = w.Write(customZip)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewGitHubAddonClientForTest(srv.URL+"/catalog.json", srv.URL, srv.Client())
	manager := NewAddonManager(nil, root)

	if err := manager.InstallGitHub(context.Background(), client, []string{"multisuite", custom.ID}, prefs.CustomGitHubAddons...); err != nil {
		t.Fatalf("InstallGitHub() error = %v", err)
	}
	for _, folder := range []string{"SuiteCore", "SuiteCore-Bars", "SuiteCore-Tabs", "CustomCore"} {
		if _, err := os.Stat(filepath.Join(root, "Interface", "AddOns", folder)); err != nil {
			t.Fatalf("expected addon folder %s to be installed: %v", folder, err)
		}
	}
	for _, unwanted := range []string{".github", "docs"} {
		if _, err := os.Stat(filepath.Join(root, "Interface", "AddOns", unwanted)); !os.IsNotExist(err) {
			t.Fatalf("non-addon repo folder %s should not be extracted into AddOns", unwanted)
		}
	}
	if !prefs.RemoveCustomGitHubAddon(custom.ID) || len(prefs.CustomGitHubAddons) != 0 {
		t.Fatalf("RemoveCustomGitHubAddon() did not clear custom list: %+v", prefs.CustomGitHubAddons)
	}
}

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func TestAddonsViewCategoriesFilterServerCuratedAndUserAdded(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			_ = json.NewEncoder(w).Encode(launcher.GitHubAddonCatalog{
				SchemaVersion: 1,
				Addons: []launcher.GitHubAddonEntry{
					{ID: "trashed", Name: "Trashed! Combat Analysis", Author: "Synthtrash", Repo: "Synthtrash/Trashed"},
				},
			})
		case "/repos/Synthtrash/Trashed/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v1.4.0",
				"published_at": "2026-12-28T16:22:00Z",
				"zipball_url":  "https://api.github.com/repos/Synthtrash/Trashed/zipball/v1.4.0",
			})
		case "/repos/PlayerOne/MyAddon/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v1.0.0",
				"published_at": "2026-12-30T10:00:00Z",
				"zipball_url":  "https://api.github.com/repos/PlayerOne/MyAddon/zipball/v1.0.0",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prev := githubAddonClientOverride
	githubAddonClientOverride = launcher.NewGitHubAddonClientForTest(srv.URL+"/catalog.json", srv.URL, srv.Client())
	defer func() { githubAddonClientOverride = prev }()

	api := &catalogTestAPI{windowTestAPI: windowTestAPI{statusTestAPI: statusTestAPI{token: "test-token"}}}
	w, driver, _ := openTestWindowWithToken(t, api, nil, api.token, nil)

	tapButton(t, w.Content(), "Add-ons")

	waitListLen := func(want int, label string) {
		t.Helper()
		driver.until(t, label, func() bool {
			l, ok := findControl(w.Content(), func(l *widget.List) bool { return l.Length() == want })
			return ok && l != nil
		})
	}

	// Initially: 2 official (Server owners) + 1 curated (Trashed) = 3.
	waitListLen(3, "3 add-ons before adding custom repo")

	// Add a custom GitHub repo via the Add… modal.
	tapButton(t, w.Content(), "Add…")
	overlay := w.Canvas().Overlays().Top()
	if overlay == nil {
		t.Fatal("Add GitHub repo dialog did not open")
	}
	repoEntry, ok := findControl(overlay, func(e *widget.Entry) bool {
		return e.PlaceHolder == "https://github.com/owner/repo or owner/repo"
	})
	if !ok {
		t.Fatal("GitHub repository entry not found in dialog")
	}
	nameEntry, ok := findControl(overlay, func(e *widget.Entry) bool {
		return e.PlaceHolder == "Optional display name"
	})
	if !ok {
		t.Fatal("Optional display name entry not found in dialog")
	}
	repoEntry.SetText("https://github.com/PlayerOne/MyAddon/releases/latest")
	nameEntry.SetText("My Custom Addon")
	tapButton(t, overlay, "Add")

	// Now All = 2 Server owners + 1 Curated + 1 User added = 4.
	waitListLen(4, "all 4 add-ons across 3 categories")

	tapButton(t, w.Content(), "Server owners")
	waitListLen(2, "2 Server owners add-ons")

	tapButton(t, w.Content(), "Curated")
	waitListLen(1, "1 Curated GitHub add-on")

	tapButton(t, w.Content(), "User added")
	waitListLen(1, "1 User added GitHub add-on")

	tapButton(t, w.Content(), "All")
	waitListLen(4, "all 4 add-ons restored")
}

func TestRefreshCatalogKeepsCachedRowsAndShowsProgressBar(t *testing.T) {
	var blockNext atomic.Bool
	var startOnce sync.Once
	var releaseOnce sync.Once
	refreshStarted := make(chan struct{})
	releaseRefresh := make(chan struct{})
	defer releaseOnce.Do(func() { close(releaseRefresh) })
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			if blockNext.Load() {
				startOnce.Do(func() { close(refreshStarted) })
				<-releaseRefresh
			}
			_ = json.NewEncoder(w).Encode(launcher.GitHubAddonCatalog{
				SchemaVersion: 1,
				Addons: []launcher.GitHubAddonEntry{
					{ID: "trashed", Name: "Trashed! Combat Analysis", Author: "Synthtrash", Repo: "Synthtrash/Trashed"},
				},
			})
		case "/repos/Synthtrash/Trashed/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v1.4.0",
				"published_at": "2026-12-28T16:22:00Z",
				"zipball_url":  "https://api.github.com/repos/Synthtrash/Trashed/zipball/v1.4.0",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prev := githubAddonClientOverride
	githubAddonClientOverride = launcher.NewGitHubAddonClientForTest(srv.URL+"/catalog.json", srv.URL, srv.Client())
	defer func() { githubAddonClientOverride = prev }()

	api := &catalogTestAPI{windowTestAPI: windowTestAPI{statusTestAPI: statusTestAPI{token: "test-token"}}}
	w, driver, _ := openTestWindowWithToken(t, api, nil, api.token, nil)

	tapButton(t, w.Content(), "Add-ons")
	driver.until(t, "initial 3 add-ons loaded", func() bool {
		l, ok := findControl(w.Content(), func(l *widget.List) bool { return l.Length() == 3 })
		return ok && l != nil
	})
	driver.until(t, "progress bar hidden after initial load", func() bool {
		_, ok := findControl(w.Content(), func(*widget.ProgressBar) bool { return true })
		return !ok
	})

	// Trigger refresh and wait until the GitHub catalog fetch is in flight.
	blockNext.Store(true)
	tapButton(t, w.Content(), "Refresh catalog")
	<-refreshStarted

	// Cached rows must stay visible AND the progress bar must replace the Refresh button while refreshing.
	driver.until(t, "progress bar visible during refresh", func() bool {
		_, ok := findControl(w.Content(), func(*widget.ProgressBar) bool { return true })
		return ok
	})
	if _, ok := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Refresh catalog" }); ok {
		t.Fatal("Refresh catalog button should be replaced by progress bar during refresh")
	}
	if _, ok := findControl(w.Content(), func(l *widget.List) bool { return l.Length() == 3 }); !ok {
		t.Fatal("cached add-on rows disappeared during refresh")
	}
	if _, ok := findControl(w.Content(), func(l *widget.Label) bool { return l.Text == "No catalog add-ons found." }); ok {
		t.Fatal("empty placeholder should not appear while cached rows are refreshing")
	}

	// Unblock refresh and confirm the progress bar hides cleanly and Refresh catalog returns.
	releaseOnce.Do(func() { close(releaseRefresh) })
	driver.until(t, "progress bar hidden after refresh completes", func() bool {
		_, ok := findControl(w.Content(), func(*widget.ProgressBar) bool { return true })
		return !ok
	})
	if _, ok := findControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Refresh catalog" }); !ok {
		t.Fatal("Refresh catalog button did not return after refresh completed")
	}
	if _, ok := findControl(w.Content(), func(l *widget.List) bool { return l.Length() == 3 }); !ok {
		t.Fatal("add-on rows missing after refresh completed")
	}
}

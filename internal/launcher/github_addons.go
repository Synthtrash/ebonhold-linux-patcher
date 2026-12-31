package launcher

import (
	"archive/zip"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	AddonSourceOfficial = "official"
	AddonSourceGitHub   = "github"

	// DefaultGitHubCatalogURL points at the single updatable GitHub catalog file
	// in this repository so new addons can be added without releasing a new binary.
	DefaultGitHubCatalogURL = "https://raw.githubusercontent.com/Synthtrash/ebonhold-linux-patcher/main/internal/launcher/github_addons.json"
	defaultGitHubAPIBase    = "https://api.github.com"

	maxGitHubCatalogBytes  = 1 << 20
	maxGitHubReleaseBytes  = 2 << 20
	maxGitHubAddonZipBytes = 128 << 20
	maxGitHubUnpackedBytes = 512 << 20
	maxGitHubZipEntries    = 20000
)

//go:embed github_addons.json
var embeddedGitHubAddonsJSON []byte

type GitHubAddonCatalog struct {
	SchemaVersion int                `json:"schema_version"`
	Addons        []GitHubAddonEntry `json:"addons"`
}

type GitHubAddonEntry struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Author       string   `json:"author,omitempty"`
	Repo         string   `json:"repo"`
	Description  string   `json:"description,omitempty"`
	AssetPattern string   `json:"asset_pattern,omitempty"`
	Folders      []string `json:"folders,omitempty"`
	Custom       bool     `json:"custom,omitempty"`
}

// ParseGitHubRepoInput normalizes "owner/repo", "https://github.com/owner/repo",
// "https://github.com/owner/repo.git", or ".../releases/latest" into "owner/repo".
func ParseGitHubRepoInput(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("enter a GitHub repository (owner/repo or https://github.com/owner/repo)")
	}
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
			return "", errors.New("enter a valid GitHub repository URL or owner/repo")
		}
		host := strings.ToLower(u.Hostname())
		if host != "github.com" && host != "www.github.com" {
			return "", errors.New("only github.com repositories are supported")
		}
		trimmed = strings.TrimPrefix(u.Path, "/")
	} else {
		trimmed = strings.TrimPrefix(trimmed, "github.com/")
		trimmed = strings.TrimPrefix(trimmed, "www.github.com/")
	}
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) < 2 {
		return "", errors.New("enter a GitHub repository as owner/repo")
	}
	owner := parts[0]
	repo := strings.TrimSuffix(parts[1], ".git")
	full := owner + "/" + repo
	if !validGitHubRepo(full) {
		return "", fmt.Errorf("invalid GitHub repository %q", full)
	}
	return full, nil
}

// CustomGitHubAddonEntry builds a validated user-added GitHub add-on entry.
func CustomGitHubAddonEntry(rawRepo, displayName string) (GitHubAddonEntry, error) {
	repo, err := ParseGitHubRepoInput(rawRepo)
	if err != nil {
		return GitHubAddonEntry{}, err
	}
	owner, namePart, _ := strings.Cut(repo, "/")
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = namePart
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r < 32 || r == 127 }) {
		return GitHubAddonEntry{}, errors.New("add-on name contains invalid characters")
	}
	slug := makeCustomGitHubSlug(owner, namePart)
	return GitHubAddonEntry{
		ID:     slug,
		Name:   name,
		Author: owner,
		Repo:   repo,
		Custom: true,
	}, nil
}

func makeCustomGitHubSlug(owner, repo string) string {
	var b strings.Builder
	b.WriteString("custom-")
	writeClean := func(s string) {
		for _, r := range strings.ToLower(s) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
				b.WriteRune(r)
			} else {
				b.WriteByte('-')
			}
		}
	}
	writeClean(owner)
	b.WriteByte('-')
	writeClean(repo)
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// MergeGitHubAddons combines curated and user-added GitHub add-ons, preferring
// curated entries when both reference the same repository.
func MergeGitHubAddons(curated, custom []GitHubAddonEntry) []GitHubAddonEntry {
	seenID := make(map[string]bool, len(curated)+len(custom))
	seenRepo := make(map[string]bool, len(curated)+len(custom))
	out := make([]GitHubAddonEntry, 0, len(curated)+len(custom))
	for _, entry := range curated {
		seenID[entry.ID] = true
		seenRepo[strings.ToLower(entry.Repo)] = true
		out = append(out, entry)
	}
	for _, entry := range custom {
		normalized, err := CustomGitHubAddonEntry(entry.Repo, entry.Name)
		if err != nil {
			continue
		}
		if entry.ID != "" && validGitHubSlug(entry.ID) {
			normalized.ID = entry.ID
		}
		normalized.Description = strings.TrimSpace(entry.Description)
		normalized.AssetPattern = strings.TrimSpace(entry.AssetPattern)
		if seenID[normalized.ID] || seenRepo[strings.ToLower(normalized.Repo)] {
			continue
		}
		seenID[normalized.ID] = true
		seenRepo[strings.ToLower(normalized.Repo)] = true
		out = append(out, normalized)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// AddCustomGitHubAddon validates and adds a custom GitHub add-on to preferences.
func (p *Preferences) AddCustomGitHubAddon(rawRepo, displayName string) (GitHubAddonEntry, error) {
	entry, err := CustomGitHubAddonEntry(rawRepo, displayName)
	if err != nil {
		return GitHubAddonEntry{}, err
	}
	for _, existing := range p.CustomGitHubAddons {
		if strings.EqualFold(existing.Repo, entry.Repo) {
			return GitHubAddonEntry{}, fmt.Errorf("%s is already in your GitHub add-on list", entry.Repo)
		}
	}
	p.CustomGitHubAddons = append(p.CustomGitHubAddons, entry)
	return entry, nil
}

// RemoveCustomGitHubAddon removes a user-added GitHub add-on from preferences by slug or repo.
func (p *Preferences) RemoveCustomGitHubAddon(slugOrRepo string) bool {
	want := strings.ToLower(strings.TrimSpace(slugOrRepo))
	if want == "" {
		return false
	}
	filtered := p.CustomGitHubAddons[:0]
	removed := false
	for _, entry := range p.CustomGitHubAddons {
		if strings.ToLower(entry.ID) == want || strings.ToLower(entry.Repo) == want {
			removed = true
			continue
		}
		filtered = append(filtered, entry)
	}
	p.CustomGitHubAddons = filtered
	return removed
}

type GitHubRelease struct {
	Tag         string
	PublishedAt string
	DownloadURL string
	SizeBytes   int64
}

type GitHubAddonClient struct {
	catalogURL    string
	apiBaseURL    string
	client        *http.Client
	allowLoopback bool
}

func NewDefaultGitHubAddonClient() *GitHubAddonClient {
	catalogURL := DefaultGitHubCatalogURL
	if override := strings.TrimSpace(os.Getenv("EBONHOLD_GITHUB_ADDONS_URL")); override != "" && validGitHubURL(override, false) {
		catalogURL = override
	}
	return newGitHubAddonClient(catalogURL, defaultGitHubAPIBase, &http.Client{Timeout: 20 * time.Second}, false)
}

func NewGitHubAddonClientForTest(catalogURL, apiBaseURL string, client *http.Client) *GitHubAddonClient {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return newGitHubAddonClient(catalogURL, strings.TrimRight(apiBaseURL, "/"), client, true)
}

func newGitHubAddonClient(catalogURL, apiBaseURL string, client *http.Client, allowLoopback bool) *GitHubAddonClient {
	copied := *client
	copied.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 6 {
			return errors.New("too many redirects")
		}
		if !validGitHubURL(req.URL.String(), allowLoopback) {
			return errors.New("redirect target is not an allowed GitHub HTTPS host")
		}
		return nil
	}
	return &GitHubAddonClient{
		catalogURL:    catalogURL,
		apiBaseURL:    apiBaseURL,
		client:        &copied,
		allowLoopback: allowLoopback,
	}
}

func EmbeddedGitHubAddonCatalog() ([]GitHubAddonEntry, error) {
	return parseGitHubAddonCatalog(embeddedGitHubAddonsJSON)
}

// FetchCatalog loads the latest updatable GitHub add-on catalog from GitHub,
// falling back to the embedded catalog if the remote list cannot be reached.
func (c *GitHubAddonClient) FetchCatalog(ctx context.Context) ([]GitHubAddonEntry, error) {
	if c != nil && c.catalogURL != "" && validGitHubURL(c.catalogURL, c.allowLoopback) {
		fetchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		data, err := c.getBytes(fetchCtx, c.catalogURL, "application/json", maxGitHubCatalogBytes)
		if err == nil {
			if entries, parseErr := parseGitHubAddonCatalog(data); parseErr == nil {
				return entries, nil
			}
		}
	}
	return EmbeddedGitHubAddonCatalog()
}

func parseGitHubAddonCatalog(data []byte) ([]GitHubAddonEntry, error) {
	var catalog GitHubAddonCatalog
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, err
	}
	if catalog.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported GitHub add-on catalog schema %d", catalog.SchemaVersion)
	}
	seen := make(map[string]bool, len(catalog.Addons))
	out := make([]GitHubAddonEntry, 0, len(catalog.Addons))
	for _, entry := range catalog.Addons {
		entry.ID = strings.ToLower(strings.TrimSpace(entry.ID))
		entry.Name = strings.TrimSpace(entry.Name)
		entry.Author = strings.TrimSpace(entry.Author)
		entry.Repo = strings.TrimSpace(entry.Repo)
		entry.Description = strings.TrimSpace(entry.Description)
		entry.AssetPattern = strings.TrimSpace(entry.AssetPattern)
		if !validGitHubSlug(entry.ID) || entry.Name == "" || !validGitHubRepo(entry.Repo) || seen[entry.ID] {
			return nil, fmt.Errorf("invalid GitHub add-on entry %q", entry.ID)
		}
		for _, folder := range entry.Folders {
			if !safeFolder(folder) {
				return nil, fmt.Errorf("invalid folder %q in GitHub add-on %q", folder, entry.ID)
			}
		}
		seen[entry.ID] = true
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (c *GitHubAddonClient) LatestRelease(ctx context.Context, entry GitHubAddonEntry) (GitHubRelease, error) {
	if !validGitHubRepo(entry.Repo) {
		return GitHubRelease{}, fmt.Errorf("invalid GitHub repository %q", entry.Repo)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", c.apiBaseURL, entry.Repo)
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	data, status, err := c.getBytesWithStatus(reqCtx, endpoint, "application/vnd.github+json", maxGitHubReleaseBytes)
	if err != nil {
		if status == http.StatusNotFound {
			return GitHubRelease{
				Tag:         "HEAD",
				DownloadURL: fmt.Sprintf("%s/repos/%s/zipball", c.apiBaseURL, entry.Repo),
			}, nil
		}
		return GitHubRelease{}, err
	}
	var payload struct {
		TagName     string `json:"tag_name"`
		PublishedAt string `json:"published_at"`
		ZipballURL  string `json:"zipball_url"`
		Assets      []struct {
			Name               string `json:"name"`
			Size               int64  `json:"size"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return GitHubRelease{}, err
	}
	tag := strings.TrimSpace(payload.TagName)
	if tag == "" {
		return GitHubRelease{}, errors.New("GitHub release is missing tag_name")
	}

	var chosenURL string
	var chosenSize int64
	if entry.AssetPattern != "" {
		pattern := strings.ToLower(entry.AssetPattern)
		for _, asset := range payload.Assets {
			if !strings.HasSuffix(strings.ToLower(asset.Name), ".zip") {
				continue
			}
			if ok, _ := path.Match(pattern, strings.ToLower(asset.Name)); ok && validGitHubURL(asset.BrowserDownloadURL, c.allowLoopback) {
				chosenURL = asset.BrowserDownloadURL
				chosenSize = asset.Size
				break
			}
		}
	}
	if chosenURL == "" {
		for _, asset := range payload.Assets {
			if strings.HasSuffix(strings.ToLower(asset.Name), ".zip") && validGitHubURL(asset.BrowserDownloadURL, c.allowLoopback) {
				chosenURL = asset.BrowserDownloadURL
				chosenSize = asset.Size
				break
			}
		}
	}
	if chosenURL == "" && validGitHubURL(payload.ZipballURL, c.allowLoopback) {
		chosenURL = payload.ZipballURL
	}
	if chosenURL == "" {
		return GitHubRelease{}, errors.New("GitHub release has no downloadable zip archive")
	}
	return GitHubRelease{
		Tag:         tag,
		PublishedAt: strings.TrimSpace(payload.PublishedAt),
		DownloadURL: chosenURL,
		SizeBytes:   chosenSize,
	}, nil
}

func (c *GitHubAddonClient) DownloadZip(ctx context.Context, rawURL string, dst io.Writer) error {
	if !validGitHubURL(rawURL, c.allowLoopback) {
		return errors.New("unsafe GitHub download URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub download returned HTTP %d", resp.StatusCode)
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, maxGitHubAddonZipBytes+1))
	if err != nil {
		return err
	}
	if n > maxGitHubAddonZipBytes {
		return errors.New("GitHub add-on archive exceeds size limit")
	}
	return nil
}

func (c *GitHubAddonClient) getBytes(ctx context.Context, rawURL, accept string, limit int64) ([]byte, error) {
	data, _, err := c.getBytesWithStatus(ctx, rawURL, accept, limit)
	return data, err
}

func (c *GitHubAddonClient) getBytesWithStatus(ctx context.Context, rawURL, accept string, limit int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", userAgent)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("GitHub request returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(data)) > limit {
		return nil, resp.StatusCode, errors.New("GitHub response exceeded size limit")
	}
	return data, resp.StatusCode, nil
}

func validGitHubSlug(slug string) bool {
	if !safeFolder(slug) || len(slug) > 64 {
		return false
	}
	for i, r := range slug {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (i > 0 && (r == '-' || r == '_' || r == '.'))
		if !ok {
			return false
		}
	}
	return true
}

func validGitHubRepo(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || strings.Contains(name, "/") {
		return false
	}
	validPart := func(s string) bool {
		if s == "" || len(s) > 100 || s == "." || s == ".." {
			return false
		}
		for _, r := range s {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
				return false
			}
		}
		return true
	}
	return validPart(owner) && validPart(name)
}

func validGitHubURL(raw string, allowLoopback bool) bool {
	if raw == "" || strings.ContainsFunc(raw, func(r rune) bool { return r < 32 || r == 127 }) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if allowLoopback && (host == "127.0.0.1" || host == "::1" || host == "localhost") {
		return true
	}
	switch host {
	case "github.com", "api.github.com", "raw.githubusercontent.com",
		"codeload.github.com", "objects.githubusercontent.com",
		"release-assets.githubusercontent.com":
		return true
	default:
		return false
	}
}

// extractGitHubZip validates and unpacks either a release archive (Addon/Addon.toc)
// or a GitHub source zipball (Owner-Repo-sha/Addon/Addon.toc or Owner-Repo-sha/Addon.toc).
func extractGitHubZip(archive *zip.ReadCloser, stage string, entry GitHubAddonEntry) ([]string, error) {
	if len(archive.File) == 0 {
		return nil, errors.New("empty addon archive")
	}
	if len(archive.File) > maxGitHubZipEntries {
		return nil, errors.New("addon archive has too many entries")
	}

	topDirs := make(map[string]bool)
	nestedTocFolders := make(map[string]bool)
	directToc := false
	nestedToc := false
	singleWrapperTocStem := ""
	for _, f := range archive.File {
		if !validArchivePath(f.Name) {
			return nil, errors.New("unsafe archive path")
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 || (!mode.IsDir() && !mode.IsRegular()) {
			return nil, errors.New("unsupported archive entry")
		}
		trimmed := strings.TrimSuffix(f.Name, "/")
		parts := strings.Split(trimmed, "/")
		if len(parts) > 0 {
			topDirs[parts[0]] = true
		}
		if !mode.IsDir() && strings.HasSuffix(strings.ToLower(parts[len(parts)-1]), ".toc") {
			switch len(parts) {
			case 2:
				directToc = true
				if singleWrapperTocStem == "" {
					singleWrapperTocStem = strings.TrimSuffix(parts[1], filepath.Ext(parts[1]))
				}
			case 3:
				nestedToc = true
				nestedTocFolders[strings.ToLower(parts[1])] = true
			}
		}
	}

	stripWrapper := ""
	renameSingleTop := ""
	if len(topDirs) == 1 {
		var onlyTop string
		for k := range topDirs {
			onlyTop = k
		}
		if nestedToc && !directToc {
			stripWrapper = onlyTop + "/"
		} else if directToc && len(entry.Folders) == 1 && !strings.EqualFold(onlyTop, entry.Folders[0]) {
			renameSingleTop = entry.Folders[0]
		} else if directToc && singleWrapperTocStem != "" && strings.Contains(onlyTop, "-") && !strings.EqualFold(onlyTop, singleWrapperTocStem) && safeFolder(singleWrapperTocStem) {
			renameSingleTop = singleWrapperTocStem
		}
	}

	allowedFolders := make(map[string]bool, len(entry.Folders))
	for _, folder := range entry.Folders {
		allowedFolders[strings.ToLower(folder)] = true
	}

	tops := make(map[string]bool)
	var totalWritten int64
	for _, f := range archive.File {
		rel := f.Name
		if stripWrapper != "" {
			if !strings.HasPrefix(rel, stripWrapper) {
				continue
			}
			rel = strings.TrimPrefix(rel, stripWrapper)
			if rel == "" {
				continue
			}
		}
		if renameSingleTop != "" {
			if idx := strings.IndexByte(rel, '/'); idx >= 0 {
				rel = renameSingleTop + rel[idx:]
			} else {
				rel = renameSingleTop
			}
		}
		if !validArchivePath(rel) {
			return nil, errors.New("unsafe archive path")
		}
		if !f.FileInfo().IsDir() && !strings.Contains(rel, "/") {
			if stripWrapper != "" {
				// Ignore repo-level README/LICENSE files outside addon folders in source zipballs.
				continue
			}
			return nil, errors.New("addon archive files must be inside a folder")
		}
		top := strings.SplitN(strings.TrimSuffix(rel, "/"), "/", 2)[0]
		if !safeFolder(top) {
			return nil, errors.New("unsafe addon folder")
		}
		if len(allowedFolders) > 0 && !allowedFolders[strings.ToLower(top)] {
			if stripWrapper != "" {
				continue
			}
		} else if len(allowedFolders) == 0 && stripWrapper != "" && len(nestedTocFolders) > 0 && !nestedTocFolders[strings.ToLower(top)] {
			// Skip non-addon directories (e.g. .github, docs, scripts) in source zipballs.
			continue
		}
		tops[top] = true

		target := filepath.Join(stage, filepath.FromSlash(rel))
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return nil, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return nil, err
		}
		source, err := f.Open()
		if err != nil {
			return nil, err
		}
		destination, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			source.Close()
			return nil, err
		}
		remaining := maxGitHubUnpackedBytes - totalWritten + 1
		n, copyErr := io.Copy(destination, io.LimitReader(source, remaining))
		sourceErr := source.Close()
		destinationErr := destination.Close()
		totalWritten += n
		if copyErr != nil {
			return nil, copyErr
		}
		if sourceErr != nil {
			return nil, sourceErr
		}
		if destinationErr != nil {
			return nil, destinationErr
		}
		if totalWritten > maxGitHubUnpackedBytes {
			return nil, errors.New("unpacked addon exceeds size limit")
		}
	}
	if len(tops) == 0 {
		return nil, errors.New("no addon folders found in archive")
	}
	folders := make([]string, 0, len(tops))
	for folder := range tops {
		folders = append(folders, folder)
	}
	sort.Strings(folders)
	return folders, nil
}

func (m *AddonManager) InstalledGitHub() ([]AddonStatus, error) {
	if _, err := m.addonsDir(false); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	_, unlock, err := m.locked()
	if err != nil {
		return nil, err
	}
	defer unlock()

	state, err := m.loadState()
	if err != nil {
		return nil, err
	}
	installed := make([]AddonStatus, 0, len(state.GitHubAddons))
	for slug, record := range state.GitHubAddons {
		if !validGitHubSlug(slug) {
			return nil, errors.New("invalid GitHub addon state slug")
		}
		installed = append(installed, AddonStatus{
			Addon: Addon{
				Source:    AddonSourceGitHub,
				Slug:      slug,
				Name:      record.Name,
				Repo:      record.Repo,
				Version:   record.Version,
				UpdatedAt: record.UpdatedAt,
				Folders:   append([]string(nil), record.Folders...),
			},
			State: "INSTALLED",
		})
	}
	sort.Slice(installed, func(i, j int) bool {
		return strings.ToLower(installed[i].Addon.Name) < strings.ToLower(installed[j].Addon.Name)
	})
	return installed, nil
}

func (m *AddonManager) CheckGitHub(ctx context.Context, client *GitHubAddonClient, extra ...GitHubAddonEntry) ([]AddonStatus, error) {
	if client == nil {
		client = NewDefaultGitHubAddonClient()
	}
	curated, err := client.FetchCatalog(ctx)
	if err != nil {
		return nil, err
	}
	entries := MergeGitHubAddons(curated, extra)
	addonsDir, unlock, err := m.locked()
	if err != nil {
		return nil, err
	}
	defer unlock()

	state, err := m.loadState()
	if err != nil {
		return nil, err
	}
	installedFolders, err := os.ReadDir(addonsDir)
	if err != nil {
		return nil, err
	}

	statuses := make([]AddonStatus, 0, len(entries))
	for _, entry := range entries {
		release, relErr := client.LatestRelease(ctx, entry)
		author := strings.TrimSpace(entry.Author)
		if author == "" {
			author, _, _ = strings.Cut(entry.Repo, "/")
		}
		addon := Addon{
			Source:        AddonSourceGitHub,
			Slug:          entry.ID,
			Name:          entry.Name,
			Author:        author,
			Repo:          entry.Repo,
			Description:   entry.Description,
			Version:       release.Tag,
			UpdatedAt:     release.PublishedAt,
			FileSizeBytes: release.SizeBytes,
			Custom:        entry.Custom,
			Folders:       append([]string(nil), entry.Folders...),
		}
		status := AddonStatus{Addon: addon, State: "NOT INSTALLED"}
		record, managed := state.GitHubAddons[entry.ID]
		if managed {
			status.Addon.Folders = append([]string(nil), record.Folders...)
			if !m.managedAddonComplete(addonsDir, addonRecord{Name: record.Name, UpdatedAt: record.UpdatedAt, Folders: record.Folders}) {
				status.State = "UPDATE AVAILABLE"
				status.Detail = "repair required"
			} else if relErr != nil {
				status.State = "MANAGED BY LAUNCHER"
				status.Detail = "could not check GitHub release"
			} else if release.Tag != "" && release.Tag != "HEAD" && record.Version != release.Tag {
				status.State = "UPDATE AVAILABLE"
			} else if release.PublishedAt != "" && record.UpdatedAt != release.PublishedAt {
				status.State = "UPDATE AVAILABLE"
			} else {
				status.State = "CURRENT"
			}
			statuses = append(statuses, status)
			continue
		}

		if relErr != nil {
			status.Detail = "could not check GitHub release"
		}
		manualFolder := findManualGitHubFolder(installedFolders, entry)
		if manualFolder != "" {
			if len(status.Addon.Folders) == 0 {
				status.Addon.Folders = []string{manualFolder}
			}
			path := filepath.Join(addonsDir, manualFolder)
			if hasFiles(path) {
				if relErr == nil && release.PublishedAt != "" {
					remoteTime, parseErr := time.Parse(time.RFC3339, release.PublishedAt)
					localTime, found := newestFileTime(path)
					switch {
					case parseErr != nil || !found:
						status.State = "UNKNOWN"
						status.Detail = "could not compare addon timestamps"
					case remoteTime.After(localTime):
						status.State = "UPDATE AVAILABLE"
					default:
						status.State = "CURRENT"
					}
				} else {
					status.State = "CURRENT"
				}
			}
		}
		statuses = append(statuses, status)
	}
	return statuses, nil
}

func findManualGitHubFolder(installedFolders []os.DirEntry, entry GitHubAddonEntry) string {
	candidates := append([]string(nil), entry.Folders...)
	candidates = append(candidates, entry.Name)
	for _, want := range candidates {
		for _, dir := range installedFolders {
			if dir.IsDir() && strings.EqualFold(dir.Name(), want) {
				return dir.Name()
			}
		}
	}
	return ""
}

func (m *AddonManager) InstallGitHub(ctx context.Context, client *GitHubAddonClient, slugs []string, extra ...GitHubAddonEntry) error {
	if len(slugs) == 0 {
		return errors.New("no GitHub addon IDs provided")
	}
	if client == nil {
		client = NewDefaultGitHubAddonClient()
	}
	curated, err := client.FetchCatalog(ctx)
	if err != nil {
		return err
	}
	entries := MergeGitHubAddons(curated, extra)
	bySlug := make(map[string]GitHubAddonEntry, len(entries))
	for _, entry := range entries {
		bySlug[entry.ID] = entry
	}
	seen := make(map[string]bool, len(slugs))
	ordered := make([]GitHubAddonEntry, 0, len(slugs))
	for _, raw := range slugs {
		slug := strings.ToLower(strings.TrimSpace(raw))
		entry, ok := bySlug[slug]
		if !ok || seen[slug] {
			return fmt.Errorf("unknown GitHub addon %q", raw)
		}
		seen[slug] = true
		ordered = append(ordered, entry)
	}

	addonsDir, unlock, err := m.locked()
	if err != nil {
		return err
	}
	defer unlock()

	state, err := m.loadState()
	if err != nil {
		return err
	}
	for _, entry := range ordered {
		release, err := client.LatestRelease(ctx, entry)
		if err != nil {
			return fmt.Errorf("%s: %w", entry.Name, err)
		}
		if err := m.installOneGitHub(ctx, client, addonsDir, state, entry, release); err != nil {
			return fmt.Errorf("%s: %w", entry.Name, err)
		}
	}
	return nil
}

func (m *AddonManager) installOneGitHub(ctx context.Context, client *GitHubAddonClient, addonsDir string, state addonState, entry GitHubAddonEntry, release GitHubRelease) error {
	tempZip, err := os.CreateTemp("", "ebonhold-gh-addon-*.zip")
	if err != nil {
		return err
	}
	zipPath := tempZip.Name()
	if err := client.DownloadZip(ctx, release.DownloadURL, tempZip); err != nil {
		tempZip.Close()
		os.Remove(zipPath)
		return err
	}
	if err := tempZip.Close(); err != nil {
		os.Remove(zipPath)
		return err
	}
	defer os.Remove(zipPath)

	archive, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(addonsDir, ".ebonhold-addon-stage.")
	if err != nil {
		archive.Close()
		return err
	}
	defer os.RemoveAll(stage)

	folders, extractErr := extractGitHubZip(archive, stage, entry)
	archiveErr := archive.Close()
	if extractErr != nil {
		return extractErr
	}
	if archiveErr != nil {
		return archiveErr
	}

	for _, folder := range folders {
		if !safeFolder(folder) {
			return errors.New("unsafe addon folder")
		}
		target := filepath.Join(addonsDir, folder)
		info, err := os.Lstat(target)
		if err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
			return errors.New("unsafe addon destination")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if sharedFolderExcluding(state, 0, entry.ID, folder) {
			return fmt.Errorf("cannot replace shared addon folder: %s", folder)
		}
	}

	old := state.GitHubAddons[entry.ID]
	replace := make([]string, 0, len(folders)+len(old.Folders))
	for _, folder := range folders {
		replace = appendUnique(replace, folder)
	}
	for _, folder := range old.Folders {
		if !safeFolder(folder) {
			return errors.New("unsafe addon state folder")
		}
		if !containsFolder(folders, folder) && !sharedFolderExcluding(state, 0, entry.ID, folder) {
			replace = appendUnique(replace, folder)
		}
	}

	backup, err := os.MkdirTemp(addonsDir, ".ebonhold-addon-backup.")
	if err != nil {
		return err
	}
	defer os.RemoveAll(backup)

	var moved, installed []string
	rollback := func() {
		for _, folder := range installed {
			_ = os.RemoveAll(filepath.Join(addonsDir, folder))
		}
		for i := len(moved) - 1; i >= 0; i-- {
			folder := moved[i]
			_ = os.Rename(filepath.Join(backup, folder), filepath.Join(addonsDir, folder))
		}
	}
	for _, folder := range replace {
		target := filepath.Join(addonsDir, folder)
		if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			rollback()
			return err
		}
		if err := os.Rename(target, filepath.Join(backup, folder)); err != nil {
			rollback()
			return err
		}
		moved = append(moved, folder)
	}
	for _, folder := range folders {
		if err := os.Rename(filepath.Join(stage, folder), filepath.Join(addonsDir, folder)); err != nil {
			rollback()
			return err
		}
		installed = append(installed, folder)
	}

	candidate := cloneAddonState(state)
	candidate.GitHubAddons[entry.ID] = githubAddonRecord{
		Name:      entry.Name,
		Repo:      entry.Repo,
		Version:   release.Tag,
		UpdatedAt: release.PublishedAt,
		Folders:   folders,
	}
	if err := m.saveState(candidate); err != nil {
		rollback()
		return err
	}
	state.GitHubAddons[entry.ID] = candidate.GitHubAddons[entry.ID]
	return nil
}

func (m *AddonManager) RemoveGitHub(slugs []string) ([]string, error) {
	if len(slugs) == 0 {
		return nil, errors.New("no GitHub addon IDs provided")
	}
	addonsDir, unlock, err := m.locked()
	if err != nil {
		return nil, err
	}
	defer unlock()

	state, err := m.loadState()
	if err != nil {
		return nil, err
	}
	backupRoot, err := m.removedAddonBackupRoot()
	if err != nil {
		return nil, err
	}

	var messages []string
	seen := make(map[string]bool, len(slugs))
	for _, raw := range slugs {
		slug := strings.ToLower(strings.TrimSpace(raw))
		if seen[slug] {
			continue
		}
		seen[slug] = true
		record, ok := state.GitHubAddons[slug]
		if !ok {
			return messages, fmt.Errorf("addon %q is not installed via the launcher", raw)
		}
		if !safeFolder(slug) {
			return messages, errors.New("unsafe addon name in state")
		}
		for _, folder := range record.Folders {
			if !safeFolder(folder) {
				return messages, errors.New("unsafe addon state folder")
			}
		}

		restoreDir, moved, err := m.moveGitHubAddonToBackup(addonsDir, backupRoot, state, slug, record, &messages)
		if err != nil {
			return messages, err
		}
		candidate := cloneAddonState(state)
		delete(candidate.GitHubAddons, slug)
		if err := m.saveState(candidate); err != nil {
			for i := len(moved) - 1; i >= 0; i-- {
				_ = os.Rename(filepath.Join(restoreDir, moved[i]), filepath.Join(addonsDir, moved[i]))
			}
			_ = os.Remove(restoreDir)
			return messages, err
		}
		state = candidate
		if restoreDir != "" {
			messages = append(messages, "Restore location: "+restoreDir)
		}
	}
	return messages, nil
}

func (m *AddonManager) moveGitHubAddonToBackup(addonsDir, backupRoot string, state addonState, slug string, record githubAddonRecord, messages *[]string) (string, []string, error) {
	var restoreDir string
	var moved []string
	rollback := func() {
		for i := len(moved) - 1; i >= 0; i-- {
			folder := moved[i]
			_ = os.Rename(filepath.Join(restoreDir, folder), filepath.Join(addonsDir, folder))
		}
		if restoreDir != "" {
			_ = os.Remove(restoreDir)
		}
	}

	for _, folder := range record.Folders {
		if sharedFolderExcluding(state, 0, slug, folder) {
			*messages = append(*messages, folder+" is shared; left in place")
			continue
		}
		source := filepath.Join(addonsDir, folder)
		info, err := os.Lstat(source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			rollback()
			return "", nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			rollback()
			return "", nil, errors.New("unsafe addon folder")
		}
		if restoreDir == "" {
			restoreDir, err = createAddonRestoreDir(backupRoot, slug)
			if err != nil {
				rollback()
				return "", nil, err
			}
		}
		if err := os.Rename(source, filepath.Join(restoreDir, folder)); err != nil {
			rollback()
			return "", nil, err
		}
		moved = append(moved, folder)
		*messages = append(*messages, fmt.Sprintf("Moved %s to %s", folder, restoreDir))
	}
	return restoreDir, moved, nil
}

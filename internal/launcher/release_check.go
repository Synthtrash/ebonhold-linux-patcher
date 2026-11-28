package launcher

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	latestReleaseURL = "https://api.github.com/repos/synthtrash/ebonhold-linux-patcher/releases/latest"
	releasesBaseURL  = "https://github.com/synthtrash/ebonhold-linux-patcher/releases/"
	maxReleaseBytes  = 256 << 10
)

// ReleaseInfo describes a newer published launcher version.
type ReleaseInfo struct {
	Version string
	URL     string
}

// CheckLatestRelease checks GitHub Releases for a newer stable launcher build.
// Dev and commit-stamped builds return false without making a network request.
func CheckLatestRelease(ctx context.Context, currentVersion string) (ReleaseInfo, bool) {
	return checkLatestRelease(ctx, &http.Client{}, latestReleaseURL, currentVersion)
}

func checkLatestRelease(ctx context.Context, client *http.Client, endpoint, currentVersion string) (ReleaseInfo, bool) {
	if _, _, ok := parseSemver(currentVersion); !ok {
		return ReleaseInfo{}, false
	}
	if err := requireHTTPS(endpoint); err != nil {
		return ReleaseInfo{}, false
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ReleaseInfo{}, false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return ReleaseInfo{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ReleaseInfo{}, false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseBytes+1))
	if err != nil || len(data) > maxReleaseBytes {
		return ReleaseInfo{}, false
	}
	var payload struct {
		TagName    string `json:"tag_name"`
		HTMLURL    string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if json.Unmarshal(data, &payload) != nil || payload.Draft || payload.Prerelease {
		return ReleaseInfo{}, false
	}
	tag := strings.TrimSpace(payload.TagName)
	if !isNewerRelease(currentVersion, tag) {
		return ReleaseInfo{}, false
	}
	releaseURL := strings.TrimSpace(payload.HTMLURL)
	if requireHTTPS(releaseURL) != nil || !strings.HasPrefix(releaseURL, releasesBaseURL) {
		releaseURL = releasesBaseURL + "latest"
	}
	return ReleaseInfo{Version: tag, URL: releaseURL}, true
}

func isNewerRelease(current, latest string) bool {
	curNums, curPre, curOK := parseSemver(current)
	latNums, latPre, latOK := parseSemver(latest)
	if !curOK || !latOK || latPre != "" {
		return false
	}
	for i := range 3 {
		if latNums[i] != curNums[i] {
			return latNums[i] > curNums[i]
		}
	}
	// Same core version: stable release is newer than a pre-release.
	return curPre != ""
}

func parseSemver(raw string) (nums [3]int, prerelease string, ok bool) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if s == "" {
		return nums, "", false
	}
	if core, _, hasBuild := strings.Cut(s, "+"); hasBuild {
		s = core
	}
	if core, pre, hasPre := strings.Cut(s, "-"); hasPre {
		s, prerelease = core, pre
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return nums, "", false
	}
	for i, part := range parts {
		if part == "" {
			return nums, "", false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nums, "", false
		}
		nums[i] = n
	}
	return nums, prerelease, true
}

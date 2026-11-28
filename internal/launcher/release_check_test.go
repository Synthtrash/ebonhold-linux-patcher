package launcher

import (
	"context"
	"net/http"
	"net/http/httptest"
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
		_, _ = w.Write([]byte(`{"tag_name":"v2.2.0","html_url":"https://github.com/synthtrash/ebonhold-linux-patcher/releases/tag/v2.2.0","draft":false,"prerelease":false}`))
	}))
	defer server.Close()

	if _, ok := checkLatestRelease(context.Background(), server.Client(), server.URL, "dev"); ok || calls != 0 {
		t.Fatalf("dev build should skip check without HTTP calls: ok=%v calls=%d", ok, calls)
	}
	info, ok := checkLatestRelease(context.Background(), server.Client(), server.URL, "v2.1.0")
	if !ok || info.Version != "v2.2.0" || info.URL != "https://github.com/synthtrash/ebonhold-linux-patcher/releases/tag/v2.2.0" {
		t.Fatalf("got (%+v, %v)", info, ok)
	}
	if _, ok := checkLatestRelease(context.Background(), server.Client(), server.URL, "v2.2.0"); ok {
		t.Fatal("same version should not report update")
	}
}

func TestCheckLatestReleaseSanitizesForeignURL(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v2.3.0","html_url":"https://evil.example/payload"}`))
	}))
	defer server.Close()

	info, ok := checkLatestRelease(context.Background(), server.Client(), server.URL, "v2.1.0")
	if !ok || info.URL != releasesBaseURL+"latest" {
		t.Fatalf("expected sanitized releases URL, got (%+v, %v)", info, ok)
	}
}

package ui

import (
	"context"
	"errors"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func TestHomeNewsShowsLatestTwoAfterRetry(t *testing.T) {
	attempts := 0
	date := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	articles := []launcher.NewsArticle{
		{ID: 24, Title: "Major Update Rollout Plan", Description: "Downtime planned for the rollout", Date: date},
		{ID: 23, Title: "Major Update: Release Date and Fresh Realm Timeline", Date: date.AddDate(0, 0, -7)},
		{ID: 22, Title: "Development Roadmap", Date: date.AddDate(0, -4, 0)},
	}
	fetch := func(context.Context) ([]launcher.NewsArticle, error) {
		attempts++
		if attempts == 1 {
			return nil, errors.New("temporarily offline")
		}
		return articles, nil
	}
	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: "not-installed"}}
	w, driver, _ := openTestWindowWithToken(t, api, nil, "", fetch)
	tap := func(text string) {
		t.Helper()
		button, ok := findControl(w.Content(), func(button *widget.Button) bool { return button.Text == text })
		if !ok || button.Disabled() {
			t.Fatalf("%s is not available", text)
		}
		test.Tap(button)
	}
	waitForError := func() {
		t.Helper()
		driver.until(t, "inline news load error", func() bool {
			_, visible := findControl(w.Content(), func(label *widget.Label) bool { return label.Text == "News could not be loaded." })
			return visible
		})
	}
	waitForError()
	if w.Canvas().Overlays().Top() != nil {
		t.Fatal("news requires an account or interrupts the launcher with a dialog")
	}
	tap("All news")
	waitForError()
	tap("Refresh")
	headline := func(title string) (*widget.Hyperlink, bool) {
		return findControl(w.Content(), func(link *widget.Hyperlink) bool { return link.Text == title })
	}
	var article *widget.Hyperlink
	var summaryLabel *widget.Label
	driver.until(t, "news article and summary", func() bool {
		var latest, oldest, summary bool
		article, latest = headline(articles[0].Title)
		_, oldest = headline(articles[2].Title)
		summaryLabel, summary = findControl(w.Content(), func(label *widget.Label) bool { return label.Text == articles[0].Description })
		return latest && oldest && summary
	})
	if article.Wrapping != fyne.TextWrapWord || summaryLabel.Wrapping != fyne.TextWrapWord {
		t.Fatalf("news wrapping = headline:%v summary:%v, want TextWrapWord", article.Wrapping, summaryLabel.Wrapping)
	}
	if got := article.URL.String(); got != "https://project-ebonhold.com/news/24" {
		t.Fatalf("opened article URL = %s", got)
	}
	tap("Home")
	for _, post := range articles[:2] {
		if _, ok := headline(post.Title); !ok {
			t.Errorf("Home is missing %q after refreshing news", post.Title)
		}
	}
	if _, ok := headline(articles[2].Title); ok {
		t.Errorf("Home shows an older post beyond the latest two: %q", articles[2].Title)
	}
}

func TestTimelineOpensFromHomeWithoutSigningIn(t *testing.T) {
	api := &windowTestAPI{statusTestAPI: statusTestAPI{token: "not-installed"}}
	w, _, _ := openTestWindowWithToken(t, api, nil, "", nil)
	size := fyne.NewSize(820, 490)
	w.Resize(size)
	tapButton(t, w.Content(), "News")
	if min := w.Content().MinSize(); min.Height > size.Height {
		t.Fatalf("News forces the window above the available height: %v", min)
	}
	tapButton(t, w.Content(), "Home")
	tapButton(t, w.Content(), "Timeline")
	for _, value := range [...]string{"Content patch timeline", "Item level 213", "Molten Core", "Ulduar", "Patch 4", "Item level 265", "Ruby Sanctum"} {
		if _, ok := findControl(w.Content(), func(l *widget.Label) bool { return l.Text == value }); !ok {
			t.Errorf("Timeline is missing %q", value)
		}
	}
	link, ok := findControl(w.Content(), func(l *widget.Hyperlink) bool { return l.Text == "View current schedule" })
	if !ok || link.URL.String() != "https://project-ebonhold.com/timeline" {
		t.Fatal("Timeline does not link to the current schedule")
	}
	if w.Canvas().Overlays().Top() != nil {
		t.Fatal("opening the timeline requires sign-in or interrupts the user")
	}

	tapButton(t, w.Content(), "Home")
	tapButton(t, w.Content(), "All news")
	if _, ok := findControl(w.Content(), func(l *widget.Hyperlink) bool { return l.Text == "On the Ebonhold website" }); !ok {
		t.Fatal("All news should return to posts after opening the timeline")
	}
}

func TestTimelineUsesLocalDateForNextPatch(t *testing.T) {
	test.NewTempApp(t)
	tr := launcherText("fr")
	now := time.Date(2027, time.February, 1, 23, 30, 0, 0, time.FixedZone("UTC-5", -5*60*60))
	for _, want := range [...]string{"1 févr. 2027 · Prochaine étape", "15 mars 2027 · Prochaine étape"} {
		view := newTimelineView(tr, now)
		if _, ok := findControl(view, func(l *widget.Label) bool { return l.Text == want }); !ok {
			t.Errorf("Next patch on %s is not %q", now, want)
		}
		now = now.AddDate(0, 0, 1)
	}
}

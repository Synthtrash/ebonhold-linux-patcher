package ui

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2/widget"
)

func renderSegmentsPlain(segments []widget.RichTextSegment) string {
	var b strings.Builder
	for _, seg := range segments {
		ts, ok := seg.(*widget.TextSegment)
		if !ok {
			continue
		}
		b.WriteString(ts.Text)
		if !ts.Style.Inline {
			b.WriteByte('\n')
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func TestReleaseNotesSegmentsFormatsSemanticReleaseMarkdown(t *testing.T) {
	raw := `## [2.3.2](https://github.com/Synthtrash/ebonhold-linux-patcher/compare/v2.3.1...v2.3.2) (2026-12-08)


### Bug Fixes

* **launcher:** match GitHub release URLs case-insensitively ([6ca1327](https://github.com/Synthtrash/ebonhold-linux-patcher/commit/6ca1327000000000000000000000000000000000))
* **ui:** keep ` + "`--version`" + ` clean ([#42](https://github.com/Synthtrash/ebonhold-linux-patcher/pull/42)) ([eabefe9](https://github.com/Synthtrash/ebonhold-linux-patcher/commit/eabefe9000000000000000000000000000000000))
`
	segments := releaseNotesSegments(raw)
	got := renderSegmentsPlain(segments)
	want := "Bug Fixes\n• launcher: match GitHub release URLs case-insensitively\n• ui: keep --version clean (#42)"
	if got != want {
		t.Fatalf("rendered notes =\n%q\nwant:\n%q", got, want)
	}
	if strings.Contains(got, "https://") || strings.Contains(got, "##") || strings.Contains(got, "6ca1327") {
		t.Fatalf("rendered notes leaked raw markdown or commit link: %q", got)
	}

	var sawBoldHeading, sawBoldScope, sawMonospace bool
	for _, seg := range segments {
		ts, ok := seg.(*widget.TextSegment)
		if !ok {
			continue
		}
		if ts.Text == "Bug Fixes" && ts.Style.TextStyle.Bold {
			sawBoldHeading = true
		}
		if ts.Text == "launcher:" && ts.Style.TextStyle.Bold {
			sawBoldScope = true
		}
		if ts.Text == "--version" && ts.Style.TextStyle.Monospace {
			sawMonospace = true
		}
	}
	if !sawBoldHeading || !sawBoldScope || !sawMonospace {
		t.Fatalf("expected bold heading (%v), bold scope (%v), and monospace code (%v)", sawBoldHeading, sawBoldScope, sawMonospace)
	}
}

func TestReleaseNotesSegmentsMultipleSectionsAndPlainText(t *testing.T) {
	multi := `# [2.3.0](https://github.com/Synthtrash/ebonhold-linux-patcher/compare/v2.2.0...v2.3.0) (2026-12-06)

### Features

* **launch:** enable quick hash-cached update check ([ddc4261](https://github.com/Synthtrash/ebonhold-linux-patcher/commit/ddc4261))

### Bug Fixes

- **ui:** disable blocking EGL swap interval ([4ff504c](https://github.com/Synthtrash/ebonhold-linux-patcher/commit/4ff504c))
`
	got := renderSegmentsPlain(releaseNotesSegments(multi))
	want := "Features\n• launch: enable quick hash-cached update check\n\nBug Fixes\n• ui: disable blocking EGL swap interval"
	if got != want {
		t.Fatalf("multi-section notes =\n%q\nwant:\n%q", got, want)
	}

	plain := renderSegmentsPlain(releaseNotesSegments("New visual upgrades and self-update."))
	if plain != "New visual upgrades and self-update." {
		t.Fatalf("plain notes = %q", plain)
	}

	onlyHeader := releaseNotesSegments("## [2.3.2](https://github.com/Synthtrash/ebonhold-linux-patcher/compare/v2.3.1...v2.3.2) (2026-12-08)\n")
	if len(onlyHeader) != 0 {
		t.Fatalf("expected redundant version header alone to produce no segments, got %d", len(onlyHeader))
	}
}

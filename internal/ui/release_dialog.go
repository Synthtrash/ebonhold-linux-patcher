package ui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

var (
	canSelfUpdateLauncher      = launcher.CanSelfUpdate
	releaseSignatureConfigured = launcher.ReleaseSignatureConfigured
	selfUpdateLauncher         = launcher.SelfUpdate
	relaunchLauncher           = launcher.RelaunchGUI
	closeAfterRelaunch         = func(w fyne.Window) { w.Close() }
)

func (u *launcherUI) showLauncherUpdateDialog(info launcher.ReleaseInfo) {
	_, writableLocation := canSelfUpdateLauncher(u.launcherPath)
	sigConfigured := releaseSignatureConfigured()
	hasSignedAssets := info.AssetURL != "" && info.SHA256URL != "" && info.SigURL != ""
	canUpdate := writableLocation && sigConfigured && hasSignedAssets

	headline := widget.NewLabelWithStyle(u.tr("Ebonhold Launcher %s is available.", info.Version), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	headline.SizeName = theme.SizeNameSubHeadingText
	headline.Wrapping = fyne.TextWrapWord

	current := widget.NewLabel(u.tr("You are running %s.", launcher.BuildVersion()))
	current.Importance = widget.LowImportance

	parsedURL, _ := url.Parse(info.URL)
	releaseLink := widget.NewHyperlink(u.tr("View release on GitHub"), parsedURL)

	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord
	status.Importance = widget.LowImportance
	status.Hide()

	bar := widget.NewProgressBar()
	bar.Hide()

	body := container.New(layout.NewCustomPaddedVBoxLayout(8),
		flushText(headline),
		flushText(current),
	)
	if segments := releaseNotesSegments(info.Notes); len(segments) > 0 {
		notes := widget.NewRichText(segments...)
		notes.Wrapping = fyne.TextWrapWord
		scroll := container.NewVScroll(container.New(layout.NewCustomPaddedLayout(8, 8, 10, 10), notes))
		scroll.SetMinSize(fyne.NewSize(0, 140))
		notesBG := canvas.NewRectangle(hexColor(colorRail))
		notesBG.StrokeColor = hexColor(colorBorder)
		notesBG.StrokeWidth = 1
		notesBG.CornerRadius = 8
		body.Add(container.NewStack(notesBG, scroll))
	}
	if !canUpdate {
		reason := u.tr("Automatic replacement is unavailable for this install location. Download the new archive from GitHub instead.")
		if !sigConfigured || !hasSignedAssets {
			reason = u.tr("Automatic updates require a signed release build. Download the new archive from GitHub instead.")
		}
		note := wrappedLabel(reason)
		note.Importance = widget.LowImportance
		body.Add(flushText(note))
	}
	body.Add(flushText(status))
	body.Add(bar)
	body.Add(container.NewHBox(releaseLink))

	var d *dialog.CustomDialog
	var cancelUpdate context.CancelFunc
	updating := false

	laterBtn := widget.NewButton(u.tr("Later"), func() {
		if updating {
			if cancelUpdate != nil {
				cancelUpdate()
			}
			return
		}
		d.Hide()
		u.showReleaseBanner(info)
	})

	var buttons []fyne.CanvasObject
	buttons = append(buttons, laterBtn)

	if canUpdate {
		var updateBtn *widget.Button
		updateBtn = widget.NewButton(u.tr("Update & restart"), func() {
			if updating {
				return
			}
			if u.gameActionBusy() {
				status.Importance = widget.WarningImportance
				status.SetText(u.tr("Wait for the current game operation to finish before updating the launcher."))
				status.Show()
				return
			}
			updating = true
			updateBtn.Disable()
			laterBtn.SetText(u.tr("Cancel"))
			status.Importance = widget.LowImportance
			status.SetText(u.tr("Downloading and verifying launcher update…"))
			status.Show()
			bar.SetValue(0)
			bar.Show()

			opCtx, opCancel := context.WithCancel(u.windowCtx)
			cancelUpdate = opCancel
			go func() {
				defer opCancel()
				updatedPath, err := selfUpdateLauncher(opCtx, info, u.launcherPath, func(written, total int64) {
					u.post(func() {
						if !updating {
							return
						}
						if total > 0 {
							bar.SetValue(min(1.0, float64(written)/float64(total)))
							status.SetText(fmt.Sprintf("%s · %s / %s", u.tr("Downloading update…"), formatBytes(written), formatBytes(total)))
						} else if written > 0 {
							status.SetText(fmt.Sprintf("%s · %s", u.tr("Downloading update…"), formatBytes(written)))
						}
					})
				})
				u.post(func() {
					updating = false
					cancelUpdate = nil
					if errors.Is(err, context.Canceled) {
						bar.Hide()
						laterBtn.SetText(u.tr("Later"))
						updateBtn.Enable()
						status.Importance = widget.LowImportance
						status.SetText(u.tr("Launcher update canceled."))
						status.Show()
						return
					}
					if err != nil {
						bar.Hide()
						laterBtn.SetText(u.tr("Later"))
						updateBtn.Enable()
						status.Importance = widget.DangerImportance
						status.SetText(u.tr("Could not update launcher: %s", err.Error()))
						status.Show()
						return
					}
					status.Importance = widget.SuccessImportance
					status.SetText(u.tr("Update installed. Restarting…"))
					bar.SetValue(1)
					if err := relaunchLauncher(updatedPath); err != nil {
						laterBtn.SetText(u.tr("Close"))
						status.Importance = widget.WarningImportance
						status.SetText(u.tr("Update installed, but could not restart automatically: %s. Reopen the launcher manually.", err.Error()))
						return
					}
					d.Hide()
					closeAfterRelaunch(u.w)
				})
			}()
		})
		updateBtn.Importance = widget.HighImportance
		buttons = append(buttons, updateBtn)
	}

	d = dialog.NewCustomWithoutButtons(u.tr("Launcher update available"), body, u.w)
	d.SetButtons(buttons)
	d.SetOnClosed(func() {
		if cancelUpdate != nil {
			cancelUpdate()
		}
	})
	size := u.w.Canvas().Size()
	height := float32(280)
	if len(releaseNotesSegments(info.Notes)) > 0 {
		height = 420
	}
	d.Resize(fyne.NewSize(min(540, size.Width-32), min(height, size.Height-32)))
	d.Show()
}

var (
	releaseVersionHeadingRe = regexp.MustCompile(`^#{1,2}\s+\[?v?\d+\.\d+\.\d+[^\]]*\]?(?:\([^)]*\))?(?:\s*\(\d{4}-\d{2}-\d{2}\))?\s*$`)
	releaseCommitLinkRe     = regexp.MustCompile(`\s*\(\[[0-9a-fA-F]{7,40}\]\(https?://[^)]+\)\)\s*$`)
	releaseMarkdownLinkRe   = regexp.MustCompile(`\[([^\]]+)\]\(https?://[^)]+\)`)
)

// releaseNotesSegments turns GitHub / semantic-release Markdown into clean
// RichText segments, dropping the redundant top version compare heading and
// trailing commit hash links.
func releaseNotesSegments(raw string) []widget.RichTextSegment {
	var segments []widget.RichTextSegment
	bodyStyle := widget.RichTextStyle{ColorName: theme.ColorNamePlaceHolder}
	strongStyle := widget.RichTextStyle{ColorName: theme.ColorNameForeground, TextStyle: fyne.TextStyle{Bold: true}}
	codeStyle := widget.RichTextStyle{ColorName: theme.ColorNameForeground, TextStyle: fyne.TextStyle{Monospace: true}}

	for line := range strings.SplitSeq(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || releaseVersionHeadingRe.MatchString(line) {
			continue
		}
		if strings.HasPrefix(line, "#") {
			heading := strings.TrimSpace(strings.TrimLeft(line, "#"))
			heading = strings.TrimSpace(releaseMarkdownLinkRe.ReplaceAllString(heading, "$1"))
			if heading == "" {
				continue
			}
			if len(segments) > 0 {
				segments = append(segments, &widget.TextSegment{Text: "", Style: bodyStyle})
			}
			segments = append(segments, &widget.TextSegment{Text: heading, Style: strongStyle})
			continue
		}
		prefix := ""
		if rest, ok := strings.CutPrefix(line, "* "); ok {
			prefix, line = "• ", strings.TrimSpace(rest)
		} else if rest, ok := strings.CutPrefix(line, "- "); ok {
			prefix, line = "• ", strings.TrimSpace(rest)
		}
		line = releaseCommitLinkRe.ReplaceAllString(line, "")
		line = strings.TrimSpace(releaseMarkdownLinkRe.ReplaceAllString(line, "$1"))
		if line == "" {
			continue
		}
		segments = append(segments, parseInlineNoteSegments(prefix, line, bodyStyle, strongStyle, codeStyle)...)
	}
	return segments
}

func parseInlineNoteSegments(prefix, line string, bodyStyle, strongStyle, codeStyle widget.RichTextStyle) []widget.RichTextSegment {
	var parts []*widget.TextSegment
	appendText := func(text string, style widget.RichTextStyle) {
		if text == "" {
			return
		}
		style.Inline = true
		parts = append(parts, &widget.TextSegment{Text: text, Style: style})
	}
	if prefix != "" {
		appendText(prefix, bodyStyle)
	}
	for len(line) > 0 {
		boldIdx := strings.Index(line, "**")
		codeIdx := strings.IndexByte(line, '`')
		switch {
		case boldIdx >= 0 && (codeIdx < 0 || boldIdx < codeIdx):
			rest := line[boldIdx+2:]
			end := strings.Index(rest, "**")
			if end < 0 {
				appendText(line, bodyStyle)
				line = ""
				continue
			}
			appendText(line[:boldIdx], bodyStyle)
			appendText(rest[:end], strongStyle)
			line = rest[end+2:]
		case codeIdx >= 0:
			rest := line[codeIdx+1:]
			end := strings.IndexByte(rest, '`')
			if end < 0 {
				appendText(line, bodyStyle)
				line = ""
				continue
			}
			appendText(line[:codeIdx], bodyStyle)
			appendText(rest[:end], codeStyle)
			line = rest[end+1:]
		default:
			appendText(line, bodyStyle)
			line = ""
		}
	}
	if len(parts) == 0 {
		return nil
	}
	parts[len(parts)-1].Style.Inline = false
	out := make([]widget.RichTextSegment, len(parts))
	for i, seg := range parts {
		out[i] = seg
	}
	return out
}

func (u *launcherUI) showReleaseBanner(info launcher.ReleaseInfo) {
	parsed, err := url.Parse(info.URL)
	if err != nil {
		return
	}
	u.availableRelease = &info
	u.releaseLabel.SetText(u.tr("Launcher %s is available.", info.Version))
	u.releaseLink.SetURL(parsed)
	u.releaseBanner.Show()
	if u.content != nil {
		u.content.Refresh()
	}
}

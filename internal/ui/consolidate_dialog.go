package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func (u *launcherUI) checkLiveConsolidation(startup, showDialog bool) {
	u.mu.Lock()
	prefs := u.prefs
	u.mu.Unlock()

	plan := launcher.PlanLiveConsolidation(prefs)
	switch {
	case plan.AutoMigrate:
		u.mu.Lock()
		promotedSlug, changed := launcher.ApplyAutoLiveConsolidation(&u.prefs)
		u.mu.Unlock()
		if u.consolidateBanner != nil {
			u.consolidateBanner.Hide()
			if u.content != nil {
				u.content.Refresh()
			}
		}
		if !changed {
			return
		}
		u.save()
		u.syncProfileControls()
		if nextRoot := u.selectedRoot(); u.root != nil && u.root.Text != nextRoot {
			u.root.SetText(nextRoot)
		}
		if promotedSlug != "" && u.status != nil {
			name := u.tr(launcher.LiveCopyDisplayName(prefs, promotedSlug))
			u.status.SetText(u.tr("%s now uses your single Production client. Switch realms in-game.", name))
		}
		if startup {
			u.refreshSetup()
		} else {
			u.clientTargetChanged()
		}

	case plan.NeedsPrompt:
		preferredSlug := prefs.GameSlug
		if prefs.IsUnifiedLiveSlug(prefs.GameSlug) {
			u.mu.Lock()
			u.prefs.GameSlug = launcher.DefaultGameSlug
			u.mu.Unlock()
			u.save()
			u.syncProfileControls()
			if nextRoot := u.selectedRoot(); u.root != nil && u.root.Text != nextRoot {
				u.root.SetText(nextRoot)
			}
		}
		if u.consolidateBanner != nil {
			u.consolidateBanner.Show()
			if u.content != nil {
				u.content.Refresh()
			}
		}
		if showDialog && !u.consolidateDialogOpen {
			u.showConsolidateClientsDialog(plan, preferredSlug)
		}

	default:
		if u.consolidateBanner != nil {
			u.consolidateBanner.Hide()
			if u.content != nil {
				u.content.Refresh()
			}
		}
	}
}

func (u *launcherUI) liveCopyMetaText(item launcher.LiveClientCopy, sized bool) string {
	var parts []string
	switch {
	case !sized:
		parts = append(parts, u.tr("Calculating size…"))
	case item.SizeKnown:
		parts = append(parts, formatBytes(item.SizeBytes))
	case item.SizeError != "":
		parts = append(parts, u.tr("Size unavailable"))
	}
	if item.Characters == 1 {
		parts = append(parts, u.tr("1 character profile"))
	} else if item.Characters > 1 {
		parts = append(parts, u.tr("%d character profiles", item.Characters))
	}
	if item.HasAddons {
		parts = append(parts, u.tr("Add-ons found"))
	}
	return strings.Join(parts, " · ")
}

func (u *launcherUI) showConsolidateClientsDialog(plan launcher.LiveConsolidationPlan, preferredSlug string) {
	if u.consolidateDialogOpen || len(plan.Copies) < 2 {
		return
	}
	u.consolidateDialogOpen = true

	copies := make([]launcher.LiveClientCopy, len(plan.Copies))
	copy(copies, plan.Copies)

	optionLabels := make([]string, len(copies))
	labelToIndex := make(map[string]int, len(copies))
	seenLabels := make(map[string]bool, len(copies))
	for i, item := range copies {
		label := u.tr("Keep %s", u.tr(item.Name))
		if seenLabels[label] {
			label = fmt.Sprintf("%s (%s)", label, filepath.Base(item.Root))
		}
		seenLabels[label] = true
		optionLabels[i] = label
		labelToIndex[label] = i
	}

	selectedIdx := 0
	for i, item := range copies {
		if item.Slug == preferredSlug {
			selectedIdx = i
			break
		}
	}

	headline := widget.NewLabelWithStyle(u.tr("One game folder for all live realms"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	headline.SizeName = theme.SizeNameSubHeadingText
	headline.Wrapping = fyne.TextWrapWord

	intro := wrappedLabel(u.tr("Ebonhold now uses one game client for Legacy and Fresh — switch realms directly inside the game. Choose which copy to keep; the extra copy will be permanently deleted to free disk space. PTR stays separate."))
	intro.Importance = widget.LowImportance

	metaLabels := make([]*widget.Label, len(copies))
	copyCards := container.New(layout.NewCustomPaddedVBoxLayout(8))
	for i, item := range copies {
		pathLabel := widget.NewLabelWithStyle(item.Root, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
		pathLabel.Wrapping = fyne.TextWrapBreak
		pathLabel.Selectable = true
		meta := wrappedLabel(u.liveCopyMetaText(item, false))
		meta.Importance = widget.LowImportance
		metaLabels[i] = meta
		copyCards.Add(settingsSectionPanel(strings.ToUpper(u.tr(item.Name)), container.New(layout.NewCustomPaddedVBoxLayout(4),
			flushText(pathLabel),
			flushText(meta),
		)))
	}

	deleteSummary := wrappedLabel("")
	deleteSummary.Importance = widget.MediumImportance

	copyCharsCheck := widget.NewCheck(u.tr("Copy missing character profiles from the removed folder before deleting"), nil)
	copyCharsCheck.SetChecked(true)

	warning := wrappedLabel(u.tr("Close WoW first. The unchosen folder above will be permanently deleted."))
	warning.Importance = widget.WarningImportance

	statusLabel := wrappedLabel("")
	statusLabel.Importance = widget.LowImportance
	statusLabel.Hide()

	var (
		d          *dialog.CustomDialog
		radio      *widget.RadioGroup
		confirm    *widget.Check
		applyBtn   *widget.Button
		laterBtn   *widget.Button
		sizesReady bool
		cleaning   bool
	)

	unkeptCopies := func() []launcher.LiveClientCopy {
		var out []launcher.LiveClientCopy
		for i, item := range copies {
			if i != selectedIdx {
				out = append(out, item)
			}
		}
		return out
	}

	refreshDialogState := func() {
		removed := unkeptCopies()
		hasRemChars := false
		var totalBytes int64
		var blockReason string
		var removedParts []string
		for _, item := range removed {
			if item.Characters > 0 {
				hasRemChars = true
			}
			if item.SizeKnown {
				totalBytes += item.SizeBytes
			}
			if item.SizeError != "" && blockReason == "" {
				blockReason = item.SizeError
			}
			removedParts = append(removedParts, fmt.Sprintf("%s (%s)", u.tr(item.Name), item.Root))
		}
		if hasRemChars {
			copyCharsCheck.Show()
		} else {
			copyCharsCheck.Hide()
		}
		switch {
		case blockReason != "":
			deleteSummary.Importance = widget.DangerImportance
			deleteSummary.SetText(u.tr("Cannot remove %s: %s", strings.Join(removedParts, ", "), u.tr.diagnostic(blockReason)))
		case !sizesReady:
			deleteSummary.Importance = widget.LowImportance
			deleteSummary.SetText(u.tr("Will delete: %s · calculating size…", strings.Join(removedParts, ", ")))
		default:
			deleteSummary.Importance = widget.MediumImportance
			deleteSummary.SetText(u.tr("Will delete: %s · frees %s", strings.Join(removedParts, ", "), formatBytes(totalBytes)))
		}
		deleteSummary.Refresh()
		canDelete := sizesReady && blockReason == "" && confirm.Checked && !cleaning
		setEnabled(confirm, sizesReady && blockReason == "" && !cleaning)
		setEnabled(applyBtn, canDelete)
	}

	confirm = widget.NewCheck(u.tr("I understand the unchosen folder above will be permanently deleted"), func(bool) {
		refreshDialogState()
	})
	confirm.Disable()

	radio = widget.NewRadioGroup(optionLabels, func(selected string) {
		idx, ok := labelToIndex[selected]
		if !ok || idx == selectedIdx {
			return
		}
		selectedIdx = idx
		if confirm.Checked {
			confirm.SetChecked(false)
		}
		refreshDialogState()
	})
	radio.Required = true
	radio.SetSelected(optionLabels[selectedIdx])

	laterBtn = widget.NewButton(u.tr("Decide later"), func() {
		if !cleaning {
			d.Hide()
		}
	})
	applyBtn = widget.NewButton(u.tr("Keep selected & delete other"), func() {
		if cleaning || !sizesReady || !confirm.Checked {
			return
		}
		if u.gameActionBusy() {
			statusLabel.Importance = widget.WarningImportance
			statusLabel.SetText(u.tr("Wait for the current game operation to finish before cleaning up."))
			statusLabel.Show()
			return
		}
		keepSlug := copies[selectedIdx].Slug
		copyMissingChars := copyCharsCheck.Visible() && copyCharsCheck.Checked
		u.mu.Lock()
		prefsSnapshot := u.prefs
		u.mu.Unlock()

		cleaning = true
		u.consolidating = true
		radio.Disable()
		copyCharsCheck.Disable()
		confirm.Disable()
		laterBtn.Disable()
		applyBtn.Disable()
		u.refreshSetup()
		statusLabel.Importance = widget.LowImportance
		if copyMissingChars {
			statusLabel.SetText(u.tr("Copying character profiles and removing extra folder…"))
		} else {
			statusLabel.SetText(u.tr("Removing extra folder…"))
		}
		statusLabel.Show()

		u.async(func(ctx context.Context) {
			res, err := launcher.ConsolidateLiveClients(ctx, prefsSnapshot, keepSlug, launcher.ConsolidateOptions{
				CopyMissingCharacters: copyMissingChars,
			})
			if ctx.Err() != nil {
				return
			}
			u.post(func() {
				cleaning = false
				u.consolidating = false
				if err != nil {
					radio.Enable()
					copyCharsCheck.Enable()
					laterBtn.Enable()
					refreshDialogState()
					u.refreshSetup()
					statusLabel.Importance = widget.DangerImportance
					statusLabel.SetText(u.tr("Could not clean up extra copy: %s", u.tr.diagnostic(err.Error())))
					statusLabel.Show()
					return
				}
				u.mu.Lock()
				u.prefs = res.Prefs
				u.mu.Unlock()
				if !u.hasSavedLoginFor("") {
					u.mu.Lock()
					u.prefs.SetAutoLogin(false)
					u.mu.Unlock()
				}
				u.save()
				if u.consolidateBanner != nil {
					u.consolidateBanner.Hide()
					if u.content != nil {
						u.content.Refresh()
					}
				}
				u.syncProfileControls()
				u.resetUpdate()
				if nextRoot := u.selectedRoot(); u.root != nil && u.root.Text != nextRoot {
					u.root.SetText(nextRoot)
				}
				u.clientTargetChanged()
				keptLabel := u.tr(res.KeptName)
				if res.CharactersCopied > 0 {
					u.status.SetText(u.tr("Kept %s · copied %d character profile(s) · freed %s.", keptLabel, res.CharactersCopied, formatBytes(res.FreedBytes)))
				} else {
					u.status.SetText(u.tr("Kept %s and removed extra copy · freed %s.", keptLabel, formatBytes(res.FreedBytes)))
				}
				d.Hide()
			})
		})
	})
	applyBtn.Importance = widget.DangerImportance
	applyBtn.Disable()

	refreshDialogState()

	body := container.NewVScroll(container.New(layout.NewCustomPaddedVBoxLayout(10),
		flushText(headline),
		flushText(intro),
		settingsSectionPanel(u.tr("CHOOSE COPY TO KEEP"), radio),
		copyCards,
		copyCharsCheck,
		flushText(deleteSummary),
		flushText(warning),
		confirm,
		flushText(statusLabel),
	))

	d = dialog.NewCustomWithoutButtons(u.tr("Clean up extra game copy"), body, u.w)
	d.SetButtons([]fyne.CanvasObject{laterBtn, applyBtn})
	d.SetOnClosed(func() {
		u.consolidateDialogOpen = false
	})
	size := u.w.Canvas().Size()
	d.Resize(fyne.NewSize(min(600, size.Width-32), min(560, size.Height-24)))
	d.Show()

	u.mu.Lock()
	prefsForSizes := u.prefs
	u.mu.Unlock()
	u.async(func(ctx context.Context) {
		sized := launcher.PopulateLiveCopySizes(ctx, prefsForSizes, copies)
		if ctx.Err() != nil {
			return
		}
		u.post(func() {
			copies = sized
			sizesReady = true
			for i, item := range copies {
				if i < len(metaLabels) {
					metaLabels[i].SetText(u.liveCopyMetaText(item, true))
				}
			}
			refreshDialogState()
		})
	})
}

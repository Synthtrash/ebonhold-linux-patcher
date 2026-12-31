package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

const (
	addonCategoryAll       = "all"
	addonCategoryServer    = "server"
	addonCategoryCurated   = "curated"
	addonCategoryUser      = "user"
	addonCategoryUntracked = "untracked"
)

type addonRow struct {
	addon   launcher.Addon
	state   string
	detail  string
	managed bool
	catalog bool
}

type addonSnapshot struct {
	rows         []addonRow
	conflicts    []launcher.AddonConflict
	chars        []launcher.AddonCharacter
	enableStates map[string]launcher.AddonEnableState
	barStatus    string
	homeStatus   string
}

func (r addonRow) isGitHub() bool {
	return r.addon.Source == launcher.AddonSourceGitHub
}

func (r addonRow) isLocal() bool {
	return r.addon.Source == launcher.AddonSourceLocal
}

func (r addonRow) category() string {
	if r.isLocal() {
		return addonCategoryUntracked
	}
	if !r.isGitHub() {
		return addonCategoryServer
	}
	if r.addon.Custom {
		return addonCategoryUser
	}
	return addonCategoryCurated
}

func (r addonRow) categoryLabel() string {
	switch r.category() {
	case addonCategoryServer:
		return "Server owners"
	case addonCategoryCurated:
		return "Curated"
	case addonCategoryUser:
		return "User added"
	case addonCategoryUntracked:
		return "Untracked"
	default:
		return "Server owners"
	}
}

func (r addonRow) categoryRank() int {
	switch r.category() {
	case addonCategoryServer:
		return 0
	case addonCategoryCurated:
		return 1
	case addonCategoryUser:
		return 2
	case addonCategoryUntracked:
		return 3
	default:
		return 4
	}
}

func (r addonRow) key() string {
	if r.isLocal() {
		return "local:" + r.addon.Slug
	}
	if r.isGitHub() {
		return "github:" + r.addon.Slug
	}
	return "official:" + strconv.FormatInt(r.addon.ID, 10)
}

func (u *launcherUI) setAddonStatus(text string) {
	u.setAddonStatusLines(text, text)
}

func (u *launcherUI) setAddonStatusLines(barText, homeText string) {
	u.addonStatus.SetText(barText)
	if u.homeAddonStatus != nil {
		u.homeAddonStatus.SetText(homeText)
	}
}

func (u *launcherUI) buildAddonsView() fyne.CanvasObject {
	u.addonStatus = widget.NewLabel(u.tr("Add-on status has not been checked."))
	u.addonStatus.Wrapping = fyne.TextWrapWord
	u.addonStatus.TextStyle.Bold = true

	u.addonProgress = widget.NewProgressBar()
	u.addonProgress.TextFormatter = func() string {
		return u.tr("Refreshing… %d%%", int(u.addonProgress.Value*100+0.5))
	}
	u.addonProgress.Hide()

	u.addonNotice = widget.NewLabel("")
	u.addonNotice.Wrapping = fyne.TextWrapWord
	u.addonNotice.Importance = widget.LowImportance
	u.addonNotice.Hide()

	u.addonConflictLabel = widget.NewLabel("")
	u.addonConflictLabel.Wrapping = fyne.TextWrapWord
	u.addonConflictLabel.Importance = widget.WarningImportance
	u.addonConflictBtn = widget.NewButton(u.tr("View conflicts…"), u.showAddonConflictsDialog)
	u.addonConflictBtn.Importance = widget.WarningImportance
	u.addonConflictBar = container.NewBorder(nil, nil, nil, u.addonConflictBtn, flushText(u.addonConflictLabel))
	u.addonConflictBar.Hide()

	u.loadCatalog = widget.NewButtonWithIcon(u.tr("Refresh catalog"), theme.ViewRefreshIcon(), func() { u.loadAddons(true) })
	u.addAddonBtn = widget.NewButtonWithIcon(u.tr("Add…"), theme.ContentAddIcon(), u.showAddAddonDialog)
	u.updateAllAddonsBtn = widget.NewButton(u.tr("Update all"), u.updateAllAddons)
	u.updateAllAddonsBtn.Importance = widget.HighImportance
	u.updateAllAddonsBtn.Disable()
	u.updateAllAddonsBtn.Hide()
	u.enableAddonsBtn = widget.NewButton(u.tr("Enable"), func() { u.setSelectedAddonsEnabled(true) })
	u.enableAddonsBtn.Disable()
	u.enableAddonsBtn.Hide()
	u.disableAddonsBtn = widget.NewButton(u.tr("Disable"), func() { u.setSelectedAddonsEnabled(false) })
	u.disableAddonsBtn.Disable()
	u.disableAddonsBtn.Hide()
	u.installAddon = widget.NewButton(u.tr("Install selected"), u.installSelectedAddons)
	u.installAddon.Importance = widget.HighImportance
	u.installAddon.Disable()
	u.installAddon.Hide()
	u.removeAddon = widget.NewButton(u.tr("Remove selected"), u.confirmRemoveAddons)
	u.removeAddon.Importance = widget.DangerImportance
	u.removeAddon.Disable()
	u.removeAddon.Hide()

	u.addonCharSelect = widget.NewSelect([]string{u.tr("All characters")}, func(selected string) {
		key := ""
		for _, ch := range u.addonCharacters {
			if ch.Label() == selected {
				key = ch.Key()
				break
			}
		}
		if key == u.addonCharacterKey {
			return
		}
		u.addonCharacterKey = key
		u.refreshLocalAddonStates()
	})
	u.addonCharSelect.SetSelected(u.tr("All characters"))
	u.addonCopyCharBtn = widget.NewButton(u.tr("Copy to alts…"), u.showCopyCharSettingsDialog)
	u.addonCharControls = container.NewHBox(container.New(minWidthLayout{width: 215}, u.addonCharSelect), u.addonCopyCharBtn)
	u.addonCharControls.Hide()

	rowInset := layout.NewCustomPaddedLayout(0, 0, 0, 12)
	u.addonListWidget = widget.NewList(
		func() int { return len(u.visibleAddonRows) },
		func() fyne.CanvasObject {
			check := widget.NewCheck("", nil)
			name := widget.NewLabel(" ")
			name.Truncation = fyne.TextTruncateEllipsis
			name.TextStyle.Bold = true
			author := widget.NewLabel(" ")
			author.Truncation = fyne.TextTruncateEllipsis
			author.Importance = widget.LowImportance
			source := widget.NewLabel(" ")
			source.Truncation = fyne.TextTruncateEllipsis
			source.Importance = widget.LowImportance
			toggle := widget.NewButton("On", nil)
			toggle.Importance = widget.MediumImportance
			toggle.Hide()
			badge := canvas.NewText(" ", hexColor(colorMuted))
			badge.TextSize = 13
			badge.Alignment = fyne.TextAlignTrailing
			row := container.New(addonRowLayout{}, check, name, author, source, toggle, badge)
			return container.New(rowInset, row)
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			if id < 0 || id >= len(u.visibleAddonRows) {
				return
			}
			entry := u.visibleAddonRows[id]
			row := item.(*fyne.Container).Objects[0].(*fyne.Container)
			check := row.Objects[0].(*widget.Check)
			name := row.Objects[1].(*widget.Label)
			author := row.Objects[2].(*widget.Label)
			source := row.Objects[3].(*widget.Label)
			toggle := row.Objects[4].(*widget.Button)
			badge := row.Objects[5].(*canvas.Text)

			name.SetText(entry.addon.Name)
			authorText := strings.TrimSpace(entry.addon.Author)
			if authorText == "" {
				if entry.category() == addonCategoryServer {
					authorText = "Ebonhold"
				} else {
					authorText = "—"
				}
			}
			author.SetText(authorText)
			source.SetText(u.tr(entry.categoryLabel()))

			key := entry.key()
			canToggle := entry.isInstalled() && len(entry.addon.Folders) > 0 && len(u.addonCharacters) > 0
			selectable := entry.catalog || entry.managed || canToggle
			check.OnChanged = nil
			check.SetChecked(selectable && u.addonSelected[key])
			setEnabled(check, selectable && !u.gameActionBusy())
			check.OnChanged = func(checked bool) {
				if u.gameActionBusy() || !selectable {
					return
				}
				if checked {
					u.addonSelected[key] = true
				} else {
					delete(u.addonSelected, key)
				}
				u.refreshAddonControls()
			}
			conflicts := u.addonConflictsFor(entry.addon)
			enableState := u.rowEnableState(entry)
			if canToggle {
				folders := append([]string(nil), entry.addon.Folders...)
				nextEnable := enableState == launcher.AddonDisabled
				switch enableState {
				case launcher.AddonDisabled:
					toggle.SetText(u.tr("Off"))
					toggle.Importance = widget.LowImportance
				case launcher.AddonMixed:
					toggle.SetText(u.tr("Mix"))
					toggle.Importance = widget.WarningImportance
				default:
					toggle.SetText(u.tr("On"))
					toggle.Importance = widget.MediumImportance
				}
				toggle.OnTapped = func() {
					u.applyAddonsEnabled(folders, nextEnable)
				}
				setEnabled(toggle, !u.gameActionBusy())
				toggle.Show()
			} else {
				toggle.OnTapped = nil
				toggle.Hide()
			}
			badgeText := u.tr(addonStateDisplay(entry.state))
			badgeColor := frostColors[addonStateColor(entry.state)]
			badgeBold := addonStateBold(entry.state)
			name.Importance = widget.MediumImportance
			if enableState == launcher.AddonDisabled && entry.isInstalled() {
				badgeText = u.tr("Disabled")
				badgeColor = frostColors[theme.ColorNameDisabled]
				badgeBold = false
				name.Importance = widget.LowImportance
			} else if len(conflicts) > 0 {
				high := false
				for _, c := range conflicts {
					if c.Severity == launcher.ConflictHigh {
						high = true
						break
					}
				}
				badgeBold = true
				if high {
					name.Importance = widget.DangerImportance
					badgeColor = frostColors[theme.ColorNameError]
					badgeText = u.tr("Conflict (%d)", len(conflicts))
				} else {
					name.Importance = widget.WarningImportance
					badgeColor = frostColors[theme.ColorNameWarning]
					badgeText = u.tr("Warning (%d)", len(conflicts))
				}
			} else if enableState == launcher.AddonMixed && entry.isInstalled() {
				badgeText = u.tr("Mixed")
				badgeColor = frostColors[theme.ColorNameWarning]
				badgeBold = false
			}
			badge.Text = badgeText
			badge.Color = badgeColor
			badge.TextStyle.Bold = badgeBold
			row.Refresh()
		},
	)

	makeColHeader := func(text string, align fyne.TextAlign) fyne.CanvasObject {
		t := canvas.NewText(strings.ToUpper(u.tr(text)), hexColor(colorMuted))
		t.TextSize = 11
		t.TextStyle.Bold = true
		t.Alignment = align
		if align == fyne.TextAlignLeading {
			return container.New(layout.NewCustomPaddedLayout(0, 0, 8, 0), t)
		}
		return t
	}
	headerInset := layout.NewCustomPaddedLayout(6, 4, 0, 12)
	tableHeader := container.NewVBox(
		container.New(headerInset, container.New(addonRowLayout{},
			layout.NewSpacer(),
			makeColHeader("Add-on", fyne.TextAlignLeading),
			makeColHeader("Author", fyne.TextAlignLeading),
			makeColHeader("Source", fyne.TextAlignLeading),
			makeColHeader("Active", fyne.TextAlignCenter),
			makeColHeader("Status", fyne.TextAlignTrailing),
		)),
		widget.NewSeparator(),
	)

	u.addonListWidget.OnSelected = func(id widget.ListItemID) {
		if id < 0 || id >= len(u.visibleAddonRows) {
			return
		}
		row := u.visibleAddonRows[id]
		u.addonListWidget.UnselectAll()
		u.showAddonDetailDialog(row)
	}

	u.addonEmptyLabel = widget.NewLabel(u.tr("No catalog add-ons found."))
	u.addonEmptyLabel.Importance = widget.LowImportance
	u.addonEmpty = container.NewVBox(flushText(u.addonEmptyLabel))
	u.addonActive = container.NewBorder(tableHeader, nil, nil, nil, u.addonListWidget)
	u.addonListHost = container.NewStack(u.addonEmpty)

	categoryDefs := []struct {
		id    string
		label string
	}{
		{addonCategoryAll, "All"},
		{addonCategoryServer, "Server owners"},
		{addonCategoryCurated, "Curated"},
		{addonCategoryUser, "User added"},
		{addonCategoryUntracked, "Untracked"},
	}
	categoryButtons := make([]fyne.CanvasObject, 0, len(categoryDefs))
	for _, def := range categoryDefs {
		catID := def.id
		btn := widget.NewButton(u.tr(def.label), func() { u.setAddonCategory(catID) })
		u.addonCategoryBtns[catID] = btn
		categoryButtons = append(categoryButtons, btn)
	}
	u.refreshAddonCategoryButtons()

	categoryBar := container.NewHBox(categoryButtons...)
	refreshSlot := container.New(minWidthLayout{width: u.loadCatalog.MinSize().Width}, container.NewStack(u.loadCatalog, u.addonProgress))
	topActions := container.NewHBox(u.updateAllAddonsBtn, u.addAddonBtn, refreshSlot)
	u.addonSelectionBar = container.NewHBox(u.enableAddonsBtn, u.disableAddonsBtn, u.installAddon, u.removeAddon)
	u.addonSelectionBar.Hide()

	topControls := container.NewVBox(
		container.NewBorder(nil, nil, nil, topActions, flushText(u.addonStatus)),
		container.NewBorder(nil, nil, categoryBar, u.addonCharControls),
		u.addonSelectionBar,
		u.addonConflictBar,
		flushText(u.addonNotice),
	)
	addonCard := uiCard(container.NewBorder(topControls, nil, nil, nil, u.addonListHost))

	addonIntro := widget.NewLabel(u.tr("Browse official and GitHub add-ons, install or update them, or remove launcher-managed add-ons."))
	addonIntro.Wrapping = fyne.TextWrapWord
	header := container.NewVBox(headingText(u.tr("Add-ons"), 26), flushText(addonIntro))
	return container.NewBorder(header, nil, nil, nil, addonCard)
}

type addonRowLayout struct{}

func (addonRowLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	var h float32
	for _, o := range objects {
		if m := o.MinSize().Height; m > h {
			h = m
		}
	}
	return fyne.NewSize(360, max(h, 24))
}

func (addonRowLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) < 6 {
		return
	}
	const (
		checkW  float32 = 30
		sourceW float32 = 132
		toggleW float32 = 56
		statusW float32 = 124
		gap     float32 = 10
	)
	authorW := float32(122)
	if size.Width < 640 {
		authorW = 0
	}
	fixed := checkW + sourceW + toggleW + statusW + gap*4
	if authorW > 0 {
		fixed += authorW + gap
	}
	nameW := max(100, size.Width-fixed)

	place := func(obj fyne.CanvasObject, x, w float32) {
		h := obj.MinSize().Height
		if h <= 0 || h > size.Height {
			h = size.Height
		}
		y := (size.Height - h) / 2
		obj.Move(fyne.NewPos(x, y))
		obj.Resize(fyne.NewSize(w, h))
	}

	x := float32(0)
	place(objects[0], x, checkW)
	x += checkW + gap
	place(objects[1], x, nameW)
	x += nameW + gap
	if authorW > 0 {
		objects[2].Show()
		place(objects[2], x, authorW)
		x += authorW + gap
	} else {
		objects[2].Hide()
	}
	place(objects[3], x, sourceW)
	x += sourceW + gap
	place(objects[4], x, toggleW)
	x += toggleW + gap
	place(objects[5], x, statusW)
}

func addonStateDisplay(state string) string {
	switch state {
	case "CURRENT":
		return "Up to date"
	case "UPDATE AVAILABLE":
		return "Update available"
	case "REPAIR REQUIRED":
		return "Needs repair"
	case "NOT INSTALLED":
		return "Not installed"
	case "MANAGED BY LAUNCHER":
		return "Installed"
	case "IMPORTED":
		return "Imported"
	case "UNTRACKED":
		return "Local only"
	case "MISSING FILES":
		return "Missing files"
	default:
		return state
	}
}

func addonStateBold(state string) bool {
	switch state {
	case "CURRENT", "UPDATE AVAILABLE", "REPAIR REQUIRED", "MISSING FILES":
		return true
	default:
		return false
	}
}

func addonStateColor(state string) fyne.ThemeColorName {
	switch state {
	case "CURRENT":
		return theme.ColorNameSuccess
	case "UPDATE AVAILABLE", "REPAIR REQUIRED", "MISSING FILES":
		return theme.ColorNameWarning
	case "MANAGED BY LAUNCHER", "IMPORTED":
		return theme.ColorNamePrimary
	default:
		return theme.ColorNameDisabled
	}
}

func (u *launcherUI) showAddonDetailDialog(row addonRow) {
	titleState := u.tr(addonStateDisplay(row.state))
	titleColor := frostColors[addonStateColor(row.state)]
	if u.rowEnableState(row) == launcher.AddonDisabled && row.isInstalled() {
		titleState = u.tr("Disabled")
		titleColor = frostColors[theme.ColorNameDisabled]
	} else if conflicts := u.addonConflictsFor(row.addon); len(conflicts) > 0 {
		high := false
		for _, c := range conflicts {
			if c.Severity == launcher.ConflictHigh {
				high = true
				break
			}
		}
		if high {
			titleState = u.tr("Conflict (%d)", len(conflicts))
			titleColor = frostColors[theme.ColorNameError]
		} else {
			titleState = u.tr("Warning (%d)", len(conflicts))
			titleColor = frostColors[theme.ColorNameWarning]
		}
	}
	statusText := canvas.NewText(titleState, titleColor)
	statusText.TextStyle.Bold = true
	statusText.TextSize = 13

	sourceParts := []string{u.tr(row.categoryLabel())}
	if row.addon.Author != "" {
		sourceParts = append(sourceParts, u.tr("by %s", row.addon.Author))
	}
	if row.isGitHub() && row.addon.Repo != "" {
		sourceParts = append(sourceParts, row.addon.Repo)
	}
	var releaseParts []string
	if row.addon.Version != "" && row.addon.Version != "HEAD" {
		releaseParts = append(releaseParts, row.addon.Version)
	}
	if bytes, ok := parseAddonSize(row.addon.FileSizeBytes); ok && bytes > 0 {
		releaseParts = append(releaseParts, formatBytes(bytes))
	}
	if formatted := u.formatAddonDate(row.addon.UpdatedAt); formatted != "" {
		releaseParts = append(releaseParts, u.tr("Updated %s", formatted))
	}

	sourceLabel := wrappedLabel(strings.Join(sourceParts, " · "))
	sourceLabel.Importance = widget.LowImportance
	var metaBlock fyne.CanvasObject = sourceLabel
	if len(releaseParts) > 0 {
		releaseLabel := wrappedLabel(strings.Join(releaseParts, " · "))
		releaseLabel.Importance = widget.LowImportance
		metaBlock = container.NewVBox(sourceLabel, releaseLabel)
	}

	desc := strings.TrimSpace(row.addon.Description)
	if desc == "" {
		if row.managed {
			desc = u.tr("Managed by this launcher.")
		} else if row.isGitHub() {
			desc = u.tr("Community add-on from GitHub.")
		} else {
			desc = u.tr("Available in the official Ebonhold catalog.")
		}
	}
	descLabel := wrappedLabel(desc)

	sections := []fyne.CanvasObject{
		metaBlock,
		widget.NewSeparator(),
		descLabel,
	}
	if len(row.addon.Folders) > 2 {
		folderLines := wrappedLabel(strings.Join(row.addon.Folders, "\n"))
		folderLines.Importance = widget.LowImportance
		acc := widget.NewAccordion(widget.NewAccordionItem(u.tr("Installed folders (%d)", len(row.addon.Folders)), folderLines))
		sections = append(sections, acc)
	} else if len(row.addon.Folders) > 0 {
		folderLabel := wrappedLabel(u.tr("Folders: %s", strings.Join(row.addon.Folders, ", ")))
		folderLabel.Importance = widget.LowImportance
		sections = append(sections, folderLabel)
	}
	if conflicts := u.addonConflictsFor(row.addon); len(conflicts) > 0 {
		warnHeading := widget.NewLabelWithStyle(u.tr("Compatibility warnings"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		warnHeading.Importance = widget.DangerImportance
		sections = append(sections, widget.NewSeparator(), warnHeading)
		for _, c := range conflicts {
			item := wrappedLabel("• " + c.Summary)
			if c.Severity == launcher.ConflictHigh {
				item.Importance = widget.DangerImportance
			} else {
				item.Importance = widget.WarningImportance
			}
			sections = append(sections, item)
		}
	}

	var closeDialog func()
	var actions []fyne.CanvasObject
	if row.catalog {
		label := u.tr("Install")
		primary := true
		if row.state == "UPDATE AVAILABLE" {
			label = u.tr("Update")
		} else if row.state == "REPAIR REQUIRED" {
			label = u.tr("Repair")
		} else if row.isInstalled() {
			label = u.tr("Reinstall")
			primary = false
		}
		installBtn := widget.NewButton(label, func() {
			closeDialog()
			if row.isGitHub() {
				u.installAddonBatch(nil, []string{row.addon.Slug})
			} else {
				u.installAddonBatch([]int64{row.addon.ID}, nil)
			}
		})
		if primary {
			installBtn.Importance = widget.HighImportance
		}
		setEnabled(installBtn, !u.gameActionBusy())
		actions = append(actions, installBtn)
	}
	if row.isInstalled() && len(row.addon.Folders) > 0 && len(u.addonCharacters) > 0 {
		enable := u.rowEnableState(row) == launcher.AddonDisabled
		label := u.tr("Disable")
		if enable {
			label = u.tr("Enable")
		}
		toggleBtn := widget.NewButton(label, func() {
			closeDialog()
			u.applyAddonsEnabled(row.addon.Folders, enable)
		})
		if enable {
			toggleBtn.Importance = widget.HighImportance
		}
		setEnabled(toggleBtn, !u.gameActionBusy())
		actions = append(actions, toggleBtn)
	}
	if row.managed {
		removeBtn := widget.NewButton(u.tr("Remove"), func() {
			closeDialog()
			u.addonSelected[row.key()] = true
			u.confirmRemoveAddons()
		})
		removeBtn.Importance = widget.LowImportance
		setEnabled(removeBtn, !u.gameActionBusy())
		actions = append(actions, removeBtn)
	}
	if row.isGitHub() && row.addon.Custom {
		forgetBtn := widget.NewButton(u.tr("Forget custom repo"), func() {
			closeDialog()
			u.forgetCustomRepo(row.addon.Slug, row.addon.Repo)
		})
		forgetBtn.Importance = widget.LowImportance
		setEnabled(forgetBtn, !u.gameActionBusy())
		actions = append(actions, forgetBtn)
	}
	closeBtn := widget.NewButton(u.tr("Close"), func() { closeDialog() })
	footer := container.NewVBox(
		widget.NewSeparator(),
		container.NewHBox(append(actions, layout.NewSpacer(), closeBtn)...),
	)

	scrollInset := layout.NewCustomPaddedLayout(4, 8, 0, 16)
	scroll := container.NewVScroll(container.New(scrollInset, container.NewVBox(sections...)))
	scroll.SetMinSize(fyne.NewSize(480, 190))
	body := container.NewBorder(nil, footer, nil, nil, scroll)
	closeDialog = showDismissibleDialogWithBadge(u.w, row.addon.Name, container.NewCenter(statusText), body, fyne.NewSize(560, 380))
}

type minWidthLayout struct {
	width float32
}

func (l minWidthLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	var h float32
	var w float32
	for _, o := range objects {
		m := o.MinSize()
		if m.Width > w {
			w = m.Width
		}
		if m.Height > h {
			h = m.Height
		}
	}
	return fyne.NewSize(max(w, l.width), h)
}

func (l minWidthLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objects {
		o.Move(fyne.NewPos(0, 0))
		o.Resize(size)
	}
}

type tapShield struct {
	widget.BaseWidget
	fill   color.Color
	border color.Color
	onTap  func()
}

func newTapShield(fill, border color.Color, onTap func()) *tapShield {
	s := &tapShield{fill: fill, border: border, onTap: onTap}
	s.ExtendBaseWidget(s)
	return s
}

func (s *tapShield) Tapped(*fyne.PointEvent) {
	if s.onTap != nil {
		s.onTap()
	}
}

func (s *tapShield) CreateRenderer() fyne.WidgetRenderer {
	rect := canvas.NewRectangle(s.fill)
	if s.border != nil {
		rect.StrokeColor = s.border
		rect.StrokeWidth = 1
		rect.CornerRadius = 8
	}
	return widget.NewSimpleRenderer(rect)
}

type centeredModalLayout struct {
	preferred fyne.Size
}

func (l centeredModalLayout) MinSize([]fyne.CanvasObject) fyne.Size {
	return fyne.Size{}
}

func (l centeredModalLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) < 2 {
		return
	}
	objects[0].Move(fyne.NewPos(0, 0))
	objects[0].Resize(size)

	w := min(l.preferred.Width, max(280, size.Width-32))
	h := min(l.preferred.Height, max(220, size.Height-48))
	x := (size.Width - w) / 2
	y := (size.Height - h) / 2
	objects[1].Move(fyne.NewPos(x, y))
	objects[1].Resize(fyne.NewSize(w, h))
}

func showDismissibleDialog(w fyne.Window, title string, body fyne.CanvasObject, preferred fyne.Size) func() {
	return showDismissibleDialogWithBadge(w, title, nil, body, preferred)
}

func showDismissibleDialogWithBadge(w fyne.Window, title string, badge, body fyne.CanvasObject, preferred fyne.Size) func() {
	overlays := w.Canvas().Overlays()
	var layer *fyne.Container
	closeFn := func() {
		if layer != nil {
			overlays.Remove(layer)
			layer = nil
		}
	}
	scrim := newTapShield(color.NRGBA{A: 145}, nil, closeFn)
	cardBG := newTapShield(hexColor(colorCard), hexColor(colorBorder), nil)
	heading := headingText(title, 18)
	var headerRow fyne.CanvasObject = heading
	if badge != nil {
		headerRow = container.NewBorder(nil, nil, nil, badge, heading)
	}
	cardContent := container.New(layout.NewCustomPaddedLayout(14, 14, 16, 16),
		container.NewBorder(container.NewVBox(headerRow, widget.NewSeparator()), nil, nil, nil, body),
	)
	card := container.NewStack(cardBG, cardContent)
	layer = container.New(centeredModalLayout{preferred: preferred}, scrim, card)
	layer.Resize(w.Canvas().Size())
	overlays.Add(layer)
	return closeFn
}

func (r addonRow) isInstalled() bool {
	return r.state != "NOT INSTALLED"
}

func (u *launcherUI) rowEnableState(row addonRow) launcher.AddonEnableState {
	if !row.isInstalled() || len(row.addon.Folders) == 0 || len(u.addonEnableStates) == 0 {
		return launcher.AddonEnabled
	}
	var sawEnabled, sawDisabled bool
	for _, folder := range row.addon.Folders {
		switch u.addonEnableStates[strings.ToLower(folder)] {
		case launcher.AddonDisabled:
			sawDisabled = true
		case launcher.AddonMixed:
			return launcher.AddonMixed
		default:
			sawEnabled = true
		}
	}
	if sawEnabled && sawDisabled {
		return launcher.AddonMixed
	}
	if sawDisabled {
		return launcher.AddonDisabled
	}
	return launcher.AddonEnabled
}

func (u *launcherUI) setAddonCharacters(chars []launcher.AddonCharacter, states map[string]launcher.AddonEnableState) {
	u.addonCharacters = chars
	u.addonEnableStates = states
	if u.addonCharControls == nil || u.addonCharSelect == nil {
		return
	}
	if len(chars) == 0 {
		u.addonCharacterKey = ""
		u.addonCharControls.Hide()
		return
	}
	options := make([]string, 0, len(chars)+1)
	allLabel := u.tr("All characters")
	options = append(options, allLabel)
	selectedLabel := allLabel
	foundSelected := u.addonCharacterKey == ""
	for _, ch := range chars {
		label := ch.Label()
		options = append(options, label)
		if ch.Key() == u.addonCharacterKey {
			selectedLabel = label
			foundSelected = true
		}
	}
	if !foundSelected {
		u.addonCharacterKey = ""
		selectedLabel = allLabel
	}
	u.addonCharSelect.Options = options
	u.addonCharSelect.Selected = selectedLabel
	u.addonCharSelect.Refresh()
	setEnabled(u.addonCopyCharBtn, len(chars) >= 2 && !u.gameActionBusy())
	u.addonCharControls.Show()
}

func (u *launcherUI) setSelectedAddonsEnabled(enable bool) {
	var folders []string
	seen := make(map[string]bool)
	for _, row := range u.addonRows {
		if !u.addonSelected[row.key()] || !row.isInstalled() {
			continue
		}
		for _, f := range row.addon.Folders {
			lower := strings.ToLower(f)
			if !seen[lower] {
				seen[lower] = true
				folders = append(folders, f)
			}
		}
	}
	if len(folders) == 0 {
		return
	}
	u.applyAddonsEnabled(folders, enable)
}

// refreshLocalAddonStates re-reads AddOns.txt states and local conflicts in place
// without clearing rows or hitting the network, avoiding full-list redraw flicker.
func (u *launcherUI) refreshLocalAddonStates() {
	rootPath, err := u.clientRoot()
	if err != nil {
		return
	}
	profile := u.selectedGame()
	charKey := u.addonCharacterKey
	u.mu.Lock()
	target := u.addonTarget
	u.mu.Unlock()
	rowsSnap := append([]addonRow(nil), u.addonRows...)
	var allFolders []string
	var tracked, untracked, updates, repairs int
	for _, row := range rowsSnap {
		allFolders = append(allFolders, row.addon.Folders...)
		if row.isLocal() {
			untracked++
		} else if row.isInstalled() {
			tracked++
			if row.state == "REPAIR REQUIRED" {
				repairs++
			} else if row.state == "UPDATE AVAILABLE" {
				updates++
			}
		}
	}
	manager := launcher.NewAddonManager(u.api, rootPath)
	u.async(func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		chars, _ := manager.ListAddonCharacters()
		disabledFolders, _ := manager.DisabledFolders(charKey)
		conflicts, _ := manager.CheckConflicts(disabledFolders...)
		states, _ := manager.AddonStates(charKey, allFolders)
		u.post(func() {
			if !u.addonTargetMatches(profile, rootPath, target) {
				return
			}
			u.setAddonCharacters(chars, states)
			u.setAddonConflicts(conflicts)
			barStatus, homeStatus := u.formatAddonSummary(profile, tracked, untracked, updates, repairs, len(conflicts))
			u.setAddonStatusLines(barStatus, homeStatus)
			if len(u.addonRows) > 0 {
				u.saveAddonSnapshot(profile+"\x00"+rootPath, u.addonRows, conflicts, chars, states, barStatus, homeStatus)
			}
			u.refreshAddonControls()
		})
	})
}

func (u *launcherUI) applyAddonsEnabled(folders []string, enable bool) {
	if u.gameActionBusy() || len(folders) == 0 {
		return
	}
	rootPath, err := u.clientRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	profile := u.selectedGame()
	charKey := u.addonCharacterKey
	u.mu.Lock()
	target := u.addonTarget
	u.mu.Unlock()
	rowsSnap := append([]addonRow(nil), u.addonRows...)
	var allFolders []string
	var tracked, untracked, updates, repairs int
	for _, row := range rowsSnap {
		allFolders = append(allFolders, row.addon.Folders...)
		if row.isLocal() {
			untracked++
		} else if row.isInstalled() {
			tracked++
			if row.state == "REPAIR REQUIRED" {
				repairs++
			} else if row.state == "UPDATE AVAILABLE" {
				updates++
			}
		}
	}
	manager := launcher.NewAddonManager(u.api, rootPath)
	u.async(func(ctx context.Context) {
		_, err := manager.SetAddonsEnabled(charKey, folders, enable)
		if err != nil || ctx.Err() != nil {
			u.post(func() {
				if err != nil && u.addonTargetMatches(profile, rootPath, target) {
					u.showErr(u.tr("Add-on state update failed"), err)
				}
			})
			return
		}
		disabledFolders, _ := manager.DisabledFolders(charKey)
		conflicts, _ := manager.CheckConflicts(disabledFolders...)
		states, _ := manager.AddonStates(charKey, allFolders)
		u.post(func() {
			if !u.addonTargetMatches(profile, rootPath, target) {
				return
			}
			u.addonEnableStates = states
			u.setAddonConflicts(conflicts)
			u.setAddonStatusLines(u.formatAddonSummary(profile, tracked, untracked, updates, repairs, len(conflicts)))
			u.refreshAddonControls()
		})
	})
}

func (u *launcherUI) showCopyCharSettingsDialog() {
	if u.gameActionBusy() || len(u.addonCharacters) < 2 {
		return
	}
	rootPath, err := u.clientRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	chars := append([]launcher.AddonCharacter(nil), u.addonCharacters...)
	labels := make([]string, len(chars))
	keyByLabel := make(map[string]string, len(chars))
	defaultSource := chars[0].Label()
	for i, ch := range chars {
		labels[i] = ch.Label()
		keyByLabel[labels[i]] = ch.Key()
		if ch.Key() == u.addonCharacterKey {
			defaultSource = labels[i]
		}
	}

	targetSelected := make(map[string]bool)
	targetBox := container.NewVBox()
	var sourceSelect *widget.Select
	rebuildTargets := func() {
		srcKey := keyByLabel[sourceSelect.Selected]
		delete(targetSelected, srcKey)
		targetBox.Objects = nil
		for _, ch := range chars {
			if ch.Key() == srcKey {
				continue
			}
			key := ch.Key()
			chk := widget.NewCheck(ch.Label(), func(on bool) {
				if on {
					targetSelected[key] = true
				} else {
					delete(targetSelected, key)
				}
			})
			chk.SetChecked(targetSelected[key])
			targetBox.Add(chk)
		}
		targetBox.Refresh()
	}

	sourceSelect = widget.NewSelect(labels, func(string) { rebuildTargets() })
	sourceSelect.Selected = defaultSource
	rebuildTargets()

	selectAllBtn := widget.NewButton(u.tr("Select all"), func() {
		srcKey := keyByLabel[sourceSelect.Selected]
		for _, ch := range chars {
			if ch.Key() != srcKey {
				targetSelected[ch.Key()] = true
			}
		}
		rebuildTargets()
	})
	clearBtn := widget.NewButton(u.tr("Clear"), func() {
		clear(targetSelected)
		rebuildTargets()
	})

	optAddons := widget.NewCheck(u.tr("Enabled add-ons (AddOns.txt)"), nil)
	optAddons.SetChecked(true)
	optSV := widget.NewCheck(u.tr("Per-character add-on settings (SavedVariables)"), nil)
	optSV.SetChecked(true)
	optMacros := widget.NewCheck(u.tr("Macros & keybinds"), nil)
	optChat := widget.NewCheck(u.tr("Chat & window layout"), nil)

	errLabel := widget.NewLabel("")
	errLabel.Wrapping = fyne.TextWrapWord
	errLabel.Importance = widget.DangerImportance
	errLabel.Hide()

	hint := wrappedLabel(u.tr("Close WoW first. Existing target files are backed up automatically."))
	hint.Importance = widget.LowImportance

	targetScroll := container.NewVScroll(container.New(layout.NewCustomPaddedLayout(0, 4, 0, 14), targetBox))
	targetScroll.SetMinSize(fyne.NewSize(0, 220))

	var closeDialog func()
	stepStack := container.NewStack()

	step1Header := container.NewVBox(
		widget.NewLabelWithStyle(u.tr("Step 1 of 2 · Choose characters"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		widget.NewLabel(u.tr("Copy from")),
		sourceSelect,
		container.NewBorder(nil, nil, widget.NewLabelWithStyle(u.tr("Copy to"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}), container.NewHBox(selectAllBtn, clearBtn)),
	)
	step1Err := widget.NewLabel("")
	step1Err.Wrapping = fyne.TextWrapWord
	step1Err.Importance = widget.DangerImportance
	step1Err.Hide()

	step2Summary := wrappedLabel("")
	step2Summary.Importance = widget.LowImportance

	var step1View, step2View fyne.CanvasObject

	cancelBtn1 := widget.NewButton(u.tr("Cancel"), func() { closeDialog() })
	nextBtn := widget.NewButton(u.tr("Next"), func() {
		srcKey := keyByLabel[sourceSelect.Selected]
		count := 0
		for _, ch := range chars {
			if targetSelected[ch.Key()] && ch.Key() != srcKey {
				count++
			}
		}
		if count == 0 {
			step1Err.SetText(u.tr("Select at least one target character."))
			step1Err.Show()
			return
		}
		step1Err.Hide()
		errLabel.Hide()
		step2Summary.SetText(u.tr("Copying from %s to %d character(s).", sourceSelect.Selected, count))
		stepStack.Objects = []fyne.CanvasObject{step2View}
		stepStack.Refresh()
	})
	nextBtn.Importance = widget.HighImportance

	backBtn := widget.NewButton(u.tr("Back"), func() {
		errLabel.Hide()
		stepStack.Objects = []fyne.CanvasObject{step1View}
		stepStack.Refresh()
	})
	cancelBtn2 := widget.NewButton(u.tr("Cancel"), func() { closeDialog() })
	copyBtn := widget.NewButton(u.tr("Copy settings"), func() {
		srcKey := keyByLabel[sourceSelect.Selected]
		var targets []string
		for _, ch := range chars {
			if targetSelected[ch.Key()] && ch.Key() != srcKey {
				targets = append(targets, ch.Key())
			}
		}
		opts := launcher.CharacterCopyOptions{
			AddOnsList:     optAddons.Checked,
			SavedVariables: optSV.Checked,
			MacrosAndBinds: optMacros.Checked,
			ChatAndLayout:  optChat.Checked,
		}
		if !opts.AddOnsList && !opts.SavedVariables && !opts.MacrosAndBinds && !opts.ChatAndLayout {
			errLabel.SetText(u.tr("Select at least one setting type to copy."))
			errLabel.Show()
			return
		}
		closeDialog()
		profile := u.selectedGame()
		u.mu.Lock()
		target := u.addonTarget
		u.mu.Unlock()
		manager := launcher.NewAddonManager(u.api, rootPath)
		u.setAddonBusy(true)
		u.async(func(context.Context) {
			copied, err := manager.CopyCharacterSettings(srcKey, targets, opts)
			u.post(func() {
				u.setAddonBusy(false)
				if !u.addonTargetMatches(profile, rootPath, target) {
					return
				}
				if err != nil {
					u.showErr(u.tr("Character copy failed"), err)
					return
				}
				u.addonNotice.SetText(u.tr("Copied settings from %s to %d character(s).", sourceSelect.Selected, copied))
				u.addonNotice.Show()
				u.refreshLocalAddonStates()
			})
		})
	})
	copyBtn.Importance = widget.HighImportance

	step1Footer := container.NewVBox(
		step1Err,
		widget.NewSeparator(),
		container.NewHBox(layout.NewSpacer(), cancelBtn1, nextBtn),
	)
	step1View = container.NewBorder(step1Header, step1Footer, nil, nil, targetScroll)

	step2Content := container.NewVBox(
		widget.NewLabelWithStyle(u.tr("Step 2 of 2 · Settings to copy"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		step2Summary,
		hint,
		widget.NewSeparator(),
		optAddons,
		optSV,
		optMacros,
		optChat,
		errLabel,
	)
	step2Footer := container.NewVBox(
		widget.NewSeparator(),
		container.NewHBox(backBtn, layout.NewSpacer(), cancelBtn2, copyBtn),
	)
	step2View = container.NewBorder(nil, step2Footer, nil, nil, step2Content)

	stepStack.Objects = []fyne.CanvasObject{step1View}
	closeDialog = showDismissibleDialog(u.w, u.tr("Copy character settings"), stepStack, fyne.NewSize(540, 480))
}

func (u *launcherUI) formatAddonSummary(profile string, tracked, untracked, updates, repairs, conflicts int) (barText, homeText string) {
	if tracked == 0 && untracked == 0 && conflicts == 0 {
		msg := u.profileShortName(profile) + " · " + u.tr("No add-ons installed")
		return msg, msg
	}

	var updateNote string
	if tracked > 0 {
		switch {
		case updates == 0 && repairs == 0:
			updateNote = u.tr("Up to date")
		case updates > 0 && repairs > 0:
			updateNote = u.tr("%d updates · %d need repair", updates, repairs)
		case updates == 1:
			updateNote = u.tr("1 update available")
		case updates > 1:
			updateNote = u.tr("%d updates available", updates)
		case repairs == 1:
			updateNote = u.tr("1 needs repair")
		default:
			updateNote = u.tr("%d need repair", repairs)
		}
	}

	barParts := []string{u.profileShortName(profile)}
	if tracked > 0 {
		barParts = append(barParts, u.tr("Tracked: %d", tracked))
		if updateNote != "" {
			barParts = append(barParts, updateNote)
		}
	}
	if untracked > 0 {
		barParts = append(barParts, u.tr("Untracked: %d", untracked))
	}
	if conflicts == 1 {
		barParts = append(barParts, u.tr("1 conflict"))
	} else if conflicts > 1 {
		barParts = append(barParts, u.tr("%d conflicts", conflicts))
	}

	var homeLines []string
	if tracked > 0 {
		line := u.tr("Tracked: %d", tracked)
		if updateNote != "" {
			line += " · " + updateNote
		}
		homeLines = append(homeLines, line)
	} else {
		homeLines = append(homeLines, u.tr("Tracked: %d", 0))
	}
	if untracked > 0 {
		homeLines = append(homeLines, u.tr("Untracked: %d", untracked))
	}
	if conflicts > 0 {
		homeLines = append(homeLines, u.tr("Conflicts: %d", conflicts))
	}
	return strings.Join(barParts, " · "), strings.Join(homeLines, "\n")
}

func (u *launcherUI) setAddonConflicts(conflicts []launcher.AddonConflict) {
	u.addonConflicts = conflicts
	if u.addonConflictBar == nil {
		return
	}
	if len(conflicts) == 0 {
		u.addonConflictBar.Hide()
		return
	}
	if len(conflicts) == 1 {
		u.addonConflictLabel.SetText(u.tr("1 potential add-on conflict detected."))
	} else {
		u.addonConflictLabel.SetText(u.tr("%d potential add-on conflicts detected.", len(conflicts)))
	}
	u.addonConflictBar.Show()
}

func (u *launcherUI) addonConflictsFor(addon launcher.Addon) []launcher.AddonConflict {
	if len(u.addonConflicts) == 0 {
		return nil
	}
	var out []launcher.AddonConflict
	for _, c := range u.addonConflicts {
		matched := false
		for _, folder := range c.Addons {
			for _, owned := range addon.Folders {
				if strings.EqualFold(folder, owned) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
			if strings.EqualFold(folder, addon.Name) || (addon.Slug != "" && strings.EqualFold(folder, addon.Slug)) ||
				strings.HasPrefix(strings.ToLower(folder), strings.ToLower(addon.Name)+"-") {
				matched = true
				break
			}
		}
		if matched {
			out = append(out, c)
		}
	}
	return out
}

func (u *launcherUI) conflictsForAddon(addon launcher.Addon) []string {
	matches := u.addonConflictsFor(addon)
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, c := range matches {
		out = append(out, c.Summary)
	}
	return out
}

func (u *launcherUI) showAddonConflictsDialog() {
	if len(u.addonConflicts) == 0 {
		return
	}
	items := make([]fyne.CanvasObject, 0, len(u.addonConflicts)*2)
	for _, c := range u.addonConflicts {
		sev := u.tr("Warning")
		if c.Severity == launcher.ConflictHigh {
			sev = u.tr("Conflict")
		}
		title := widget.NewLabelWithStyle(fmt.Sprintf("[%s] %s (%s)", sev, c.Target, strings.Join(c.Addons, ", ")), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		title.Wrapping = fyne.TextWrapWord
		if c.Severity == launcher.ConflictHigh {
			title.Importance = widget.DangerImportance
		} else {
			title.Importance = widget.WarningImportance
		}
		summary := wrappedLabel(c.Summary)
		items = append(items, title, summary, widget.NewSeparator())
	}
	var closeDialog func()
	closeBtn := widget.NewButton(u.tr("Close"), func() { closeDialog() })
	scrollInset := layout.NewCustomPaddedLayout(0, 8, 0, 16)
	scroll := container.NewVScroll(container.New(scrollInset, container.NewVBox(items...)))
	scroll.SetMinSize(fyne.NewSize(520, 280))
	body := container.NewBorder(nil, container.NewHBox(layout.NewSpacer(), closeBtn), nil, nil, scroll)
	closeDialog = showDismissibleDialog(u.w, u.tr("Add-on compatibility check"), body, fyne.NewSize(600, 430))
}

func (u *launcherUI) customGitHubAddons() []launcher.GitHubAddonEntry {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]launcher.GitHubAddonEntry(nil), u.prefs.CustomGitHubAddons...)
}

func (u *launcherUI) showAddAddonDialog() {
	if u.gameActionBusy() {
		return
	}
	repoEntry := widget.NewEntry()
	repoEntry.SetPlaceHolder("https://github.com/owner/repo or owner/repo")
	nameEntry := widget.NewEntry()
	nameEntry.SetPlaceHolder(u.tr("Optional display name"))
	errLabel := widget.NewLabel("")
	errLabel.Wrapping = fyne.TextWrapWord
	errLabel.Importance = widget.DangerImportance
	errLabel.Hide()

	ghHint := wrappedLabel(u.tr("Downloads the latest GitHub release zip (or source archive) into Interface/AddOns. Only add repositories you trust."))
	ghHint.Importance = widget.LowImportance

	zipHint := wrappedLabel(u.tr("Unpacks a local add-on .zip into Interface/AddOns under the Untracked category."))
	zipHint.Importance = widget.LowImportance

	var closeDialog func()
	addBtn := widget.NewButton(u.tr("Add"), func() {
		u.mu.Lock()
		entry, err := u.prefs.AddCustomGitHubAddon(repoEntry.Text, nameEntry.Text)
		u.mu.Unlock()
		if err != nil {
			errLabel.SetText(err.Error())
			errLabel.Show()
			return
		}
		u.save()
		closeDialog()
		u.addonNotice.SetText(u.tr("Added custom GitHub add-on %s (%s).", entry.Name, entry.Repo))
		u.addonNotice.Show()
		u.refreshAddons()
	})
	addBtn.Importance = widget.HighImportance
	importBtn := widget.NewButton(u.tr("Choose .zip…"), func() {
		closeDialog()
		u.showImportAddonZipDialog()
	})
	importBtn.Importance = widget.HighImportance
	cancelBtn1 := widget.NewButton(u.tr("Cancel"), func() { closeDialog() })
	cancelBtn2 := widget.NewButton(u.tr("Cancel"), func() { closeDialog() })

	ghBody := container.NewBorder(
		container.NewVBox(ghHint, repoEntry, nameEntry, errLabel),
		container.NewVBox(widget.NewSeparator(), container.NewHBox(layout.NewSpacer(), cancelBtn1, addBtn)),
		nil, nil, layout.NewSpacer(),
	)
	zipBody := container.NewBorder(
		container.NewVBox(zipHint),
		container.NewVBox(widget.NewSeparator(), container.NewHBox(layout.NewSpacer(), cancelBtn2, importBtn)),
		nil, nil, layout.NewSpacer(),
	)

	modeStack := container.NewStack(ghBody)
	var ghTab, zipTab *widget.Button
	setMode := func(isZip bool) {
		if isZip {
			ghTab.Importance = widget.LowImportance
			zipTab.Importance = widget.HighImportance
			modeStack.Objects = []fyne.CanvasObject{zipBody}
		} else {
			ghTab.Importance = widget.HighImportance
			zipTab.Importance = widget.LowImportance
			modeStack.Objects = []fyne.CanvasObject{ghBody}
		}
		ghTab.Refresh()
		zipTab.Refresh()
		modeStack.Refresh()
	}
	ghTab = widget.NewButton(u.tr("GitHub repository"), func() { setMode(false) })
	ghTab.Importance = widget.HighImportance
	zipTab = widget.NewButton(u.tr("Local .zip"), func() { setMode(true) })
	zipTab.Importance = widget.LowImportance

	tabs := container.NewVBox(
		container.NewGridWithColumns(2, ghTab, zipTab),
		widget.NewSeparator(),
	)
	body := container.NewBorder(tabs, nil, nil, nil, modeStack)
	closeDialog = showDismissibleDialog(u.w, u.tr("Add add-on"), body, fyne.NewSize(500, 320))
}

func (u *launcherUI) showImportAddonZipDialog() {
	if u.gameActionBusy() {
		return
	}
	rootPath, err := u.clientRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	picker := dialog.NewFileOpen(func(reader fyne.URIReadCloser, err error) {
		if err != nil {
			u.showErr(u.tr("Import add-on (.zip)"), err)
			return
		}
		if reader == nil {
			return
		}
		zipPath := reader.URI().Path()
		_ = reader.Close()
		u.importAddonZipPath(rootPath, zipPath)
	}, u.w)
	picker.SetFilter(storage.NewExtensionFileFilter([]string{".zip"}))
	showSetupPicker(u.w, picker, u.tr("Import add-on (.zip)"))
}

func (u *launcherUI) importAddonZipPath(rootPath, zipPath string) {
	if u.gameActionBusy() {
		return
	}
	profile := u.selectedGame()
	u.mu.Lock()
	target := u.addonTarget
	u.mu.Unlock()
	manager := launcher.NewAddonManager(u.api, rootPath)
	u.addonNotice.Hide()
	u.setAddonBusy(true)
	u.setAddonStatus(u.tr("Importing %s…", filepath.Base(zipPath)))
	u.async(func(context.Context) {
		folders, err := manager.ImportLocalZip(zipPath)
		u.post(func() {
			u.setAddonBusy(false)
			if !u.addonTargetMatches(profile, rootPath, target) {
				return
			}
			if err != nil {
				u.setAddonStatus(u.tr("Add-on import failed") + " · " + err.Error())
				return
			}
			u.addonNotice.SetText(u.tr("Imported %s into Untracked.", strings.Join(folders, ", ")))
			u.addonNotice.Show()
			u.refreshAddons()
		})
	})
}

func (u *launcherUI) forgetCustomRepo(slug, repo string) {
	if u.gameActionBusy() {
		return
	}
	u.mu.Lock()
	removed := u.prefs.RemoveCustomGitHubAddon(slug)
	u.mu.Unlock()
	if !removed {
		return
	}
	u.save()
	u.addonNotice.SetText(u.tr("Removed %s from your custom GitHub add-on list.", repo))
	u.addonNotice.Show()
	u.refreshAddons()
}

func parseAddonSize(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func (u *launcherUI) formatAddonDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, raw)
	}
	if err != nil {
		return ""
	}
	month := u.tr(parsed.Month().String()[:3])
	return fmt.Sprintf("%d %s %d", parsed.Day(), month, parsed.Year())
}

func (u *launcherUI) addonTargetMatches(profile, rootPath string, target uint64) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	currentRoot, err := filepath.Abs(u.prefs.RootForProfile(profile))
	return u.addonTarget == target && u.prefs.GameSlug == profile && err == nil && currentRoot == rootPath
}

func (u *launcherUI) refreshAddons() { u.loadAddons(false) }

func (u *launcherUI) setAddonRows(rows []addonRow) {
	sorted := append([]addonRow(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].categoryRank() < sorted[j].categoryRank()
	})
	u.addonRows = sorted
	clear(u.addonSelected)
	u.applyAddonCategoryFilter()
}

func (u *launcherUI) setAddonCategory(category string) {
	if u.addonCategory == category {
		return
	}
	u.addonCategory = category
	u.refreshAddonCategoryButtons()
	u.applyAddonCategoryFilter()
}

func (u *launcherUI) refreshAddonCategoryButtons() {
	for id, btn := range u.addonCategoryBtns {
		if id == u.addonCategory {
			btn.Importance = widget.HighImportance
		} else {
			btn.Importance = widget.LowImportance
		}
		btn.Refresh()
	}
}

func (u *launcherUI) applyAddonCategoryFilter() {
	filtered := make([]addonRow, 0, len(u.addonRows))
	for _, row := range u.addonRows {
		if u.addonCategory == addonCategoryAll || row.category() == u.addonCategory {
			filtered = append(filtered, row)
		}
	}
	u.visibleAddonRows = filtered
	u.addonListWidget.UnselectAll()
	if len(filtered) == 0 {
		if u.addonEmptyLabel != nil {
			if len(u.addonRows) > 0 && u.addonCategory != addonCategoryAll {
				u.addonEmptyLabel.SetText(u.tr("No add-ons in this category."))
			} else if u.addonRefreshing {
				u.addonEmptyLabel.SetText(u.tr("Checking add-ons…"))
			} else {
				u.addonEmptyLabel.SetText(u.tr("No catalog add-ons found."))
			}
		}
		u.addonListHost.Objects[0] = u.addonEmpty
	} else {
		u.addonListHost.Objects[0] = u.addonActive
	}
	u.addonListWidget.Refresh()
	u.addonListHost.Refresh()
	u.refreshAddonControls()
}

func (u *launcherUI) refreshAddonControls() {
	busy := u.gameActionBusy()
	setEnabled(u.loadCatalog, !busy)
	if u.addAddonBtn != nil {
		setEnabled(u.addAddonBtn, !busy)
	}
	if u.addonCopyCharBtn != nil {
		setEnabled(u.addonCopyCharBtn, len(u.addonCharacters) >= 2 && !busy)
	}

	var installable, removable, updatable, canEnable, canDisable int
	for _, row := range u.addonRows {
		if row.catalog && (row.state == "UPDATE AVAILABLE" || row.state == "REPAIR REQUIRED") {
			updatable++
		}
		if !u.addonSelected[row.key()] {
			continue
		}
		if row.catalog {
			installable++
		}
		if row.managed {
			removable++
		}
		if row.isInstalled() && len(row.addon.Folders) > 0 && len(u.addonCharacters) > 0 {
			st := u.rowEnableState(row)
			if st == launcher.AddonDisabled || st == launcher.AddonMixed {
				canEnable++
			}
			if st == launcher.AddonEnabled || st == launcher.AddonMixed {
				canDisable++
			}
		}
	}
	setEnabled(u.updateAllAddonsBtn, !busy && updatable > 0)
	if updatable > 0 {
		u.updateAllAddonsBtn.Show()
	} else {
		u.updateAllAddonsBtn.Hide()
	}
	setEnabled(u.enableAddonsBtn, !busy && canEnable > 0)
	if canEnable > 0 {
		u.enableAddonsBtn.Show()
	} else {
		u.enableAddonsBtn.Hide()
	}
	setEnabled(u.disableAddonsBtn, !busy && canDisable > 0)
	if canDisable > 0 {
		u.disableAddonsBtn.Show()
	} else {
		u.disableAddonsBtn.Hide()
	}
	setEnabled(u.installAddon, !busy && installable > 0)
	if installable > 0 {
		u.installAddon.Show()
	} else {
		u.installAddon.Hide()
	}
	setEnabled(u.removeAddon, !busy && removable > 0)
	if removable > 0 {
		u.removeAddon.Show()
	} else {
		u.removeAddon.Hide()
	}
	if u.addonSelectionBar != nil {
		if canEnable > 0 || canDisable > 0 || installable > 0 || removable > 0 {
			u.addonSelectionBar.Show()
		} else {
			u.addonSelectionBar.Hide()
		}
	}
	if u.addonListWidget != nil {
		u.addonListWidget.Refresh()
	}
}

func (u *launcherUI) setAddonBusy(busy bool) {
	u.addonBusy = busy
	u.refreshSetup()
}

func (u *launcherUI) setAddonRefreshProgress(active bool, value float64) {
	u.addonRefreshing = active
	if u.addonProgress == nil || u.loadCatalog == nil {
		return
	}
	if !active {
		u.addonProgress.SetValue(0)
		u.addonProgress.Hide()
		u.loadCatalog.Show()
		return
	}
	if value < 0 {
		value = 0
	}
	if value > 1 {
		value = 1
	}
	u.addonProgress.SetValue(value)
	u.loadCatalog.Hide()
	u.addonProgress.Show()
}

func (u *launcherUI) saveAddonSnapshot(cacheKey string, rows []addonRow, conflicts []launcher.AddonConflict, chars []launcher.AddonCharacter, enableStates map[string]launcher.AddonEnableState, barStatus, homeStatus string) {
	if u.addonCache == nil {
		u.addonCache = make(map[string]addonSnapshot)
	}
	statesCopy := make(map[string]launcher.AddonEnableState, len(enableStates))
	for k, v := range enableStates {
		statesCopy[k] = v
	}
	u.addonCache[cacheKey] = addonSnapshot{
		rows:         append([]addonRow(nil), rows...),
		conflicts:    append([]launcher.AddonConflict(nil), conflicts...),
		chars:        append([]launcher.AddonCharacter(nil), chars...),
		enableStates: statesCopy,
		barStatus:    barStatus,
		homeStatus:   homeStatus,
	}
	u.addonLoadedKey = cacheKey
}

func (u *launcherUI) loadAddons(interactive bool) {
	if u.gameActionBusy() {
		return
	}
	profile := u.selectedGame()
	u.mu.Lock()
	u.addonTarget++
	target := u.addonTarget
	u.mu.Unlock()
	u.addonNotice.Hide()

	rootPath, err := u.clientRoot()
	if err != nil {
		u.addonLoadedKey = ""
		u.setAddonRefreshProgress(false, 0)
		u.setAddonConflicts(nil)
		u.setAddonRows(nil)
		u.setAddonStatus(u.tr("Choose a client folder to check add-ons."))
		return
	}
	cacheKey := profile + "\x00" + rootPath
	hasCached := false
	if u.addonLoadedKey == cacheKey && len(u.addonRows) > 0 {
		hasCached = true
	} else if snap, ok := u.addonCache[cacheKey]; ok && len(snap.rows) > 0 {
		u.addonLoadedKey = cacheKey
		u.setAddonCharacters(snap.chars, snap.enableStates)
		u.setAddonConflicts(snap.conflicts)
		u.setAddonRows(snap.rows)
		if snap.barStatus != "" {
			u.setAddonStatusLines(snap.barStatus, snap.homeStatus)
		}
		hasCached = true
	} else {
		u.addonLoadedKey = ""
		u.setAddonConflicts(nil)
		u.setAddonRows(nil)
	}
	manager := launcher.NewAddonManager(u.api, rootPath)
	ghClient := u.githubAddons
	customGH := u.customGitHubAddons()
	charKey := u.addonCharacterKey
	showProgress := interactive || !hasCached
	if showProgress {
		u.setAddonRefreshProgress(true, 0.15)
	} else {
		u.setAddonRefreshProgress(false, 0)
	}
	if !hasCached {
		u.setAddonStatus(u.tr("Checking add-ons for %s…", u.profileShortName(profile)))
		if u.addonEmptyLabel != nil {
			u.addonEmptyLabel.SetText(u.tr("Checking add-ons…"))
		}
	}
	u.async(func(ctx context.Context) {
		stepProgress := func(val float64) {
			if !showProgress {
				return
			}
			u.post(func() {
				if u.addonTargetMatches(profile, rootPath, target) {
					u.setAddonRefreshProgress(true, val)
				}
			})
		}
		var token string
		var authErr error
		var auth *launcher.Authenticator
		if interactive {
			auth = u.newAuthenticator(profile, rootPath, false)
			var manifest launcher.Manifest
			token, manifest, authErr = auth.Authenticate(ctx, false)
			if authErr == nil {
				u.showAuthWarning(auth)
				games := manifest.Data.Games
				u.post(func() {
					u.applyDiscoveredGames(games)
					if u.addonTargetMatches(profile, rootPath, target) {
						u.mu.Lock()
						u.statusTarget++
						u.mu.Unlock()
						u.refreshServerStatus()
					}
				})
			}
		} else {
			token, authErr = (&launcher.CredentialStore{Root: rootPath}).Token()
			if authErr == nil && token == "" {
				authErr = errors.New("no cached sign-in")
			}
		}
		if ctx.Err() != nil {
			return
		}
		var statuses []launcher.AddonStatus
		var checkErr error
		if authErr == nil {
			statuses, checkErr = manager.Check(ctx, token)
		}
		if ctx.Err() != nil {
			return
		}
		installed, localErr := manager.Installed()

		var ghStatuses []launcher.AddonStatus
		var ghErr error
		if ghClient != nil && ctx.Err() == nil {
			stepProgress(0.45)
			ghStatuses, ghErr = manager.CheckGitHub(ctx, ghClient, customGH...)
		}
		if ctx.Err() != nil {
			return
		}
		stepProgress(0.78)
		installedGH, localGHErr := manager.InstalledGitHub()
		var conflicts []launcher.AddonConflict
		var localFolders int
		var untrackedStatuses []launcher.AddonStatus
		var chars []launcher.AddonCharacter
		var enableStates map[string]launcher.AddonEnableState
		if ctx.Err() == nil {
			chars, _ = manager.ListAddonCharacters()
			disabledFolders, _ := manager.DisabledFolders(charKey)
			conflicts, _ = manager.CheckConflicts(disabledFolders...)
			localFolders = manager.LocalAddonFolderCount()
			if localFolders > 0 {
				var trackedNames []string
				for _, item := range statuses {
					if item.State != "NOT INSTALLED" {
						trackedNames = append(trackedNames, item.Addon.Name)
					}
				}
				for _, item := range ghStatuses {
					if item.State != "NOT INSTALLED" {
						trackedNames = append(trackedNames, item.Addon.Name)
					}
				}
				untrackedStatuses, _ = manager.UntrackedAddons(trackedNames...)
			}
			if len(chars) > 0 {
				var allFolders []string
				collect := func(list []launcher.AddonStatus) {
					for _, item := range list {
						allFolders = append(allFolders, item.Addon.Folders...)
					}
				}
				collect(statuses)
				collect(installed)
				collect(ghStatuses)
				collect(installedGH)
				collect(untrackedStatuses)
				enableStates, _ = manager.AddonStates(charKey, allFolders)
			}
		}
		appendUntrackedRows := func(rows []addonRow) []addonRow {
			for _, item := range untrackedStatuses {
				rows = append(rows, addonRow{
					addon:   item.Addon,
					state:   item.State,
					detail:  item.Detail,
					managed: item.State == "IMPORTED" || item.State == "MISSING FILES",
					catalog: false,
				})
			}
			return rows
		}
		managedGH := make(map[string]bool, len(installedGH))
		for _, item := range installedGH {
			managedGH[item.Addon.Slug] = true
		}

		appendGitHubRows := func(rows []addonRow, installedCount, updates, repairs *int) []addonRow {
			if ghClient != nil && ghErr == nil {
				for _, item := range ghStatuses {
					state := item.State
					if item.Detail == "repair required" {
						state = "REPAIR REQUIRED"
					}
					rows = append(rows, addonRow{
						addon:   item.Addon,
						state:   state,
						detail:  item.Detail,
						managed: managedGH[item.Addon.Slug],
						catalog: true,
					})
					if item.State != "NOT INSTALLED" {
						*installedCount++
					}
					if state == "REPAIR REQUIRED" {
						*repairs++
					} else if state == "UPDATE AVAILABLE" {
						*updates++
					}
				}
				return rows
			}
			for _, item := range installedGH {
				rows = append(rows, addonRow{
					addon:   item.Addon,
					state:   "MANAGED BY LAUNCHER",
					managed: true,
					catalog: false,
				})
				*installedCount++
			}
			return rows
		}

		if authErr != nil || checkErr != nil {
			rows := make([]addonRow, 0, len(installed)+len(ghStatuses)+len(installedGH))
			installedCount := 0
			updates := 0
			repairs := 0
			for _, item := range installed {
				rows = append(rows, addonRow{
					addon:   item.Addon,
					state:   "MANAGED BY LAUNCHER",
					managed: true,
					catalog: false,
				})
				installedCount++
			}
			rows = appendGitHubRows(rows, &installedCount, &updates, &repairs)
			rows = appendUntrackedRows(rows)
			u.post(func() {
				if !u.addonTargetMatches(profile, rootPath, target) {
					return
				}
				u.setAddonRefreshProgress(false, 0)
				if interactive && authErr != nil && !errors.Is(authErr, context.Canceled) {
					u.showDetails(u.tr("Add-on sign-in failed"), authDetails(authErr.Error(), auth))
				} else if interactive && auth != nil && auth.Warning != "" {
					u.showDetails(u.tr("Sign-in warning"), auth.Warning)
				}
				u.setAddonCharacters(chars, enableStates)
				u.setAddonConflicts(conflicts)
				u.setAddonRows(rows)
				var barStatus, homeStatus string
				if localErr != nil {
					barStatus = u.tr("Add-on status unavailable") + ": " + localErr.Error()
					homeStatus = barStatus
				} else if localGHErr != nil {
					barStatus = u.tr("Add-on status unavailable") + ": " + localGHErr.Error()
					homeStatus = barStatus
				} else if ghClient != nil && ghErr == nil && len(ghStatuses) > 0 {
					barStatus, homeStatus = u.formatAddonSummary(profile, installedCount, len(untrackedStatuses), updates, repairs, len(conflicts))
				} else if len(untrackedStatuses) > 0 {
					barStatus, homeStatus = u.formatAddonSummary(profile, installedCount, len(untrackedStatuses), updates, repairs, len(conflicts))
				} else if authErr != nil {
					if len(rows) > 0 {
						barStatus = u.tr("%s · %d launcher-managed", u.profileShortName(profile), len(rows))
					} else {
						barStatus = u.tr("Sign in to check the add-on catalog.")
					}
					homeStatus = barStatus
				} else {
					barStatus = u.tr("Catalog check unavailable") + ": " + checkErr.Error()
					homeStatus = barStatus
				}
				u.setAddonStatusLines(barStatus, homeStatus)
				u.saveAddonSnapshot(cacheKey, rows, conflicts, chars, enableStates, barStatus, homeStatus)
			})
			return
		}
		managedIDs := make(map[int64]bool, len(installed))
		for _, item := range installed {
			managedIDs[item.Addon.ID] = true
		}
		rows := make([]addonRow, 0, len(statuses)+len(ghStatuses)+len(installedGH))
		installedCount := 0
		updates := 0
		repairs := 0
		for _, item := range statuses {
			state := item.State
			if item.Detail == "repair required" {
				state = "REPAIR REQUIRED"
			}
			rows = append(rows, addonRow{
				addon:   item.Addon,
				state:   state,
				detail:  item.Detail,
				managed: managedIDs[item.Addon.ID],
				catalog: true,
			})
			if item.State != "NOT INSTALLED" {
				installedCount++
			}
			if state == "REPAIR REQUIRED" {
				repairs++
			} else if state == "UPDATE AVAILABLE" {
				updates++
			}
		}
		rows = appendGitHubRows(rows, &installedCount, &updates, &repairs)
		rows = appendUntrackedRows(rows)
		u.post(func() {
			if !u.addonTargetMatches(profile, rootPath, target) {
				return
			}
			u.setAddonRefreshProgress(false, 0)
			u.setAddonCharacters(chars, enableStates)
			u.setAddonConflicts(conflicts)
			u.setAddonRows(rows)
			barStatus, homeStatus := u.formatAddonSummary(profile, installedCount, len(untrackedStatuses), updates, repairs, len(conflicts))
			u.setAddonStatusLines(barStatus, homeStatus)
			u.saveAddonSnapshot(cacheKey, rows, conflicts, chars, enableStates, barStatus, homeStatus)
		})
	})
}

func (u *launcherUI) installAddonBatch(officialIDs []int64, githubSlugs []string) {
	if u.gameActionBusy() {
		return
	}
	rootPath, err := u.clientRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	total := len(officialIDs) + len(githubSlugs)
	if total == 0 {
		u.showErr(u.tr("Choose add-ons"), errors.New("select one or more catalog add-ons first"))
		return
	}
	profile := u.selectedGame()
	u.mu.Lock()
	target := u.addonTarget
	u.mu.Unlock()
	manager := launcher.NewAddonManager(u.api, rootPath)
	ghClient := u.githubAddons
	customGH := u.customGitHubAddons()
	u.addonNotice.Hide()
	u.setAddonBusy(true)
	u.async(func(ctx context.Context) {
		var err error
		if len(officialIDs) > 0 {
			auth := u.newAuthenticator(profile, rootPath, false)
			var token string
			token, _, err = auth.Authenticate(ctx, false)
			u.showAuthWarning(auth)
			if err == nil {
				err = manager.Install(ctx, token, officialIDs)
			}
		}
		if err == nil && len(githubSlugs) > 0 {
			err = manager.InstallGitHub(ctx, ghClient, githubSlugs, customGH...)
		}
		u.post(func() {
			u.setAddonBusy(false)
			if !u.addonTargetMatches(profile, rootPath, target) {
				return
			}
			if err != nil {
				u.setAddonStatus(u.tr("Add-on install failed") + " · " + err.Error())
				return
			}
			u.setAddonStatus(u.tr("Add-ons installed or updated: %d · refreshing status…", total))
			u.refreshAddons()
		})
	})
}

func (u *launcherUI) installSelectedAddons() {
	var officialIDs []int64
	var githubSlugs []string
	for _, row := range u.addonRows {
		if !row.catalog || !u.addonSelected[row.key()] {
			continue
		}
		if row.isGitHub() {
			githubSlugs = append(githubSlugs, row.addon.Slug)
		} else {
			officialIDs = append(officialIDs, row.addon.ID)
		}
	}
	u.installAddonBatch(officialIDs, githubSlugs)
}

func (u *launcherUI) updateAllAddons() {
	var officialIDs []int64
	var githubSlugs []string
	for _, row := range u.addonRows {
		if !row.catalog || (row.state != "UPDATE AVAILABLE" && row.state != "REPAIR REQUIRED") {
			continue
		}
		if row.isGitHub() {
			githubSlugs = append(githubSlugs, row.addon.Slug)
		} else {
			officialIDs = append(officialIDs, row.addon.ID)
		}
	}
	u.installAddonBatch(officialIDs, githubSlugs)
}

func (u *launcherUI) confirmRemoveAddons() {
	if u.gameActionBusy() {
		return
	}
	var officialIDs []int64
	var githubSlugs []string
	var importedSlugs []string
	for _, row := range u.addonRows {
		if !row.managed || !u.addonSelected[row.key()] {
			continue
		}
		if row.isLocal() {
			importedSlugs = append(importedSlugs, row.addon.Slug)
		} else if row.isGitHub() {
			githubSlugs = append(githubSlugs, row.addon.Slug)
		} else {
			officialIDs = append(officialIDs, row.addon.ID)
		}
	}
	total := len(officialIDs) + len(githubSlugs) + len(importedSlugs)
	if total == 0 {
		u.showErr(u.tr("Choose add-ons"), errors.New("select launcher-managed add-ons from the catalog first"))
		return
	}
	title := u.tr("Remove selected add-on?")
	if total > 1 {
		title = u.tr("Remove %d selected add-ons?", total)
	}
	message := wrappedLabel(u.tr("Launcher-managed add-on folders will be moved to a backup folder inside your game directory."))
	d := dialog.NewCustomConfirm(title, u.tr("Remove"), u.tr("Cancel"), message, func(ok bool) {
		if ok {
			u.removeAddonBatch(officialIDs, githubSlugs, importedSlugs)
		}
	}, u.w)
	d.Resize(fyne.NewSize(min(480, u.w.Canvas().Size().Width-32), 180))
	d.Show()
}

func (u *launcherUI) removeAddonBatch(officialIDs []int64, githubSlugs, importedSlugs []string) {
	if u.gameActionBusy() {
		return
	}
	rootPath, err := u.clientRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	profile := u.selectedGame()
	u.mu.Lock()
	target := u.addonTarget
	u.mu.Unlock()
	manager := launcher.NewAddonManager(u.api, rootPath)
	u.setAddonBusy(true)
	u.async(func(context.Context) {
		var lines []string
		var err error
		if len(officialIDs) > 0 {
			requested := make([]string, len(officialIDs))
			for i, id := range officialIDs {
				requested[i] = fmt.Sprint(id)
			}
			var officialLines []string
			officialLines, err = manager.Remove(strings.Join(requested, ","))
			lines = append(lines, officialLines...)
		}
		if err == nil && len(githubSlugs) > 0 {
			var ghLines []string
			ghLines, err = manager.RemoveGitHub(githubSlugs)
			lines = append(lines, ghLines...)
		}
		if err == nil && len(importedSlugs) > 0 {
			var impLines []string
			impLines, err = manager.RemoveImported(importedSlugs)
			lines = append(lines, impLines...)
		}
		u.post(func() {
			u.setAddonBusy(false)
			if !u.addonTargetMatches(profile, rootPath, target) {
				return
			}
			if err != nil {
				u.setAddonStatus(u.tr("Add-on removal failed") + " · " + err.Error())
				return
			}
			if len(lines) > 0 {
				u.addonNotice.SetText(strings.Join(lines, "\n"))
				u.addonNotice.Show()
			}
			u.setAddonStatus(u.tr("Add-ons removed · refreshing status…"))
			u.refreshAddons()
		})
	})
}

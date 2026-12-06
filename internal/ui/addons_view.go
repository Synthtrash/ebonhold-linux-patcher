package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

type addonRow struct {
	addon   launcher.Addon
	state   string
	detail  string
	managed bool
	catalog bool
}

func (u *launcherUI) setAddonStatus(text string) {
	u.addonStatus.SetText(text)
	if u.homeAddonStatus != nil {
		u.homeAddonStatus.SetText(text)
	}
}

func (u *launcherUI) buildAddonsView() fyne.CanvasObject {
	u.addonStatus = widget.NewLabel(u.tr("Add-on status has not been checked."))
	u.addonStatus.Wrapping = fyne.TextWrapWord

	u.addonNotice = widget.NewLabel("")
	u.addonNotice.Wrapping = fyne.TextWrapWord
	u.addonNotice.Importance = widget.LowImportance
	u.addonNotice.Hide()

	u.loadCatalog = widget.NewButton(u.tr("Refresh catalog"), func() { u.loadAddons(true) })
	u.updateAllAddonsBtn = widget.NewButton(u.tr("Update all"), u.updateAllAddons)
	u.updateAllAddonsBtn.Importance = widget.HighImportance
	u.updateAllAddonsBtn.Disable()
	u.installAddon = widget.NewButton(u.tr("Install selected"), u.installSelectedAddons)
	u.installAddon.Disable()
	u.removeAddon = widget.NewButton(u.tr("Remove selected"), u.confirmRemoveAddons)
	u.removeAddon.Disable()

	rowInset := layout.NewCustomPaddedLayout(0, 0, 0, 12)
	u.addonListWidget = widget.NewList(
		func() int { return len(u.addonRows) },
		func() fyne.CanvasObject {
			check := widget.NewCheck("", nil)
			name := widget.NewLabel(" ")
			name.Truncation = fyne.TextTruncateEllipsis
			name.TextStyle.Bold = true
			badge := canvas.NewText(" ", hexColor(colorMuted))
			badge.TextSize = 14
			row := container.NewBorder(nil, nil, check, container.NewCenter(badge), name)
			return container.New(rowInset, row)
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			if id < 0 || id >= len(u.addonRows) {
				return
			}
			entry := u.addonRows[id]
			row := item.(*fyne.Container).Objects[0].(*fyne.Container)
			name := row.Objects[0].(*widget.Label)
			check := row.Objects[1].(*widget.Check)
			badge := row.Objects[2].(*fyne.Container).Objects[0].(*canvas.Text)

			name.SetText(entry.addon.Name)
			check.OnChanged = nil
			check.SetChecked(u.addonSelected[entry.addon.ID])
			setEnabled(check, !u.gameActionBusy())
			addonID := entry.addon.ID
			check.OnChanged = func(checked bool) {
				if u.gameActionBusy() {
					return
				}
				if checked {
					u.addonSelected[addonID] = true
				} else {
					delete(u.addonSelected, addonID)
				}
				u.refreshAddonControls()
			}
			badge.Text = u.tr(entry.state)
			badge.Color = frostColors[addonStateColor(entry.state)]
			row.Refresh()
		},
	)

	u.addonDetailTitle = canvas.NewText("", hexColor(colorText))
	u.addonDetailTitle.TextStyle.Bold = true
	u.addonDetailMeta = widget.NewLabel("")
	u.addonDetailMeta.Importance = widget.LowImportance
	u.addonDetailMeta.Truncation = fyne.TextTruncateEllipsis
	u.addonDetailText = widget.NewLabel(u.tr("Select an add-on to view its details."))
	u.addonDetailText.Wrapping = fyne.TextWrapWord
	detailScroll := container.NewVScroll(container.New(rowInset, flushText(u.addonDetailText)))
	detailScroll.SetMinSize(fyne.NewSize(0, 64))

	u.addonInspector = container.NewVBox(
		widget.NewSeparator(),
		container.NewBorder(nil, nil, container.NewCenter(u.addonDetailTitle), flushText(u.addonDetailMeta)),
		detailScroll,
	)
	u.addonInspector.Hide()

	u.addonListWidget.OnSelected = func(id widget.ListItemID) {
		if id < 0 || id >= len(u.addonRows) {
			return
		}
		u.addonInspected = id
		u.showInspectedAddon()
		detailScroll.ScrollToTop()
		u.addonInspector.Show()
		u.addonActive.Refresh()
	}

	emptyLabel := widget.NewLabel(u.tr("No catalog add-ons found."))
	emptyLabel.Importance = widget.LowImportance
	u.addonEmpty = container.NewVBox(flushText(emptyLabel))
	u.addonActive = container.NewBorder(nil, u.addonInspector, nil, nil, u.addonListWidget)
	u.addonListHost = container.NewStack(u.addonEmpty)

	addonHelp := widget.NewLabel(u.tr("Select one or more catalog add-ons. Removal only affects add-ons managed by this launcher."))
	addonHelp.Wrapping = fyne.TextWrapWord

	topControls := container.NewVBox(
		flushText(u.addonStatus),
		flushText(addonHelp),
		container.NewGridWithColumns(4, u.loadCatalog, u.updateAllAddonsBtn, u.installAddon, u.removeAddon),
		flushText(u.addonNotice),
		widget.NewSeparator(),
	)
	addonCard := uiCard(container.NewBorder(topControls, nil, nil, nil, u.addonListHost))

	addonIntro := widget.NewLabel(u.tr("Browse the official catalog, select add-ons to install or update, or remove launcher-managed add-ons."))
	addonIntro.Wrapping = fyne.TextWrapWord
	header := container.NewVBox(headingText(u.tr("Add-ons"), 26), flushText(addonIntro))
	return container.NewBorder(header, nil, nil, nil, addonCard)
}

func addonStateColor(state string) fyne.ThemeColorName {
	switch state {
	case "CURRENT":
		return theme.ColorNameSuccess
	case "UPDATE AVAILABLE", "REPAIR REQUIRED":
		return theme.ColorNameWarning
	case "MANAGED BY LAUNCHER":
		return theme.ColorNamePrimary
	default:
		return theme.ColorNameDisabled
	}
}

func (u *launcherUI) showInspectedAddon() {
	if u.addonInspected < 0 || u.addonInspected >= len(u.addonRows) {
		u.addonInspector.Hide()
		return
	}
	row := u.addonRows[u.addonInspected]
	colorName := addonStateColor(row.state)
	u.addonDetailTitle.Text = row.addon.Name + " · " + u.tr(row.state)
	u.addonDetailTitle.Color = frostColors[colorName]
	u.addonDetailTitle.Refresh()

	var meta []string
	if bytes, ok := parseAddonSize(row.addon.FileSizeBytes); ok && bytes > 0 {
		meta = append(meta, formatBytes(bytes))
	}
	if formatted := u.formatAddonDate(row.addon.UpdatedAt); formatted != "" {
		meta = append(meta, u.tr("Updated %s", formatted))
	}
	u.addonDetailMeta.SetText(strings.Join(meta, " · "))

	desc := strings.TrimSpace(row.addon.Description)
	if desc == "" {
		if row.managed {
			desc = u.tr("Managed by this launcher.")
		} else {
			desc = u.tr("Available in the official Ebonhold catalog.")
		}
	}
	u.addonDetailText.SetText(desc)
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
	u.addonRows = rows
	clear(u.addonSelected)
	u.addonInspected = -1
	u.addonListWidget.UnselectAll()
	u.addonInspector.Hide()
	if len(rows) == 0 {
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

	var installable, removable, updatable int
	for _, row := range u.addonRows {
		if row.catalog && (row.state == "UPDATE AVAILABLE" || row.state == "REPAIR REQUIRED") {
			updatable++
		}
		if !u.addonSelected[row.addon.ID] {
			continue
		}
		if row.catalog {
			installable++
		}
		if row.managed {
			removable++
		}
	}
	setEnabled(u.updateAllAddonsBtn, !busy && updatable > 0)
	setEnabled(u.installAddon, !busy && installable > 0)
	setEnabled(u.removeAddon, !busy && removable > 0)
	if u.addonListWidget != nil {
		u.addonListWidget.Refresh()
	}
}

func (u *launcherUI) setAddonBusy(busy bool) {
	u.addonBusy = busy
	u.refreshSetup()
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
	u.setAddonRows(nil)

	rootPath, err := u.clientRoot()
	if err != nil {
		u.setAddonStatus(u.tr("Choose a client folder to check add-ons."))
		return
	}
	manager := launcher.NewAddonManager(u.api, rootPath)
	u.setAddonStatus(u.tr("Checking add-ons for %s…", u.profileShortName(profile)))
	u.async(func(ctx context.Context) {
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
						u.refreshAfterSignIn()
					}
				})
			}
		} else {
			token, authErr = (&launcher.CredentialStore{Root: rootPath}).Token()
			if authErr == nil && token == "" {
				authErr = errors.New("no cached sign-in")
			}
		}
		var statuses []launcher.AddonStatus
		var checkErr error
		if authErr == nil {
			statuses, checkErr = manager.Check(ctx, token)
		}
		installed, localErr := manager.Installed()
		if authErr != nil || checkErr != nil {
			rows := make([]addonRow, 0, len(installed))
			for _, item := range installed {
				rows = append(rows, addonRow{
					addon:   item.Addon,
					state:   "MANAGED BY LAUNCHER",
					managed: true,
					catalog: false,
				})
			}
			u.post(func() {
				if !u.addonTargetMatches(profile, rootPath, target) {
					return
				}
				if interactive && authErr != nil && !errors.Is(authErr, context.Canceled) {
					u.showDetails(u.tr("Add-on sign-in failed"), authDetails(authErr.Error(), auth))
				} else if interactive && auth != nil && auth.Warning != "" {
					u.showDetails(u.tr("Sign-in warning"), auth.Warning)
				}
				u.setAddonRows(rows)
				if localErr != nil {
					u.setAddonStatus(u.tr("Add-on status unavailable") + ": " + localErr.Error())
				} else if authErr != nil {
					if len(rows) > 0 {
						u.setAddonStatus(u.tr("%s · %d launcher-managed", u.profileShortName(profile), len(rows)))
					} else {
						u.setAddonStatus(u.tr("Sign in to check the add-on catalog."))
					}
				} else {
					u.setAddonStatus(u.tr("Catalog check unavailable") + ": " + checkErr.Error())
				}
			})
			return
		}
		managedIDs := make(map[int64]bool, len(installed))
		for _, item := range installed {
			managedIDs[item.Addon.ID] = true
		}
		rows := make([]addonRow, 0, len(statuses))
		installedCount := 0
		updates := 0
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
			if item.State == "UPDATE AVAILABLE" {
				updates++
			}
		}
		u.post(func() {
			if !u.addonTargetMatches(profile, rootPath, target) {
				return
			}
			u.setAddonRows(rows)
			u.setAddonStatus(u.tr("%s · %d installed · %d updates or repairs", u.profileShortName(profile), installedCount, updates))
		})
	})
}

func (u *launcherUI) installAddonIDs(ids []int64) {
	if u.gameActionBusy() {
		return
	}
	rootPath, err := u.clientRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	if len(ids) == 0 {
		u.showErr(u.tr("Choose add-ons"), errors.New("select one or more catalog add-ons first"))
		return
	}
	profile := u.selectedGame()
	u.mu.Lock()
	target := u.addonTarget
	u.mu.Unlock()
	manager := launcher.NewAddonManager(u.api, rootPath)
	u.addonNotice.Hide()
	u.setAddonBusy(true)
	u.async(func(ctx context.Context) {
		auth := u.newAuthenticator(profile, rootPath, false)
		token, _, err := auth.Authenticate(ctx, false)
		u.showAuthWarning(auth)
		if err == nil {
			err = manager.Install(ctx, token, ids)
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
			u.setAddonStatus(u.tr("Add-ons installed or updated: %d · refreshing status…", len(ids)))
			u.refreshAddons()
		})
	})
}

func (u *launcherUI) installSelectedAddons() {
	var ids []int64
	for _, row := range u.addonRows {
		if row.catalog && u.addonSelected[row.addon.ID] {
			ids = append(ids, row.addon.ID)
		}
	}
	u.installAddonIDs(ids)
}

func (u *launcherUI) updateAllAddons() {
	var ids []int64
	for _, row := range u.addonRows {
		if row.catalog && (row.state == "UPDATE AVAILABLE" || row.state == "REPAIR REQUIRED") {
			ids = append(ids, row.addon.ID)
		}
	}
	u.installAddonIDs(ids)
}

func (u *launcherUI) confirmRemoveAddons() {
	if u.gameActionBusy() {
		return
	}
	var ids []int64
	for _, row := range u.addonRows {
		if row.managed && u.addonSelected[row.addon.ID] {
			ids = append(ids, row.addon.ID)
		}
	}
	if len(ids) == 0 {
		u.showErr(u.tr("Choose add-ons"), errors.New("select launcher-managed add-ons from the catalog first"))
		return
	}
	title := u.tr("Remove selected add-on?")
	if len(ids) > 1 {
		title = u.tr("Remove %d selected add-ons?", len(ids))
	}
	message := wrappedLabel(u.tr("Launcher-managed add-on folders will be moved to a backup folder inside your game directory."))
	d := dialog.NewCustomConfirm(title, u.tr("Remove"), u.tr("Cancel"), message, func(ok bool) {
		if ok {
			u.removeAddonIDs(ids)
		}
	}, u.w)
	d.Resize(fyne.NewSize(min(480, u.w.Canvas().Size().Width-32), 180))
	d.Show()
}

func (u *launcherUI) removeAddonIDs(ids []int64) {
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
		requested := make([]string, len(ids))
		for i, id := range ids {
			requested[i] = fmt.Sprint(id)
		}
		lines, err := manager.Remove(strings.Join(requested, ","))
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

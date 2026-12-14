package ui

import (
	"image/color"
	"net/url"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func (u *launcherUI) expectedRealmName(profile string) string {
	u.mu.Lock()
	info, ok := u.prefs.DiscoveredGameInfo(profile)
	u.mu.Unlock()
	if ok && info.RealmName != "" {
		return info.RealmName
	}
	switch profile {
	case launcher.DefaultGameSlug:
		return "Rogue-Lite (Live)"
	case launcher.PTRGameSlug:
		return "Rogue-Lite (PTR)"
	default:
		return ""
	}
}

func realmStateVisual(tr translate, state string) (label string, tint color.Color) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "online", "open":
		return tr("Online"), hexColor(colorGreen)
	case "staff":
		return tr("Staff only"), hexColor(colorAmber)
	case "offline":
		return tr("Offline"), hexColor(colorRed)
	default:
		clean := strings.TrimSpace(state)
		if clean == "" {
			return tr("Unknown"), hexColor(colorAmber)
		}
		return clean, hexColor(colorAmber)
	}
}

func isPTRRealmName(name, ptrName string) bool {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return false
	}
	if ptrName != "" && strings.EqualFold(clean, strings.TrimSpace(ptrName)) {
		return true
	}
	return strings.Contains(strings.ToLower(clean), "(ptr)")
}

func (u *launcherUI) formatHeaderRealmStatus(rs launcher.RealmStatus, profile string) (string, color.Color) {
	if !strings.EqualFold(strings.TrimSpace(rs.Auth.State), "online") {
		return u.tr("Login server offline"), hexColor(colorRed)
	}
	if profile == "" || profile == launcher.DefaultGameSlug {
		ptrName := u.expectedRealmName(launcher.PTRGameSlug)
		var live []launcher.RealmEntry
		onlineCount := 0
		staffCount := 0
		for _, entry := range rs.Realms {
			if isPTRRealmName(entry.Name, ptrName) {
				continue
			}
			live = append(live, entry)
			switch strings.ToLower(strings.TrimSpace(entry.State)) {
			case "online", "open":
				onlineCount++
			case "staff":
				staffCount++
			}
		}
		if len(live) > 0 {
			name := u.profileShortName(launcher.DefaultGameSlug)
			switch {
			case onlineCount == len(live):
				return u.tr("%s · %s", u.tr("Online"), name), hexColor(colorGreen)
			case onlineCount > 0:
				return u.tr("%d/%d online · %s", onlineCount, len(live), name), hexColor(colorAmber)
			case staffCount > 0:
				return u.tr("%s · %s", u.tr("Staff only"), name), hexColor(colorAmber)
			default:
				return u.tr("%s · %s", u.tr("Offline"), name), hexColor(colorRed)
			}
		}
	}
	realmName := u.expectedRealmName(profile)
	if entry, ok := rs.RealmByName(realmName); ok {
		label, tint := realmStateVisual(u.tr, entry.State)
		return u.tr("%s · %s", label, u.profileShortName(profile)), tint
	}
	return u.tr("Login server online"), hexColor(colorGreen)
}

func (u *launcherUI) renderHeaderServerStatus() {
	if u.lastRealmStatus != nil {
		text, tint := u.formatHeaderRealmStatus(*u.lastRealmStatus, u.selectedGame())
		u.setServerStatus(text, tint)
		return
	}
	if u.lastServerStatus != nil {
		if u.lastServerStatus.Online {
			u.setServerStatus(u.tr("Shared server online · ")+u.lastServerStatus.ServerName, hexColor(colorGreen))
		} else {
			u.setServerStatus(u.tr("Shared server offline · ")+u.lastServerStatus.ServerName, hexColor(colorRed))
		}
	}
}

func statusPillBadge(text string, tint color.Color) fyne.CanvasObject {
	r, g, b, _ := tint.RGBA()
	fill := color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 36}
	stroke := color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 170}
	bg := canvas.NewRectangle(fill)
	bg.StrokeColor = stroke
	bg.StrokeWidth = 1
	bg.CornerRadius = 10
	lbl := canvas.NewText(strings.ToUpper(text), tint)
	lbl.TextSize = 11
	lbl.TextStyle.Bold = true
	return container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(3, 3, 10, 10), lbl))
}

func statusListRow(name string, highlight bool, badgeText string, tint color.Color) fyne.CanvasObject {
	bgColor := hexColor(colorRail)
	borderColor := hexColor(colorBorder)
	if highlight {
		bgColor = hexColor(colorCard)
		borderColor = color.NRGBA{R: 145, G: 220, B: 255, A: 140}
	}
	bg := canvas.NewRectangle(bgColor)
	bg.StrokeColor = borderColor
	bg.StrokeWidth = 1
	bg.CornerRadius = 8
	label := widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: highlight})
	label.Truncation = fyne.TextTruncateEllipsis
	row := container.NewBorder(nil, nil, nil, container.NewCenter(statusPillBadge(badgeText, tint)), label)
	return container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(6, 6, 12, 12), row))
}

func formatCheckedAt(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return trimmed
	}
	return parsed.Local().Format("15:04:05")
}

func (u *launcherUI) buildServerStatusContent() fyne.CanvasObject {
	subtitle := wrappedLabel(u.tr("Check whether the Ebonhold servers are reachable."))
	subtitle.Importance = widget.LowImportance
	rows := container.New(layout.NewCustomPaddedVBoxLayout(8), flushText(subtitle))

	activeProfile := u.selectedGame()
	selectedRealm := u.expectedRealmName(activeProfile)
	ptrRealm := u.expectedRealmName(launcher.PTRGameSlug)
	switch {
	case u.lastRealmStatus != nil:
		rs := *u.lastRealmStatus
		authLabel, authTint := realmStateVisual(u.tr, rs.Auth.State)
		rows.Add(statusListRow(u.tr("Login server"), false, authLabel, authTint))
		for _, entry := range rs.Realms {
			label, tint := realmStateVisual(u.tr, entry.State)
			var highlight bool
			if activeProfile == "" || activeProfile == launcher.DefaultGameSlug {
				highlight = !isPTRRealmName(entry.Name, ptrRealm)
			} else {
				highlight = selectedRealm != "" && strings.EqualFold(entry.Name, selectedRealm)
			}
			rows.Add(statusListRow(entry.Name, highlight, label, tint))
		}
		if checked := formatCheckedAt(rs.CheckedAt); checked != "" {
			note := widget.NewLabel(u.tr("Last check: %s", checked))
			note.Importance = widget.LowImportance
			rows.Add(flushText(note))
		}
	case u.lastServerStatus != nil:
		label, tint := u.tr("Offline"), hexColor(colorRed)
		if u.lastServerStatus.Online {
			label, tint = u.tr("Online"), hexColor(colorGreen)
		}
		name := u.lastServerStatus.ServerName
		if name == "" {
			name = "Ebonhold"
		}
		rows.Add(statusListRow(name, false, label, tint))
	case u.sessionChecked && u.signInNeeded:
		note := wrappedLabel(u.tr("Sign in to check live realm status."))
		note.Importance = widget.LowImportance
		rows.Add(flushText(note))
	case u.statusInFlight:
		note := wrappedLabel(u.tr("Checking server status…"))
		note.Importance = widget.LowImportance
		rows.Add(flushText(note))
	default:
		note := wrappedLabel(u.tr("Server status is currently unavailable."))
		note.Importance = widget.LowImportance
		rows.Add(flushText(note))
	}

	site := &url.URL{Scheme: "https", Host: "project-ebonhold.com", Path: "/server-status"}
	rows.Add(container.NewHBox(widget.NewHyperlink(u.tr("Open server status page"), site)))
	return container.NewVScroll(rows)
}

func (u *launcherUI) showServerStatusDialog() {
	content := container.NewStack(u.buildServerStatusContent())
	var d *dialog.CustomDialog
	refreshBtn := widget.NewButton(u.tr("Refresh"), func() {
		u.refreshServerStatus()
	})
	closeBtn := widget.NewButton(u.tr("Close"), func() {
		d.Hide()
	})
	d = dialog.NewCustomWithoutButtons(u.tr("Server status"), content, u.w)
	d.SetButtons([]fyne.CanvasObject{refreshBtn, closeBtn})
	u.statusDialogRefresh = func() {
		content.Objects = []fyne.CanvasObject{u.buildServerStatusContent()}
		content.Refresh()
	}
	d.SetOnClosed(func() {
		u.statusDialogRefresh = nil
	})
	size := u.w.Canvas().Size()
	d.Resize(fyne.NewSize(min(500, size.Width-32), min(380, size.Height-32)))
	d.Show()
}

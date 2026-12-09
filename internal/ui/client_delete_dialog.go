package ui

import (
	"context"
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

func (u *launcherUI) protectedRootsExcept(profile string) []string {
	u.mu.Lock()
	prefs := u.prefs
	u.mu.Unlock()
	var roots []string
	for _, slug := range prefs.ProfileSlugs() {
		if slug == profile {
			continue
		}
		if r := strings.TrimSpace(prefs.RootForProfile(slug)); r != "" {
			roots = append(roots, r)
		}
	}
	return roots
}

func (u *launcherUI) showDeleteClientDialog(profile, root string, onDeleted func()) {
	cleanRoot, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil || cleanRoot == "" {
		u.showErr(u.tr("Could not delete folder"), err)
		return
	}
	profileName := u.profileShortName(profile)
	protected := u.protectedRootsExcept(profile)

	headline := widget.NewLabelWithStyle(u.tr("Delete %s client folder?", profileName), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	headline.SizeName = theme.SizeNameSubHeadingText
	headline.Wrapping = fyne.TextWrapWord

	pathLabel := widget.NewLabelWithStyle(cleanRoot, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
	pathLabel.Wrapping = fyne.TextWrapBreak
	pathLabel.Selectable = true

	sizeLabel := wrappedLabel(u.tr("Calculating folder size…"))
	sizeLabel.Importance = widget.LowImportance

	warning := wrappedLabel(u.tr("Close WoW first. This permanently deletes the folder above, including its add-ons, WTF settings, and saved launcher session for %s. Your other profiles stay untouched.", profileName))
	warning.Importance = widget.WarningImportance

	statusLabel := wrappedLabel("")
	statusLabel.Importance = widget.LowImportance
	statusLabel.Hide()

	var (
		d         *dialog.CustomDialog
		deleteBtn *widget.Button
		cancelBtn *widget.Button
		sizeReady bool
		deleting  bool
		confirm   *widget.Check
	)

	updateDeleteEnabled := func() {
		setEnabled(deleteBtn, sizeReady && confirm.Checked && !deleting)
	}

	confirm = widget.NewCheck(u.tr("I understand this permanently deletes the folder above"), func(bool) {
		updateDeleteEnabled()
	})

	cancelBtn = widget.NewButton(u.tr("Cancel"), func() {
		if !deleting {
			d.Hide()
		}
	})
	deleteBtn = widget.NewButton(u.tr("Delete folder"), func() {
		if deleting || !sizeReady || !confirm.Checked {
			return
		}
		if u.gameActionBusy() {
			statusLabel.Importance = widget.WarningImportance
			statusLabel.SetText(u.tr("Wait for the current game operation to finish before deleting."))
			statusLabel.Show()
			return
		}
		deleting = true
		confirm.Disable()
		cancelBtn.Disable()
		updateDeleteEnabled()
		statusLabel.Importance = widget.LowImportance
		statusLabel.SetText(u.tr("Deleting folder…"))
		statusLabel.Show()

		u.async(func(ctx context.Context) {
			freed, delErr := launcher.DeleteClientFolder(ctx, cleanRoot, protected)
			if ctx.Err() != nil {
				return
			}
			u.post(func() {
				deleting = false
				if delErr != nil {
					confirm.Enable()
					cancelBtn.Enable()
					updateDeleteEnabled()
					statusLabel.Importance = widget.DangerImportance
					statusLabel.SetText(u.tr("Could not delete folder: %s", u.tr.diagnostic(delErr.Error())))
					statusLabel.Show()
					return
				}
				u.mu.Lock()
				u.prefs.SetRootForProfile(profile, "")
				activeNow := u.prefs.GameSlug
				u.mu.Unlock()
				if !u.hasSavedLoginFor("") {
					u.mu.Lock()
					u.prefs.SetAutoLogin(false)
					u.mu.Unlock()
				}
				u.save()
				if activeNow == profile {
					u.resetUpdate()
					u.root.SetText("")
					if u.profileHint != nil {
						u.profileHint.SetText(u.profileHintText(profile))
					}
					u.clientTargetChanged()
				} else {
					u.refreshSetup()
				}
				u.status.SetText(u.tr("Deleted %s folder · freed %s.", profileName, formatBytes(freed)))
				d.Hide()
				if onDeleted != nil {
					onDeleted()
				}
			})
		})
	})
	deleteBtn.Importance = widget.DangerImportance
	deleteBtn.Disable()

	body := container.NewVScroll(container.New(layout.NewCustomPaddedVBoxLayout(10),
		flushText(headline),
		flushText(pathLabel),
		flushText(sizeLabel),
		flushText(warning),
		confirm,
		flushText(statusLabel),
	))

	d = dialog.NewCustomWithoutButtons(u.tr("Delete client folder"), body, u.w)
	d.SetButtons([]fyne.CanvasObject{cancelBtn, deleteBtn})
	size := u.w.Canvas().Size()
	d.Resize(fyne.NewSize(min(540, size.Width-32), min(380, size.Height-24)))
	d.Show()

	u.async(func(ctx context.Context) {
		bytesUsed, sizeErr := launcher.ClientFolderSize(ctx, cleanRoot, protected)
		if ctx.Err() != nil {
			return
		}
		u.post(func() {
			if sizeErr != nil {
				sizeReady = false
				sizeLabel.Importance = widget.DangerImportance
				sizeLabel.SetText(u.tr("Cannot delete this folder: %s", u.tr.diagnostic(sizeErr.Error())))
				confirm.Disable()
				updateDeleteEnabled()
				return
			}
			sizeReady = true
			sizeLabel.Importance = widget.MediumImportance
			sizeLabel.SetText(u.tr("Disk space to free: %s", formatBytes(bytesUsed)))
			updateDeleteEnabled()
		})
	})
}

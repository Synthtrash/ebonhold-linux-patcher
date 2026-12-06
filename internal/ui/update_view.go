package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func (u *launcherUI) buildUpdateView() fyne.CanvasObject {
	u.activityHeading = widget.NewLabelWithStyle(u.tr("Update available"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	u.activityHeading.Wrapping = fyne.TextWrapWord
	u.activityRealm = widget.NewLabel(u.game.Selected)
	u.activityRealm.Importance = widget.LowImportance
	u.activityDescription = widget.NewLabel("")
	u.activityDescription.Wrapping = fyne.TextWrapWord
	u.activityNotice = flushText(u.activityDescription)

	u.progressText = widget.NewLabel("")
	u.progressText.Truncation = fyne.TextTruncateEllipsis
	u.progress = widget.NewProgressBar()
	u.cancelUpdateBtn = widget.NewButton(u.tr("Cancel"), func() {
		u.mu.Lock()
		cancel := u.updateCancel
		u.mu.Unlock()
		if cancel != nil {
			u.cancelUpdateBtn.Disable()
			u.progressText.SetText(u.tr("Canceling…"))
			cancel()
		}
	})
	u.cancelUpdateBtn.Importance = widget.LowImportance
	u.activityProgress = container.NewVBox(
		flushText(u.progressText),
		container.NewBorder(nil, nil, nil, u.cancelUpdateBtn, u.progress),
	)
	u.activityProgress.Hide()

	u.technicalButton = widget.NewButton(u.tr("Technical details"), func() {
		if u.updateError != "" {
			u.showDetails(u.tr("Technical details"), u.tr("%s\n\nClient folder: %s\nChecked: %d\nDownloaded: %d\nMissing: %d\nMismatched: %d",
				u.updateError, u.selectedRoot(), u.updateResult.Checked, u.updateResult.Downloaded, u.updateResult.Missing, u.updateResult.Mismatched))
		}
	})
	u.technicalButton.Importance = widget.LowImportance
	u.technicalAction = container.NewVBox(widget.NewSeparator(), u.technicalButton)
	u.technicalAction.Hide()

	makeStatCol := func(label string, tint color.Color) (*canvas.Text, fyne.CanvasObject) {
		num := canvas.NewText("0", tint)
		num.TextSize = 18
		num.TextStyle.Bold = true
		caption := canvas.NewText(u.tr(label), hexColor(colorMuted))
		caption.TextSize = 11
		return num, container.New(layout.NewCustomPaddedVBoxLayout(2), num, caption)
	}
	var col1, col2, col3 fyne.CanvasObject
	u.statCheckedNum, col1 = makeStatCol("Checked", hexColor(colorText))
	u.statMissingNum, col2 = makeStatCol("Missing", hexColor(colorRed))
	u.statIssuesNum, col3 = makeStatCol("Issues", hexColor(colorAmber))
	hairline := func() fyne.CanvasObject {
		r := canvas.NewRectangle(color.NRGBA{R: 48, G: 74, B: 99, A: 165})
		r.SetMinSize(fyne.NewSize(1, 30))
		return r
	}
	topRule := canvas.NewRectangle(color.NRGBA{R: 48, G: 74, B: 99, A: 150})
	topRule.SetMinSize(fyne.NewSize(1, 1))
	bottomRule := canvas.NewRectangle(color.NRGBA{R: 48, G: 74, B: 99, A: 150})
	bottomRule.SetMinSize(fyne.NewSize(1, 1))
	statRow := container.NewGridWithColumns(3,
		col1,
		container.NewBorder(nil, nil, container.New(layout.NewCustomPaddedLayout(0, 0, 0, 8), hairline()), nil, col2),
		container.NewBorder(nil, nil, container.New(layout.NewCustomPaddedLayout(0, 0, 0, 8), hairline()), nil, col3),
	)
	u.activityStats = container.New(layout.NewCustomPaddedVBoxLayout(6), topRule, statRow, bottomRule)
	u.activityStats.Hide()

	u.updateFiles = newUpdateFilePane(u.w, u.tr, uiCard)
	u.updateActivityButton = widget.NewButton(u.tr("Update files"), func() { u.updateFilesOnly(false) })
	u.verifyActivityButton = widget.NewButton(u.tr("Verify files"), func() { u.updateFilesOnly(true) })
	u.updateActivityButton.Importance = widget.HighImportance
	activityButtons := container.NewGridWithColumns(2, u.updateActivityButton, u.verifyActivityButton)

	activityCard := uiCard(container.New(layout.NewCustomPaddedVBoxLayout(8),
		flushText(u.activityHeading), u.activityNotice, u.activityStats, u.activityProgress,
		activityButtons, u.technicalAction,
	))
	activityColumn := container.NewVScroll(container.NewVBox(activityCard))
	activityColumn.SetMinSize(fyne.NewSize(328, 0))
	activityLeft := container.New(layout.NewCustomPaddedLayout(0, 0, 0, 8), activityColumn)
	updateHeader := container.NewBorder(nil, nil, nil, container.NewCenter(flushText(u.activityRealm)), headingText(u.tr("Update activity"), 26))
	return container.NewBorder(
		container.New(layout.NewCustomPaddedLayout(0, 8, 0, 0), updateHeader),
		nil, activityLeft, nil, u.updateFiles.content,
	)
}

func (u *launcherUI) updateFilesOnly(verify bool) {
	if u.gameActionBusy() {
		return
	}
	rootPath, err := u.gameRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	u.mu.Lock()
	profile, settings := u.prefs.GameSlug, u.prefs.GameSettingsForProfile(u.prefs.GameSlug)
	u.mu.Unlock()
	u.runUpdate(rootPath, profile, settings, verify, nil)
}

func (u *launcherUI) runUpdate(rootPath, profile string, settings launcher.GameSettings, verify bool, afterUpdate func()) {
	if !verify {
		if pending := launcher.PendingInstallSlug(rootPath); pending != "" && pending != profile {
			if pending == launcher.PTRGameSlug {
				u.showErr(u.tr("Update failed"), errors.New("This copy needs its first PTR install. Switch to the PTR profile before updating."))
			} else {
				u.showErr(u.tr("Update failed"), fmt.Errorf("This copy needs its first %s install. Switch to the %s profile before updating.", pending, pending))
			}
			return
		}
	}
	opCtx, opCancel := context.WithCancel(u.windowCtx)
	u.mu.Lock()
	u.updateCancel = opCancel
	u.mu.Unlock()
	quiet := afterUpdate != nil
	u.updateInProgress = true
	u.updateQuietCheck = quiet
	u.downloadStarted = time.Time{}
	if !quiet {
		u.updateHasRun, u.updateFailed, u.updateVerify, u.updateCanceled = true, false, verify, false
		u.updateError = ""
		u.updateResult = launcher.UpdateResult{}
		u.updateFiles.reset(u.tr("Checking game files…"))
		u.status.SetText(u.tr("Signing in and loading game manifest…"))
	}
	u.progressText.SetText(u.tr("Loading manifest…"))
	u.progress.SetValue(0)
	u.cancelUpdateBtn.Enable()
	u.refreshSetup()
	if !quiet {
		u.switchScreen("update")
	}
	go func() {
		defer opCancel()
		updateAuth := u.newAuthenticator(profile, rootPath, verify)
		token, manifest, e := updateAuth.Authenticate(opCtx, false)
		if e != nil {
			details := authDetails(e.Error(), updateAuth)
			canceled := errors.Is(e, context.Canceled)
			u.post(func() {
				u.mu.Lock()
				u.updateCancel = nil
				u.mu.Unlock()
				u.updateInProgress = false
				u.updateQuietCheck = false
				if canceled {
					u.updateHasRun, u.updateFailed, u.updateVerify, u.updateCanceled = false, false, verify, true
					u.updateError = ""
					u.updateResult = launcher.UpdateResult{}
					msg := u.tr("Update canceled.")
					if verify {
						msg = u.tr("Verification canceled.")
					}
					u.updateFiles.reset(msg)
					u.status.SetText(msg)
					u.refreshSetup()
					return
				}
				u.updateHasRun, u.updateFailed, u.updateVerify, u.updateCanceled = true, true, verify, false
				u.updateError = details
				u.updateResult = launcher.UpdateResult{}
				if verify {
					u.updateFiles.reset(u.tr("No verification results."))
				} else {
					u.updateFiles.reset(u.tr("No file changes were made."))
				}
				u.status.SetText(u.tr("Sign-in failed"))
				u.refreshSetup()
				u.showDetails(u.tr("Sign-in failed"), details)
			})
			return
		}
		u.showAuthWarning(updateAuth)
		games := manifest.Data.Games
		u.post(func() {
			u.applyDiscoveredGames(games)
			if !quiet || u.signInNeeded || !u.sessionChecked {
				u.refreshAfterSignIn()
			}
		})
		switchedToUpdate := !quiet
		up := launcher.NewUpdater(u.api, updateAuth, rootPath)
		opts := launcher.UpdateOptions{GameSlug: profile, Verify: verify, Language: settings.Language, ManageHD: settings.ManageHD, HDCharacters: settings.HDCharacters, HDCreatures: settings.HDCreatures}
		result, e := up.Run(opCtx, manifest, token, opts, func(p launcher.Progress) {
			u.post(func() {
				switch p.Stage {
				case "check":
					u.progressText.SetText(u.tr("Checking game files (%d/%d): %s", p.Current, p.Total, p.Path))
					if p.Total > 0 {
						u.progress.SetValue(float64(p.Current) / float64(p.Total))
					}
					return
				case "plan":
					if !switchedToUpdate {
						switchedToUpdate = true
						u.updateQuietCheck = false
						u.updateHasRun, u.updateFailed, u.updateVerify, u.updateCanceled = true, false, verify, false
						u.updateError = ""
						u.updateResult = launcher.UpdateResult{}
						u.updateFiles.reset(u.tr("Checking game files…"))
						u.refreshSetup()
						u.switchScreen("update")
					}
					u.updateFiles.record(p.Path, fileQueued, "")
				case "download_progress":
					if u.downloadStarted.IsZero() {
						u.downloadStarted = time.Now()
					}
					u.progressText.SetText(formatDownloadProgress(p, time.Since(u.downloadStarted)))
					if p.Fraction > 0 {
						u.progress.SetValue(p.Fraction)
					}
					return
				case "download", "update":
					u.updateFiles.record(p.Path, fileUpdated, "")
				case "remove":
					u.updateFiles.record(p.Path, fileRemoved, p.Message)
				case "stale":
					u.updateFiles.record(p.Path, fileDuplicate, "")
				case "verify":
					switch p.Issue {
					case "missing":
						u.updateFiles.record(p.Path, fileMissing, "")
					case "mismatch":
						u.updateFiles.record(p.Path, fileMismatch, "")
					case "unreadable":
						u.updateFiles.record(p.Path, fileUnreadable, p.Message)
					}
				}
				message := p.Path
				if p.Stage == "plan" {
					message = u.tr("Waiting for downloads…")
				}
				if p.Stage != "stale" && u.progressText.Text != message {
					u.progressText.SetText(message)
				}
				if p.Total > 0 {
					u.progress.SetValue(float64(p.Current) / float64(p.Total))
				}
			})
		})
		if e == nil || len(result.FailedFiles) > 0 {
			u.showAuthWarning(updateAuth)
		}
		canceled := errors.Is(e, context.Canceled)
		u.post(func() {
			u.mu.Lock()
			u.updateCancel = nil
			u.mu.Unlock()
			wasQuiet := u.updateQuietCheck
			u.updateQuietCheck = false
			if canceled {
				u.updateInProgress, u.updateFailed, u.updateHasRun, u.updateVerify, u.updateCanceled = false, false, false, verify, true
				u.updateError = ""
				u.updateResult = launcher.UpdateResult{}
				msg := u.tr("Update canceled.")
				if verify {
					msg = u.tr("Verification canceled.")
				}
				if wasQuiet || len(u.updateFiles.rows) == 0 {
					u.updateFiles.reset(msg)
				}
				u.status.SetText(msg)
				u.refreshSetup()
				return
			}
			if e == nil && wasQuiet && !u.updateFailed && !result.FilesUpdated && !result.RealmlistUpdated {
				u.updateInProgress = false
				if afterUpdate != nil && u.windowCtx.Err() == nil {
					afterUpdate()
				}
				u.refreshSetup()
				return
			}
			if wasQuiet {
				u.updateFiles.reset(u.tr("No files changed."))
			}
			if len(u.updateFiles.rows) == 0 {
				switch {
				case verify && e != nil:
					u.updateFiles.showSummary(u.tr("No verification results."))
				case e != nil:
					u.updateFiles.showSummary(u.tr("No file changes completed."))
				case verify:
					u.updateFiles.showSummary(u.tr("No files need repair."))
				default:
					u.updateFiles.showSummary(u.tr("No files changed."))
				}
			}
			u.updateResult = result
			if !verify {
				for _, failure := range result.FailedFiles {
					u.updateFiles.record(failure.Path, fileDownloadFailed, failure.Reason)
				}
			}
			if len(result.FailedFiles) > 0 {
				u.updateFiles.showSummary(u.tr("%d files need attention", len(result.FailedFiles)))
			}
			u.updateInProgress, u.updateFailed, u.updateVerify, u.updateCanceled = false, e != nil, verify, false
			u.updateError = ""
			if e != nil {
				u.updateHasRun = true
				title := u.tr("Update failed")
				if verify {
					if len(result.FailedFiles) != 0 {
						title = u.tr("Some files need repair")
					} else {
						title = u.tr("Verification failed")
					}
				}
				u.status.SetText(title)
				u.updateError = authDetails(e.Error(), updateAuth)
				u.refreshSetup()
				if len(result.FailedFiles) == 0 {
					u.showDetails(title, u.updateError)
				}
				return
			}
			u.updateHasRun = true
			switch {
			case verify:
				u.status.SetText(u.tr("Verification complete · checked %d, missing %d, mismatched %d", result.Checked, result.Missing, result.Mismatched))
			case result.FilesUpdated || result.RealmlistUpdated:
				u.status.SetText(u.tr("Update complete · downloaded %d files", result.Downloaded))
			default:
				u.status.SetText(u.tr("Files checked: %d", result.Checked))
			}
			if afterUpdate != nil && u.windowCtx.Err() == nil {
				afterUpdate()
			}
			u.refreshSetup()
		})
	}()
}

func formatDownloadProgress(p launcher.Progress, elapsed time.Duration) string {
	var size string
	if p.BytesTotal > 0 {
		size = fmt.Sprintf("%s / %s", formatBytes(p.BytesCurrent), formatBytes(p.BytesTotal))
	} else if p.BytesCurrent > 0 {
		size = formatBytes(p.BytesCurrent)
	}
	if size == "" {
		return p.Path
	}
	if elapsed >= 300*time.Millisecond && p.BytesCurrent > 0 {
		rate := float64(p.BytesCurrent) / elapsed.Seconds()
		return fmt.Sprintf("%s · %s · %s/s", p.Path, size, formatBytes(int64(rate)))
	}
	return fmt.Sprintf("%s · %s", p.Path, size)
}

func formatBytes(bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	switch {
	case bytes >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(bytes)/(1<<30))
	case bytes >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(bytes)/(1<<20))
	case bytes >= 1<<10:
		return fmt.Sprintf("%.0f KiB", float64(bytes)/(1<<10))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func (u *launcherUI) refreshUpdateUI() {
	rootPath, clientErr := u.gameRoot()
	clientReady := clientErr == nil
	u.mu.Lock()
	profile := u.prefs.GameSlug
	target := u.prefs.LaunchTargetForProfile(u.prefs.GameSlug)
	canPlay := u.prefs.ValidateLaunchTargetForProfile(u.prefs.GameSlug, target) == nil
	updateBeforePlay := u.prefs.GameSettingsForProfile(profile).ShouldUpdateBeforePlay()
	u.mu.Unlock()
	ptrNeedsInstall := clientReady && launcher.ProfileNeedsInstall(rootPath, profile)
	waitingForSignIn := clientReady && !u.updateInProgress && (!u.sessionChecked || u.signInNeeded)
	noChanges := false
	switch {
	case u.updateInProgress && !u.updateQuietCheck && u.updateVerify:
		u.updateState.Text, u.updateState.Color = u.tr("VERIFICATION IN PROGRESS"), hexColor(colorBlue)
		u.homeHeading.SetText(u.tr("Verifying game files"))
		u.homeDescription.SetText(u.tr("Verify checks files without changing them."))
	case u.updateInProgress && !u.updateQuietCheck:
		u.updateState.Text, u.updateState.Color = u.tr("UPDATE IN PROGRESS"), hexColor(colorBlue)
		u.homeHeading.SetText(u.tr("Updating Ebonhold"))
		u.homeDescription.SetText(u.tr("Wait for the update to finish before playing."))
	case !clientReady:
		u.updateState.Text, u.updateState.Color = u.tr("SETUP REQUIRED"), hexColor(colorBlue)
		u.homeHeading.SetText(u.tr("Choose your game folder"))
		u.homeDescription.SetText(u.tr("Choose the Ebonhold folder. It contains Wow.exe and a folder named Data."))
	case waitingForSignIn:
		if u.sessionChecked {
			u.homeHeading.SetText(u.tr("Sign in to Ebonhold"))
		} else {
			u.homeHeading.SetText(u.tr("Checking sign-in…"))
		}
		u.homeDescription.SetText(u.tr("Use your Project Ebonhold account to update files."))
	case ptrNeedsInstall && !u.updateFailed:
		u.updateState.Text, u.updateState.Color = u.tr("READY TO UPDATE"), hexColor(colorAmber)
		if profile == launcher.PTRGameSlug {
			u.homeHeading.SetText(u.tr("Update this PTR copy before playing."))
			u.homeDescription.SetText(u.tr("Choose Install PTR once to prepare this copy."))
		} else {
			name := u.profileShortName(profile)
			u.homeHeading.SetText(u.tr("Update this %s copy before playing.", name))
			u.homeDescription.SetText(u.tr("Choose Install %s once to prepare this copy.", name))
		}
	case !u.updateHasRun:
		u.updateState.Text, u.updateState.Color = u.tr("READY TO UPDATE"), hexColor(colorAmber)
		switch {
		case canPlay && updateBeforePlay:
			u.homeHeading.SetText(u.tr("Ready to play"))
			u.homeDescription.SetText(u.tr("Play checks for updates before starting the game."))
		case canPlay:
			u.homeHeading.SetText(u.tr("Ready to play"))
			u.homeDescription.SetText(u.tr("Play starts the game without checking for updates."))
		default:
			u.homeHeading.SetText(u.tr("Start the game from your usual app"))
			u.homeDescription.SetText(u.tr("You can update here and open the game yourself."))
		}
	case u.updateFailed && u.updateVerify:
		if len(u.updateResult.FailedFiles) == 0 {
			u.updateState.Text, u.updateState.Color = u.tr("VERIFICATION STOPPED"), hexColor(colorRed)
			u.homeHeading.SetText(u.tr("Verification failed"))
			u.homeDescription.SetText(u.tr("Open Technical details on Update for the cause."))
		} else {
			u.updateState.Text, u.updateState.Color = u.tr("VERIFICATION NEEDS ATTENTION"), hexColor(colorRed)
			u.homeHeading.SetText(u.tr("Some files need repair"))
			u.homeDescription.SetText(u.tr("Files checked: %d · Missing: %d · Other issues: %d. Select a file on Update for the next step.", u.updateResult.Checked, u.updateResult.Missing, u.updateResult.Mismatched))
		}
	case u.updateFailed:
		u.updateState.Text, u.updateState.Color = u.tr("UPDATE NEEDS A RETRY"), hexColor(colorRed)
		u.homeHeading.SetText(u.tr("Retry the update"))
		u.homeDescription.SetText(u.tr("The update did not finish. Some files may be out of date."))
	case u.updateVerify:
		u.updateState.Text, u.updateState.Color = u.tr("FILES VERIFIED"), hexColor(colorGreen)
		u.homeHeading.SetText(u.tr("Your game files are ready"))
		u.homeDescription.SetText(u.tr("Verification checked %d files; all matched the selected profile.", u.updateResult.Checked))
	case u.updateResult.FilesUpdated || u.updateResult.RealmlistUpdated:
		u.updateState.Text, u.updateState.Color = u.tr("UPDATE COMPLETE"), hexColor(colorGreen)
		u.homeHeading.SetText(u.tr("Update complete"))
		u.homeDescription.SetText(u.tr("Files downloaded: %d", u.updateResult.Downloaded))
	default:
		noChanges = true
		u.homeHeading.SetText(u.tr("Game files up to date"))
	}
	if noChanges {
		u.homeDescriptionRow.Hide()
	} else {
		u.homeDescriptionRow.Show()
	}
	if waitingForSignIn || noChanges || (canPlay && !ptrNeedsInstall && (!u.updateInProgress || u.updateQuietCheck) && !u.updateHasRun) {
		u.updateState.Hide()
	} else {
		u.updateState.Show()
	}
	redundantReady := canPlay && !ptrNeedsInstall && (!u.updateInProgress || u.updateQuietCheck) && !u.updateHasRun &&
		u.status.Text == u.tr("Client folder selected · ready to update or verify")
	if waitingForSignIn || redundantReady {
		u.statusRow.Hide()
	} else {
		u.statusRow.Show()
	}
	if waitingForSignIn && u.sessionChecked {
		if u.signingIn {
			u.signInButton.SetText(u.tr("Signing in…"))
		} else {
			u.signInButton.SetText(u.tr("Sign in"))
		}
		u.signInButton.Show()
	} else {
		u.signInButton.Hide()
	}
	if waitingForSignIn {
		u.fileActions.Hide()
	} else {
		u.fileActions.Show()
	}
	if (clientReady && canPlay) || waitingForSignIn {
		u.launchRow.Hide()
	} else {
		u.launchRow.Show()
	}
	u.updateState.Refresh()

	actionLabel := u.tr("Update files")
	if ptrNeedsInstall {
		if profile == launcher.PTRGameSlug {
			actionLabel = u.tr("Install PTR")
		} else {
			actionLabel = u.tr("Install %s", u.profileShortName(profile))
		}
	}
	if u.updateFailed && !u.updateVerify {
		actionLabel = u.tr("Retry update")
	}
	u.updateBtn.SetText(actionLabel)
	u.updateActivityButton.SetText(u.updateBtn.Text)
	u.verifyActivityButton.SetText(u.tr("Verify files"))

	busy := u.gameActionBusy()
	setEnabled(u.signInButton, !busy)
	if u.sessionChecked && u.signInNeeded {
		u.loadCatalog.SetText(u.tr("Sign in"))
	} else {
		u.loadCatalog.SetText(u.tr("Refresh catalog"))
	}
	setEnabled(u.updateBtn, clientReady && !busy)
	setEnabled(u.verifyBtn, clientReady && !busy)
	setEnabled(u.updateActivityButton, clientReady && !busy)
	setEnabled(u.verifyActivityButton, clientReady && !busy)
	setEnabled(u.game, !busy)
	setEnabled(u.root, !busy)
	setEnabled(u.browse, !busy)
	setEnabled(u.browseExecutable, !busy)
	setEnabled(u.searchFolders, !busy)
	for _, btn := range u.homeProfileButtons {
		setEnabled(btn, !busy)
	}
	if u.refreshRealmsBtn != nil {
		setEnabled(u.refreshRealmsBtn, !busy)
	}
	if u.setupRefreshRealmsBtn != nil {
		setEnabled(u.setupRefreshRealmsBtn, !busy)
	}
	u.syncHomeProfileButtons()
	setEnabled(u.openFolderButton, clientReady && !busy)
	setEnabled(u.settingsButton, !busy)
	store := launcher.CredentialStore{Root: rootPath}
	if rootPath != "" && store.HasSavedSignIn() {
		u.signOutButton.Show()
	} else {
		u.signOutButton.Hide()
	}
	setEnabled(u.signOutButton, !busy)
	if clientReady && canPlay && !ptrNeedsInstall {
		u.playButton.Show()
	} else {
		u.playButton.Hide()
	}
	u.playButton.Importance = widget.HighImportance
	if waitingForSignIn {
		u.playButton.Importance = widget.MediumImportance
	}
	setEnabled(u.playButton, !busy)
	u.playButton.Refresh()

	action := "Set up launch"
	var summary string
	switch {
	case !clientReady:
		action = "Choose game folder"
		summary = u.tr("Game folder not ready")
	case target.Manager == "bottles-native", target.Manager == "bottles-flatpak":
		summary = u.tr("Bottle name needed")
	case target.Manager == "steam", target.Manager == "lutris":
		summary = u.tr("Game shortcut needed")
	default:
		summary = u.tr("Start the game yourself until launch is set up.")
	}
	u.launchSummary.SetText(summary)
	u.launchSetupButton.SetText(u.tr(action))
	importance := widget.HighImportance
	if clientReady && target.Manager == "" {
		importance = widget.LowImportance
	}
	u.launchSetupButton.Importance = importance
	setEnabled(u.launchSetupButton, !busy)
	u.launchSetupButton.Refresh()

	u.updateBtn.Importance = widget.MediumImportance
	if ptrNeedsInstall || (!canPlay && target.Manager == "") {
		u.updateBtn.Importance = widget.HighImportance
	}
	u.updateBtn.Refresh()

	u.activityHeading.SetText(u.homeHeading.Text)
	u.activityRealm.SetText(u.game.Selected)
	switch {
	case u.updateInProgress:
		u.activityNotice.Hide()
	case u.updateCanceled:
		u.activityDescription.SetText(u.status.Text)
	case u.updateError != "" && len(u.updateResult.FailedFiles) == 0:
		u.activityDescription.SetText(u.tr("Open Technical details on Update for the cause."))
	case u.updateError != "":
		u.activityDescription.SetText(u.tr("Select a file to inspect its cause."))
	case u.updateHasRun:
		text := u.status.Text
		if !u.updateVerify && (u.updateResult.FilesUpdated || u.updateResult.RealmlistUpdated) {
			text += "\n" + u.tr("Game cache refreshed.")
		}
		u.activityDescription.SetText(text)
	case !clientReady:
		u.activityDescription.SetText(u.tr("Choose and confirm your game folder in Setup first."))
	case waitingForSignIn:
		u.activityDescription.SetText(u.tr("Sign in to check for updates."))
	default:
		u.activityDescription.SetText(u.tr("Verify checks files without changing them."))
	}
	if !u.updateInProgress {
		u.activityNotice.Show()
	}
	if u.updateHasRun && !u.updateInProgress && u.updateResult.Checked > 0 {
		u.statCheckedNum.Text = fmt.Sprint(u.updateResult.Checked)
		u.statMissingNum.Text = fmt.Sprint(u.updateResult.Missing)
		u.statIssuesNum.Text = fmt.Sprint(u.updateResult.Mismatched)
		if u.updateResult.Missing == 0 {
			u.statMissingNum.Color = hexColor(colorGreen)
		} else {
			u.statMissingNum.Color = hexColor(colorRed)
		}
		if u.updateResult.Mismatched == 0 {
			u.statIssuesNum.Color = hexColor(colorGreen)
		} else {
			u.statIssuesNum.Color = hexColor(colorAmber)
		}
		u.statCheckedNum.Refresh()
		u.statMissingNum.Refresh()
		u.statIssuesNum.Refresh()
		u.activityStats.Show()
	} else {
		u.activityStats.Hide()
	}
	if u.updateError != "" {
		u.technicalAction.Show()
	} else {
		u.technicalAction.Hide()
	}
	if u.updateInProgress {
		u.activityProgress.Show()
	} else {
		u.activityProgress.Hide()
	}
	u.refreshAddonControls()
	if u.homeScroll != nil {
		u.homeScroll.Refresh()
	}
}

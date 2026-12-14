package ui

import (
	"context"
	"errors"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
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

func (u *launcherUI) profileHintText(slug string) string {
	u.mu.Lock()
	activeRoot := u.prefs.RootForProfile(slug)
	otherSlug := launcher.PTRGameSlug
	if slug == launcher.PTRGameSlug {
		otherSlug = launcher.DefaultGameSlug
	}
	otherRoot := u.prefs.RootForProfile(otherSlug)
	u.mu.Unlock()
	if slug != launcher.DefaultGameSlug && slug != launcher.PTRGameSlug {
		if setupFolderMissing(activeRoot) {
			return u.tr("Choose a separate %s folder or create a copy from Production in Setup.", u.profileShortName(slug))
		}
		return u.tr("Each game profile uses a separate folder.")
	}
	if slug == launcher.PTRGameSlug && setupFolderMissing(activeRoot) {
		return u.tr("Choose a separate PTR folder or create a copy from Production in Setup.")
	}
	if strings.TrimSpace(activeRoot) == "" {
		return u.tr("Choose the Production client folder in Setup.")
	}
	if slug == launcher.DefaultGameSlug && setupFolderMissing(otherRoot) {
		return u.tr("Switch realms in-game. To try PTR, switch profiles and create a separate copy in Setup.")
	}
	return u.tr("Switch realms in-game. Production and PTR use separate folders.")
}

func (u *launcherUI) buildHomeView(newsPreview fyne.CanvasObject) *container.Scroll {
	u.updateState = canvas.NewText(u.tr("READY TO UPDATE"), hexColor(colorAmber))
	u.updateState.TextSize = 14
	u.updateState.TextStyle = fyne.TextStyle{Bold: true}

	u.homeHeading = widget.NewLabelWithStyle(u.tr("Update before playing"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	u.homeHeading.SizeName = theme.SizeNameHeadingText
	u.homeHeading.Wrapping = fyne.TextWrapWord

	u.homeDescription = widget.NewLabel("")
	u.homeDescription.Wrapping = fyne.TextWrapWord
	u.homeDescriptionRow = flushText(u.homeDescription)

	u.updateBtn = widget.NewButton(u.tr("Update files"), func() { u.updateFilesOnly(false) })
	u.verifyBtn = widget.NewButton(u.tr("Verify files"), func() { u.updateFilesOnly(true) })
	u.playButton = widget.NewButtonWithIcon(u.tr("Play"), theme.MediaPlayIcon(), func() { u.launchGame(false) })
	u.playButton.Importance = widget.HighImportance

	u.signInButton = widget.NewButton(u.tr("Sign in"), u.onSignInTapped)
	u.signInButton.Importance = widget.HighImportance

	u.launchSummary = widget.NewLabel("")
	u.launchSummary.Wrapping = fyne.TextWrapWord
	u.launchSummary.Importance = widget.LowImportance
	u.launchSetupButton = widget.NewButtonWithIcon(u.tr("Set up launch"), theme.NavigateNextIcon(), func() {
		rootPath, err := u.clientRoot()
		if err == nil {
			_, err = selectedGameExecutable(rootPath)
		}
		if err != nil {
			u.setSetupStep(1)
		} else {
			u.setSetupStep(2)
		}
		u.switchScreen("setup")
	})
	u.launchSetupButton.Importance = widget.LowImportance
	u.launchSetupButton.IconPlacement = widget.ButtonIconTrailingText

	u.homeProfileBar = container.NewGridWithColumns(2)
	u.rebuildHomeProfileButtons()
	segBG := canvas.NewRectangle(color.NRGBA{R: 7, G: 15, B: 26, A: 225})
	segBG.StrokeColor = hexColor(colorBorder)
	segBG.StrokeWidth = 1
	segBG.CornerRadius = 8
	profileBar := container.NewStack(segBG, container.New(layout.NewCustomPaddedLayout(3, 3, 3, 3),
		u.homeProfileBar,
	))
	u.refreshRealmsBtn = widget.NewButtonWithIcon("", theme.ViewRefreshIcon(), u.onRefreshRealmsTapped)
	u.refreshRealmsBtn.Importance = widget.LowImportance
	profileHeader := container.NewBorder(nil, nil, nil, u.refreshRealmsBtn, profileBar)

	u.profileHint = widget.NewLabel(u.profileHintText(u.selectedGame()))
	u.profileHint.Wrapping = fyne.TextWrapWord
	u.profileHint.Importance = widget.LowImportance

	u.signOutButton = widget.NewButton(u.tr("Sign out…"), u.onSignOutTapped)
	u.signOutButton.Importance = widget.LowImportance

	u.settingsButton = widget.NewButtonWithIcon(u.tr("Settings"), theme.SettingsIcon(), u.onSettingsTapped)

	u.fileActions = container.NewGridWithColumns(2, u.updateBtn, u.verifyBtn)
	homeActions := container.NewBorder(nil, nil, nil, u.settingsButton, u.fileActions)
	u.launchRow = container.NewBorder(nil, nil, nil, container.NewCenter(u.launchSetupButton),
		container.NewVBox(layout.NewSpacer(), flushText(u.launchSummary), layout.NewSpacer()))

	primaryCard := uiGlassCard(container.NewVBox(
		profileHeader,
		flushText(u.profileHint),
		widget.NewSeparator(),
		u.updateState,
		container.NewBorder(nil, nil, nil, u.signOutButton, flushText(u.homeHeading)),
		u.homeDescriptionRow,
		u.signInButton,
		u.playButton,
		u.launchRow,
		homeActions,
		u.statusRow,
	))

	addonManageButton := widget.NewButton(u.tr("Browse add-ons"), func() { u.switchScreen("addons") })
	u.homeAddonStatus = widget.NewLabel(u.addonStatus.Text)
	u.homeAddonStatus.Truncation = fyne.TextTruncateEllipsis
	u.homeAddonStatus.Importance = widget.LowImportance
	addonRow := container.NewBorder(nil, nil, container.NewCenter(headingText(u.tr("Add-ons"), 16)), addonManageButton)
	u.openFolderButton = widget.NewButton(u.tr("Open game folder"), func() {
		rootPath, err := u.clientRoot()
		if err != nil {
			u.showErr(u.tr("Choose a client folder"), err)
			return
		}
		if err := exec.Command("xdg-open", rootPath).Start(); err != nil {
			u.showErr(u.tr("Could not open game folder"), err)
		}
	})
	u.openFolderButton.Importance = widget.LowImportance
	supportFooter := container.NewBorder(nil, nil, u.newTroubleshootButton(), u.openFolderButton)
	supportCard := uiGlassCard(container.NewVBox(addonRow, flushText(u.homeAddonStatus), widget.NewSeparator(), supportFooter))

	homeCards := container.New(layout.NewCustomPaddedVBoxLayout(8), primaryCard, layout.NewSpacer(), supportCard)
	u.homeScroll = container.NewVScroll(nil)
	u.homeScroll.Content = container.New(homeLayout{viewport: u.homeScroll}, uiGlassCard(newsPreview), homeCards)
	return u.homeScroll
}

func (u *launcherUI) rebuildHomeProfileButtons() {
	if u.homeProfileBar == nil {
		return
	}
	buttons := make([]*widget.Button, 0, len(u.profileChoiceLabels))
	objects := make([]fyne.CanvasObject, 0, len(u.profileChoiceLabels))
	busy := u.gameActionBusy()
	for _, label := range u.profileChoiceLabels {
		choice := label
		btn := widget.NewButton(choice, func() {
			if !u.gameActionBusy() && u.game != nil && u.game.Selected != choice {
				u.game.SetSelected(choice)
			}
		})
		setEnabled(btn, !busy)
		buttons = append(buttons, btn)
		objects = append(objects, btn)
	}
	u.homeProfileButtons = buttons
	cols := 2
	if len(buttons) == 3 {
		cols = 3
	}
	u.homeProfileBar.Layout = layout.NewGridLayoutWithColumns(cols)
	u.homeProfileBar.Objects = objects
	u.syncHomeProfileButtons()
	u.homeProfileBar.Refresh()
}

func (u *launcherUI) syncHomeProfileButtons() {
	if len(u.homeProfileButtons) == 0 {
		return
	}
	active := u.selectedGame()
	for i, btn := range u.homeProfileButtons {
		if i < len(u.profileSlugs) && u.profileSlugs[i] == active {
			btn.Importance = widget.MediumImportance
		} else {
			btn.Importance = widget.LowImportance
		}
		btn.Refresh()
	}
}

func (u *launcherUI) credentialRootForDiscovery() (string, string, bool) {
	if active, err := u.clientRoot(); err == nil {
		return active, u.selectedGame(), true
	}
	u.mu.Lock()
	prefs := u.prefs
	u.mu.Unlock()
	var fallback, fallbackSlug string
	for _, slug := range prefs.ProfileSlugs() {
		raw := strings.TrimSpace(prefs.RootForProfile(slug))
		if raw == "" {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			continue
		}
		info, err := os.Lstat(abs)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if (&launcher.CredentialStore{Root: abs}).HasSavedSignIn() {
			return abs, slug, false
		}
		if fallback == "" {
			fallback = abs
			fallbackSlug = slug
		}
	}
	return fallback, fallbackSlug, false
}

func (u *launcherUI) onRefreshRealmsTapped() {
	if u.gameActionBusy() {
		return
	}
	credRoot, credProfile, usingActive := u.credentialRootForDiscovery()
	if credRoot == "" {
		u.showErr(u.tr("Choose a client folder"), errors.New(u.tr("Choose a game folder first to sign in and check realms.")))
		return
	}
	u.discoveringGames = true
	u.status.SetText(u.tr("Checking available realms…"))
	u.refreshSetup()
	u.async(func(ctx context.Context) {
		auth := u.newAuthenticator(credProfile, credRoot, false)
		_, manifest, err := auth.Authenticate(ctx, false)
		if ctx.Err() != nil {
			return
		}
		u.post(func() {
			u.discoveringGames = false
			switch {
			case err == nil:
				added := u.applyDiscoveredGames(manifest.Data.Games)
				switch {
				case added == 1:
					u.status.SetText(u.tr("Found 1 new game profile."))
				case added > 1:
					u.status.SetText(u.tr("Found %d new game profiles.", added))
				default:
					u.status.SetText(u.tr("Realms checked · %d available.", len(manifest.Data.Games)))
				}
				if usingActive {
					u.sessionChecked = false
					u.refreshAfterSignIn()
				}
				if auth.Warning != "" {
					u.showDetails(u.tr("Sign-in warning"), u.tr(auth.Warning))
				}
			case !errors.Is(err, context.Canceled):
				u.status.SetText(u.tr("Could not check realms"))
				u.showDetails(u.tr("Could not check realms"), authDetails(err.Error(), auth))
			default:
				u.status.SetText(u.tr("Realm check canceled."))
			}
			u.refreshSetup()
		})
	})
}

func (u *launcherUI) onSignInTapped() {
	if u.gameActionBusy() {
		return
	}
	rootPath, err := u.clientRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	u.mu.Lock()
	target := u.statusTarget
	profile := u.prefs.GameSlug
	u.mu.Unlock()
	u.signingIn = true
	u.refreshSetup()
	u.async(func(ctx context.Context) {
		auth := u.newAuthenticator(profile, rootPath, false)
		_, manifest, err := auth.Authenticate(ctx, false)
		if ctx.Err() != nil {
			return
		}
		u.post(func() {
			u.signingIn = false
			u.mu.Lock()
			matches := target == u.statusTarget
			u.mu.Unlock()
			if matches {
				switch {
				case err == nil:
					u.applyDiscoveredGames(manifest.Data.Games)
					u.sessionChecked = false
					u.status.SetText(u.tr("Signed in"))
					u.refreshAfterSignIn()
					if auth.Warning != "" {
						u.showDetails(u.tr("Sign-in warning"), u.tr(auth.Warning))
					}
				case !errors.Is(err, context.Canceled):
					u.showDetails(u.tr("Sign-in failed"), authDetails(err.Error(), auth))
				case auth.Warning != "":
					u.showDetails(u.tr("Sign-in warning"), auth.Warning)
				}
			}
			u.refreshSetup()
		})
	})
}

func (u *launcherUI) onSignOutTapped() {
	if u.gameActionBusy() {
		return
	}
	rootPath, err := u.clientRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	message := wrappedLabel(u.tr("This clears the session and any saved password for %s. It won't sign you out of WoW.", u.game.Selected))
	d := dialog.NewCustomConfirm(u.tr("Sign out of the launcher?"), u.tr("Sign out"), u.tr("Cancel"), message, func(ok bool) {
		if !ok || u.gameActionBusy() {
			return
		}
		u.signingIn = true
		u.refreshSetup()
		u.async(func(ctx context.Context) {
			err := (&launcher.Authenticator{Store: &launcher.CredentialStore{Root: rootPath}}).Forget()
			if ctx.Err() != nil {
				return
			}
			u.post(func() {
				u.signingIn = false
				if err == nil {
					if !u.hasSavedLoginFor(rootPath) {
						u.mu.Lock()
						clearedAutoLogin := u.prefs.SharedAutoLogin()
						if clearedAutoLogin {
							u.prefs.SetAutoLogin(false)
						}
						u.mu.Unlock()
						if clearedAutoLogin {
							u.save()
						}
					}
				}
				u.clientTargetChanged()
				if err != nil {
					u.showDetails(u.tr("Could not sign out"), err.Error())
				} else {
					u.status.SetText(u.tr("Signed out of the launcher."))
				}
			})
		})
	}, u.w)
	d.Resize(fyne.NewSize(min(480, u.w.Canvas().Size().Width-32), 170))
	d.Show()
}

func (u *launcherUI) onSettingsTapped() {
	if u.gameActionBusy() {
		return
	}
	u.mu.Lock()
	profile := u.prefs.GameSlug
	original := u.prefs
	u.mu.Unlock()
	before := original.GameSettingsForProfile(profile)
	addToApplications := func() error { return launcher.InstallApplicationShortcut(u.launcherPath, launcherMark) }
	hasSavedLogin := u.hasSavedLoginFor(u.selectedRoot())
	selectedRoot := u.selectedRoot()
	var openProfileSync func()
	var openDeleteClient func(closeSettings func())
	if strings.TrimSpace(selectedRoot) != "" {
		openProfileSync = func() { u.showProfileSyncDialog(profile, selectedRoot) }
		openDeleteClient = func(closeSettings func()) { u.showDeleteClientDialog(profile, selectedRoot, closeSettings) }
	}
	showSettings(u.w, u.tr, u.profileShortName(profile), original.LauncherLanguage, original.LaunchTargetForProfile(profile).Manager, hasSavedLogin, before, u.cvarsFor(profile, selectedRoot), openProfileSync, openDeleteClient, addToApplications, func(settings launcher.GameSettings, language string) {
		u.mu.Lock()
		u.prefs.SetGameSettingsForProfile(profile, settings)
		u.prefs.LauncherLanguage = language
		next := u.prefs
		u.mu.Unlock()
		if !u.save() {
			u.mu.Lock()
			u.prefs = original
			u.mu.Unlock()
			return
		}
		message := "Settings saved."
		patchesChanged := settings.Language != before.Language || settings.ManageHD != before.ManageHD ||
			settings.HDCharacters != before.HDCharacters || settings.HDCreatures != before.HDCreatures
		if patchesChanged {
			message = "Settings saved. Update files to apply game changes."
		}
		if (u.runningLanguage == "fr") != (language == "fr") {
			u.reload(next, message)
			return
		}
		if patchesChanged {
			u.resetUpdate()
		}
		u.status.SetText(u.tr(message))
		u.refreshSetup()
	})
}

package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func (u *launcherUI) buildSetupView() fyne.CanvasObject {
	u.browse = widget.NewButton(u.tr("Choose folder…"), u.chooseFolder)
	u.browseExecutable = widget.NewButton(u.tr("Choose Wow.exe…"), u.chooseExecutable)
	u.searchFolders = widget.NewButton(u.tr("Search common locations"), u.findGameFolder)
	u.firstRunChoices = container.NewGridWithColumns(2,
		widget.NewButton(u.tr("I already have Ebonhold"), u.findGameFolder),
		widget.NewButton(u.tr("I need to install it"), func() { showInstallHelp(u.w, u.tr) }),
	)
	u.copyPTR = widget.NewButton(u.tr("Create PTR copy…"), u.onCopyPTRTapped)

	u.gameExecutableInfo = widget.NewLabel(u.tr("Choose a folder containing Data/ and Wow.exe"))
	u.gameExecutableInfo.Wrapping = fyne.TextWrapWord
	u.managerInfo = widget.NewLabel("")
	u.managerInfo.Wrapping = fyne.TextWrapWord
	u.managerInfo.Importance = widget.LowImportance
	u.managerHint = widget.NewLabel("")
	u.managerHint.Wrapping = fyne.TextWrapWord

	u.preset = widget.NewMultiLineEntry()
	u.preset.Wrapping = fyne.TextWrapWord
	u.preset.Disable()

	u.reviewTitle = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	u.reviewNext = widget.NewLabel("")
	u.reviewNext.Wrapping = fyne.TextWrapWord
	u.setupSummaryFolder = widget.NewLabel("")
	u.setupSummaryFolder.Wrapping = fyne.TextWrapBreak
	u.setupSummaryProfile = widget.NewLabel("")
	u.setupSummaryManager = widget.NewLabel("")
	u.setupSummaryManager.Wrapping = fyne.TextWrapBreak

	u.stepHeaders = []*widget.Label{
		widget.NewLabel("1  Game folder"),
		widget.NewLabel(""),
		widget.NewLabel(""),
	}

	folderHint := widget.NewLabel(u.tr("Choose the Ebonhold folder. It contains Wow.exe and a folder named Data."))
	folderHint.Wrapping = fyne.TextWrapWord
	step1Content := container.NewVBox(
		widget.NewLabelWithStyle(u.tr("Choose the game folder"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		u.firstRunChoices,
		folderHint,
		widget.NewLabelWithStyle(u.tr("Game files folder"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		container.NewBorder(nil, nil, nil, container.NewHBox(u.browse, u.browseExecutable), u.root),
		u.gameExecutableInfo,
		container.NewGridWithColumns(2,
			u.searchFolders,
			container.NewVBox(widget.NewLabel(u.tr("Game profile")), u.game),
		),
		u.copyPTR,
	)

	managerOptions := make([]fyne.CanvasObject, 0, len(u.managerChoices)-1)
	for _, manager := range u.managerChoices {
		button := widget.NewButton(u.managerNames[manager], func() { u.setManager(manager) })
		u.managerButtons[manager] = button
		if manager != "" {
			managerOptions = append(managerOptions, button)
		}
	}
	u.targetButton = widget.NewButton("", u.editLaunchTarget)
	managerNotice := widget.NewLabel(u.tr("The launcher does not edit your manager's settings."))
	managerNotice.Wrapping = fyne.TextWrapWord
	managerNotice.Importance = widget.LowImportance
	u.managerInstall = container.NewVBox(
		wrappedLabel(u.tr("New to Linux? Install Bottles and create a Gaming bottle. Use Run Executable to open Wow.exe, then select that bottle here.")),
		container.NewHBox(bottlesInstallLink(u.tr)),
	)
	u.managerInstall.Hide()
	step2Content := container.New(layout.NewCustomPaddedVBoxLayout(8),
		headingText(u.tr("Which app do you use to start Ebonhold?"), 16),
		flushText(u.managerInfo),
		u.managerInstall,
		container.NewGridWithColumns(2, managerOptions...),
		flushText(u.managerHint),
		container.NewBorder(nil, nil, u.targetButton, u.managerButtons[""]),
		flushText(managerNotice),
	)

	u.copyPreset = widget.NewButton(u.tr("Copy launch command"), func() {
		u.w.Clipboard().SetContent(u.preset.Text)
		u.setupNotice.SetText(u.tr("Launch command copied."))
	})
	u.advanced = widget.NewAccordion(widget.NewAccordionItem(u.tr("Advanced: start from your game manager"), container.NewVBox(u.preset, u.copyPreset)))
	summaryValue := func(label *widget.Label) fyne.CanvasObject {
		return container.New(layout.NewCustomPaddedLayout(0, 0, 12, 0), flushText(label))
	}
	u.testLaunch = widget.NewButtonWithIcon(u.tr("Test launch"), theme.MediaPlayIcon(), func() { u.launchGame(true) })
	step3Content := container.New(layout.NewCustomPaddedVBoxLayout(10),
		flushText(u.reviewTitle),
		flushText(u.reviewNext),
		widget.NewSeparator(),
		container.New(layout.NewFormLayout(),
			flushText(widget.NewLabel(u.tr("Game profile"))), summaryValue(u.setupSummaryProfile),
			flushText(widget.NewLabel(u.tr("Game folder"))), summaryValue(u.setupSummaryFolder),
			flushText(widget.NewLabel(u.tr("Start with"))), summaryValue(u.setupSummaryManager),
		),
		container.NewHBox(u.testLaunch),
		u.advanced,
	)

	u.setupScreens = map[int]fyne.CanvasObject{1: step1Content, 2: step2Content, 3: step3Content}
	u.setupPanel = container.NewMax(step1Content)
	u.setupBack = widget.NewButton(u.tr("Back"), func() {
		if u.setupStep > 1 {
			u.setSetupStep(u.setupStep - 1)
		}
	})
	u.setupNext = widget.NewButton(u.tr("Continue"), u.onSetupNext)
	u.setupNext.Importance = widget.HighImportance

	setupStepBar := container.NewGridWithColumns(3, flushText(u.stepHeaders[0]), flushText(u.stepHeaders[1]), flushText(u.stepHeaders[2]))
	setupFooter := container.NewBorder(nil, nil, u.setupBack, container.NewHBox(u.newTroubleshootButton(), u.setupNext), u.setupNotice)
	setupColumn := container.New(layout.NewCustomPaddedVBoxLayout(8),
		headingText(u.tr("Set up your game client"), theme.TextSize()+10),
		setupStepBar,
		widget.NewSeparator(),
		uiCard(u.setupPanel),
	)
	u.setupScroll = container.NewVScroll(container.New(centeredSetupColumn{}, setupColumn))
	u.setupView = container.NewBorder(nil, container.New(centeredSetupColumn{}, setupFooter), nil, nil, u.setupScroll)
	return u.setupView
}

func (u *launcherUI) managerLaunchHint(manager string) string {
	switch manager {
	case "steam":
		return u.tr("Use a separate Steam shortcut pointing to this profile's Wow.exe.")
	case "lutris":
		return u.tr("Use a separate Lutris entry pointing to this profile's Wow.exe.")
	case "bottles-native", "bottles-flatpak":
		return u.tr("A bottle is the Windows setup Bottles uses to run the game. Choose the one you use for Ebonhold.")
	default:
		return u.tr("You can update here and open the game yourself.")
	}
}

func (u *launcherUI) setManager(manager string) {
	if u.gameActionBusy() {
		return
	}
	u.mu.Lock()
	profile := u.prefs.GameSlug
	old := u.prefs.LaunchTargetForProfile(profile)
	if old.Manager != manager {
		u.prefs.SetLaunchTargetForProfile(profile, launcher.LaunchTarget{Manager: manager})
	}
	u.mu.Unlock()
	if old.Manager != manager && !u.save() {
		u.mu.Lock()
		u.prefs.SetLaunchTargetForProfile(profile, old)
		u.mu.Unlock()
	}
	u.refreshSetup()
}

func (u *launcherUI) editLaunchTarget() {
	target := u.launchTarget()
	profile, path := u.selectedGame(), u.selectedRoot()
	gameFolder, err := u.clientRoot()
	if err != nil {
		u.setupNotice.SetText(u.tr(err.Error()))
		return
	}
	showLaunchTarget(u.windowCtx, u.w, u.tr, target, gameFolder, func(id string) {
		if u.gameActionBusy() || u.selectedGame() != profile || u.selectedRoot() != path || u.launchTarget() != target {
			return
		}
		next := launcher.LaunchTarget{Manager: target.Manager, ID: id}
		u.mu.Lock()
		err := u.prefs.ValidateLaunchTargetForProfile(profile, next)
		if err == nil {
			u.prefs.SetLaunchTargetForProfile(profile, next)
		}
		u.mu.Unlock()
		if err != nil {
			u.setupNotice.SetText(u.tr(err.Error()))
			return
		}
		if !u.save() {
			u.mu.Lock()
			u.prefs.SetLaunchTargetForProfile(profile, target)
			u.mu.Unlock()
			return
		}
		u.setupNotice.SetText("")
		u.refreshSetup()
	})
}

func (u *launcherUI) chooseFolder() {
	if u.gameActionBusy() {
		return
	}
	profile := u.selectedGame()
	picker := dialog.NewFolderOpen(func(uri fyne.ListableURI, e error) {
		if e == nil && uri != nil && !u.gameActionBusy() && u.selectedGame() == profile {
			u.root.SetText(uri.Path())
		}
	}, u.w)
	showSetupPicker(u.w, picker, u.tr("Choose game folder"))
}

func (u *launcherUI) chooseExecutable() {
	if u.gameActionBusy() {
		return
	}
	profile := u.selectedGame()
	picker := dialog.NewFileOpen(func(file fyne.URIReadCloser, err error) {
		if file != nil {
			defer file.Close()
		}
		if u.gameActionBusy() || u.selectedGame() != profile {
			return
		}
		if err != nil {
			u.setupNotice.SetText(err.Error())
			return
		}
		if file == nil {
			return
		}
		uri := file.URI()
		if uri.Scheme() != "file" || uri.Name() != "Wow.exe" {
			u.setupNotice.SetText(u.tr("Choose Wow.exe in the Ebonhold game folder."))
			return
		}
		path := filepath.Dir(uri.Path())
		if _, err := selectedGameExecutable(path); err != nil {
			u.setupNotice.SetText(u.tr(err.Error()))
			return
		}
		u.root.SetText(path)
	}, u.w)
	picker.SetFilter(storage.NewExtensionFileFilter([]string{".exe"}))
	showSetupPicker(u.w, picker, u.tr("Choose Wow.exe…"))
}

func (u *launcherUI) findGameFolder() {
	if u.gameActionBusy() {
		return
	}
	u.mu.Lock()
	searchProfile := u.prefs.GameSlug
	searchRoot := u.prefs.RootForProfile(searchProfile)
	searchPrefs := u.prefs
	u.mu.Unlock()
	go func() {
		allCandidates := launcher.FindClientRoots()
		candidates := allCandidates[:0]
		for _, candidate := range allCandidates {
			if searchPrefs.ValidateRootForProfile(searchProfile, candidate) == nil {
				candidates = append(candidates, candidate)
			}
		}
		u.post(func() {
			if u.gameActionBusy() || u.selectedGame() != searchProfile || u.selectedRoot() != searchRoot {
				return
			}
			switch len(candidates) {
			case 0:
				messageText := u.tr("No game folder found. Choose the folder or select Wow.exe.")
				if len(allCandidates) > 0 {
					messageText = u.tr("The folders found are already assigned to the other profile. Choose a different folder containing Data/ and Wow.exe.")
				}
				u.setupNotice.SetText(messageText)
			case 1:
				message := widget.NewLabel(u.tr("Possible separate game folder found:\n%s\n\nUse this folder, or choose another one.", candidates[0]))
				message.Wrapping = fyne.TextWrapWord
				form := dialog.NewForm(u.tr("Confirm game folder"), u.tr("Use this folder"), u.tr("Choose another…"), []*widget.FormItem{widget.NewFormItem("", message)}, func(ok bool) {
					if ok && u.selectedGame() == searchProfile && u.selectedRoot() == searchRoot {
						u.root.SetText(candidates[0])
					} else if !ok && u.selectedGame() == searchProfile && u.selectedRoot() == searchRoot {
						u.chooseFolder()
					}
				}, u.w)
				form.Show()
			default:
				selection := widget.NewSelect(candidates, nil)
				selectedPath := widget.NewLabel(candidates[0])
				selectedPath.Wrapping = fyne.TextWrapBreak
				selection.OnChanged = func(path string) { selectedPath.SetText(path) }
				selection.SetSelected(candidates[0])
				message := widget.NewLabel(u.tr("Choose a separate folder containing your Ebonhold client. Nothing is selected until you confirm."))
				message.Wrapping = fyne.TextWrapWord
				form := dialog.NewForm(u.tr("Choose game folder"), u.tr("Use selected folder"), u.tr("Choose manually…"), []*widget.FormItem{
					widget.NewFormItem(u.tr("Possible folders"), selection),
					widget.NewFormItem(u.tr("Selected path"), selectedPath),
					widget.NewFormItem("", message),
				}, func(ok bool) {
					if ok && selection.Selected != "" && u.selectedGame() == searchProfile && u.selectedRoot() == searchRoot {
						u.root.SetText(selection.Selected)
					} else if !ok && u.selectedGame() == searchProfile && u.selectedRoot() == searchRoot {
						u.chooseFolder()
					}
				}, u.w)
				form.Show()
			}
		})
	}()
}

func (u *launcherUI) offerPTRCopy() bool {
	u.mu.Lock()
	profile, production, ptr := u.prefs.GameSlug, u.prefs.ProductionRoot, u.prefs.PTRRoot
	u.mu.Unlock()
	return profile == "roguelike" && strings.TrimSpace(production) != "" && setupFolderMissing(ptr)
}

func (u *launcherUI) onCopyPTRTapped() {
	canCopy := func() bool {
		return !u.gameActionBusy() && u.offerPTRCopy()
	}
	if !canCopy() {
		return
	}
	u.mu.Lock()
	original := u.prefs.ProductionRoot
	u.mu.Unlock()
	source, err := filepath.Abs(original)
	if original == "" || err != nil {
		u.setupNotice.SetText(u.tr("Choose the Production client folder in Setup."))
		return
	}
	if _, err := selectedGameExecutable(source); err != nil {
		u.setupNotice.SetText(u.tr("Choose the Production client folder in Setup."))
		return
	}
	beginCopy := func(path string) {
		if !canCopy() {
			return
		}
		opCtx, opCancel := context.WithCancel(u.windowCtx)
		u.setCopyActivity("Copying game files for PTR…", opCancel)
		u.copyWork.Add(1)
		go func() {
			defer u.copyWork.Done()
			defer opCancel()
			err := launcher.CopyClient(opCtx, source, path)
			canceled := errors.Is(err, context.Canceled)
			u.post(func() {
				u.setCopyActivity("", nil)
				if canceled {
					u.setupNotice.SetText(u.tr("PTR copy canceled."))
					return
				}
				if err != nil {
					u.setupNotice.SetText(u.tr("Could not create PTR copy") + ": " + u.tr(err.Error()))
					return
				}
				if u.selectedRoot() == path {
					// The path did not change, but this is a new installation.
					u.resetUpdate()
					u.clientTargetChanged()
				} else {
					u.root.SetText(path)
				}
				if u.selectedRoot() != path {
					u.setupNotice.SetText(u.tr("PTR copy created. Choose its folder to finish setup."))
					return
				}
				u.setupNotice.SetText(u.tr("PTR copy ready. Install PTR from Home before playing."))
			})
		}()
	}
	destination := widget.NewEntry()
	suggested := u.selectedRoot()
	if !filepath.IsAbs(suggested) {
		suggested = filepath.Join(filepath.Dir(source), "Ebonhold-PTR")
	}
	destination.SetText(suggested)
	destination.Validator = func(text string) error {
		if !filepath.IsAbs(strings.TrimSpace(text)) {
			return errors.New(u.tr("Enter the full path to a new PTR folder."))
		}
		return nil
	}
	form := dialog.NewForm(u.tr("Create PTR copy"), u.tr("Check space"), u.tr("Cancel"), []*widget.FormItem{
		widget.NewFormItem("", wrappedLabel(u.tr("Choose a new folder for the base game files. Your existing game files and sign-in stay untouched."))),
		widget.NewFormItem(u.tr("PTR folder"), destination),
	}, func(ok bool) {
		if !ok || !canCopy() {
			return
		}
		path := filepath.Clean(strings.TrimSpace(destination.Text))
		opCtx, opCancel := context.WithCancel(u.windowCtx)
		u.setCopyActivity("Checking space for the PTR copy…", opCancel)
		u.copyWork.Add(1)
		go func() {
			defer u.copyWork.Done()
			defer opCancel()
			needed, available, err := launcher.ClientCopySpace(opCtx, source, path)
			canceled := errors.Is(err, context.Canceled)
			u.post(func() {
				u.setCopyActivity("", nil)
				if canceled {
					u.setupNotice.SetText(u.tr("PTR copy canceled."))
					return
				}
				if err != nil {
					u.setupNotice.SetText(u.tr("Could not check copy space: %s", u.tr(err.Error())))
					return
				}
				if !canCopy() {
					return
				}
				folder := widget.NewLabel(path)
				folder.Wrapping = fyne.TextWrapBreak
				space := container.NewVBox(wrappedLabel(u.tr("PTR destination")), folder,
					wrappedLabel(u.tr("Estimated copy: %s\nFree on this drive: %s", copySize(needed), copySize(available))))
				size := fyne.NewSize(min(580, u.w.Canvas().Size().Width-32), min(315, u.w.Canvas().Size().Height-32))
				if needed > available {
					space.Add(wrappedLabel(u.tr("Not enough space. Choose a new folder on a drive with more free space.")))
					d := dialog.NewCustom(u.tr("Create PTR copy"), u.tr("Close"), container.NewVScroll(space), u.w)
					d.Resize(size)
					d.Show()
					return
				}
				space.Add(wrappedLabel(u.tr("The first PTR update may need more space.")))
				d := dialog.NewCustomConfirm(u.tr("Create PTR copy"), u.tr("Create copy"), u.tr("Cancel"), container.NewVScroll(space), func(ok bool) {
					if ok {
						beginCopy(path)
					}
				}, u.w)
				d.Resize(size)
				d.Show()
			})
		}()
	}, u.w)
	form.Resize(fyne.NewSize(580, 250))
	form.Show()
}

func (u *launcherUI) onSetupNext() {
	if u.setupStep == 1 {
		rootPath, err := u.clientRoot()
		if err == nil {
			_, err = selectedGameExecutable(rootPath)
		}
		if err != nil {
			u.setupNotice.SetText(u.tr("Choose a valid game folder first: %s", u.tr(err.Error())))
			return
		}
		u.migrateSavedPasswords(rootPath)
	}
	if u.setupStep < 3 {
		u.setSetupStep(u.setupStep + 1)
		return
	}
	if !u.reviewFolderReady {
		u.setSetupStep(1)
		return
	}
	if u.launchTarget().Manager != "" && !u.reviewLaunchReady {
		u.editLaunchTarget()
		return
	}
	u.setSetupStep(1)
	u.switchScreen("home")
}

func (u *launcherUI) setSetupStep(step int) {
	if step < 1 {
		step = 1
	}
	if step > 3 {
		step = 3
	}
	u.setupStep = step
	u.setupNotice.SetText("")
	u.refreshSetup()
	if u.setupScroll != nil {
		u.setupScroll.ScrollToTop()
	}
}

func (u *launcherUI) refreshSetup() {
	target := u.launchTarget()
	key := target.Manager
	selected := u.managerNames[key]
	busy := u.gameActionBusy()
	if key == "" {
		u.targetButton.Hide()
	} else {
		u.targetButton.SetText(launchTargetTitle(u.tr, key))
		u.targetButton.Show()
	}
	setEnabled(u.targetButton, key != "" && !busy)
	u.mu.Lock()
	u.reviewLaunchReady = u.prefs.ValidateLaunchTargetForProfile(u.prefs.GameSlug, target) == nil
	u.mu.Unlock()
	canCopy := u.offerPTRCopy()
	if canCopy {
		u.copyPTR.Show()
		setEnabled(u.copyPTR, !busy)
	} else {
		u.copyPTR.Hide()
	}
	rootPath, rootErr := u.clientRoot()
	executableErr := rootErr
	if rootErr == nil {
		_, executableErr = selectedGameExecutable(rootPath)
	}
	if executableErr != nil {
		u.gameExecutableInfo.SetText(u.tr("Game files not ready: %s", u.tr(executableErr.Error())))
	} else {
		u.gameExecutableInfo.SetText(u.tr("Ready · Data/ and Wow.exe found"))
	}
	if u.selectedRoot() == "" {
		u.gameExecutableInfo.Hide()
	} else {
		u.gameExecutableInfo.Show()
	}
	u.reviewFolderReady = executableErr == nil
	needsPTRInstall := u.reviewFolderReady && u.selectedGame() == "roguelike" && launcher.PTRNeedsInstall(rootPath)
	if u.reviewFolderReady && u.reviewLaunchReady && !needsPTRInstall {
		u.testLaunch.Show()
	} else {
		u.testLaunch.Hide()
	}
	setEnabled(u.testLaunch, !busy)
	newInstall := !u.reviewFolderReady && (u.selectedGame() != "roguelike" || !canCopy)
	if newInstall {
		u.firstRunChoices.Show()
		u.searchFolders.Hide()
	} else {
		u.firstRunChoices.Hide()
		u.searchFolders.Show()
	}
	u.setupSummaryFolder.SetText(rootPath)
	if rootErr != nil {
		u.setupSummaryFolder.SetText(u.tr("Not selected"))
	}
	u.setupSummaryProfile.SetText(u.game.Selected)
	targetText := selected
	if target.ID != "" && strings.HasPrefix(key, "bottles-") {
		targetText += " · " + target.ID
	}
	u.setupSummaryManager.SetText(targetText)

	u.refreshUpdateUI()

	u.managerInfo.SetText(u.detectedManager)
	u.managerHint.SetText(u.managerLaunchHint(key))
	for _, manager := range u.managerChoices {
		button := u.managerButtons[manager]
		button.Icon = nil
		button.Importance = widget.MediumImportance
		if manager == key {
			button.Icon = theme.ConfirmIcon()
			button.Importance = widget.HighImportance
		}
		if manager == "" {
			button.Importance = widget.LowImportance
		}
		setEnabled(button, !busy)
		button.Refresh()
	}
	stepNames := []string{u.tr("Game folder"), u.tr("How to launch"), u.tr("Next steps")}
	for i, label := range u.stepHeaders {
		text := fmt.Sprintf("%d  %s", i+1, stepNames[i])
		if u.setupStep > i+1 {
			text = "✓  " + stepNames[i]
		}
		label.SetText(text)
		label.TextStyle = fyne.TextStyle{Bold: u.setupStep == i+1}
		label.Refresh()
	}
	u.setupPanel.Objects = []fyne.CanvasObject{u.setupScreens[u.setupStep]}
	u.setupPanel.Refresh()
	u.setupBack.Hide()
	if u.setupStep > 1 {
		u.setupBack.Show()
		u.setupBack.Enable()
	}
	if u.setupStep == 3 {
		next := u.tr("Go to Home")
		switch {
		case !u.reviewFolderReady:
			u.reviewTitle.SetText(u.tr("Game folder needed"))
			u.reviewNext.SetText(u.tr("Choose the folder that contains Ebonhold's game files."))
			next = u.tr("Choose game folder")
		case key != "" && !u.reviewLaunchReady:
			u.reviewTitle.SetText(u.tr("One more step before you can play"))
			u.reviewNext.SetText(u.managerLaunchHint(key))
			next = launchTargetTitle(u.tr, key)
		case needsPTRInstall:
			u.reviewTitle.SetText(u.tr("Update this PTR copy before playing."))
			message := u.tr("On Home, sign in if asked and choose Install PTR.")
			if key == "" {
				message += " " + u.tr("Then start the game from your usual app.")
			}
			u.reviewNext.SetText(message)
		case key == "":
			u.reviewTitle.SetText(u.tr("Ready to update"))
			u.reviewNext.SetText(u.tr("On Home, sign in if asked and choose Update files.") + " " + u.tr("Then start the game from your usual app."))
		default:
			u.reviewTitle.SetText(u.tr("Ready to play"))
			u.reviewNext.SetText(u.tr("Use Test launch to try opening WoW without a launcher update. You can also use Play from Home."))
		}
		u.setupNext.SetText(next)
		setEnabled(u.setupNext, !busy)
		if u.reviewFolderReady && u.reviewLaunchReady {
			u.mu.Lock()
			settings := u.prefs.GameSettingsForProfile(u.prefs.GameSlug)
			u.mu.Unlock()
			var args []string
			if strings.HasPrefix(key, "bottles-") {
				args = settings.BottlesArguments()
			}
			u.preset.SetText(target.Preset(u.launcherPath, rootPath, u.selectedGame(), args...))
			u.advanced.Show()
			setEnabled(u.copyPreset, !busy)
		} else {
			u.advanced.Hide()
		}
	} else {
		u.setupNext.SetText(u.tr("Continue"))
		setEnabled(u.setupNext, !busy && (u.setupStep != 1 || u.reviewFolderReady))
	}
	if u.setupView != nil {
		u.setupView.Refresh()
	}
}

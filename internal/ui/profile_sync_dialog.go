package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

type syncSourceChoice struct {
	slug  string
	label string
	root  string
	same  bool
}

func (u *launcherUI) syncSourceChoices(destSlug, destRoot string) []syncSourceChoice {
	u.mu.Lock()
	prefs := u.prefs
	u.mu.Unlock()

	var others []syncSourceChoice
	var selfChoice *syncSourceChoice
	seenRoots := make(map[string]bool)

	for _, slug := range prefs.ProfileSlugs() {
		rawRoot := strings.TrimSpace(prefs.RootForProfile(slug))
		if rawRoot == "" {
			continue
		}
		absRoot, err := filepath.Abs(rawRoot)
		if err != nil {
			continue
		}
		if _, err := selectedGameExecutable(absRoot); err != nil {
			continue
		}
		if seenRoots[absRoot] {
			continue
		}
		seenRoots[absRoot] = true
		label := u.profileShortName(slug)
		if slug == destSlug || absRoot == destRoot {
			selfChoice = &syncSourceChoice{
				slug:  slug,
				label: u.tr("%s (this client)", label),
				root:  absRoot,
				same:  true,
			}
			continue
		}
		others = append(others, syncSourceChoice{
			slug:  slug,
			label: label,
			root:  absRoot,
		})
	}
	if selfChoice != nil {
		others = append(others, *selfChoice)
	}
	return others
}

func (u *launcherUI) showProfileSyncDialog(destSlug, destRoot string) {
	destAbs, err := filepath.Abs(strings.TrimSpace(destRoot))
	if err != nil || destAbs == "" {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	if _, err := os.Lstat(destAbs); err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	sources := u.syncSourceChoices(destSlug, destAbs)
	if len(sources) == 0 {
		dialog.ShowInformation(u.tr("Copy add-ons & settings"), u.tr("Choose a valid client folder in Setup first."), u.w)
		return
	}

	sourceByLabel := make(map[string]syncSourceChoice, len(sources))
	sourceLabels := make([]string, 0, len(sources))
	for _, s := range sources {
		sourceByLabel[s.label] = s
		sourceLabels = append(sourceLabels, s.label)
	}

	allCharsOption := u.tr("All characters (keep names)")
	noCharsOption := u.tr("No character profiles found")

	intro := wrappedLabel(u.tr("Close WoW first. Matching files in %s will be overwritten.", u.profileShortName(destSlug)))
	intro.Importance = widget.LowImportance

	copyAddons := widget.NewCheck(u.tr("Add-ons (Interface/AddOns)"), nil)
	copyConfig := widget.NewCheck(u.tr("WoW config (WTF/Config.wtf)"), nil)
	copyAccount := widget.NewCheck(u.tr("Account settings & SavedVariables (WTF/Account)"), nil)
	copyChars := widget.NewCheck(u.tr("Character profiles"), nil)

	sourceCharSelect := widget.NewSelect([]string{noCharsOption}, nil)
	targetRealmEntry := widget.NewEntry()
	if destSlug != "" && destSlug != launcher.DefaultGameSlug {
		targetRealmEntry.SetText(u.expectedRealmName(destSlug))
	}
	targetRealmEntry.SetPlaceHolder(u.tr("Leave blank to keep source realm"))
	targetCharEntry := widget.NewEntry()
	targetCharEntry.SetPlaceHolder(u.tr("Leave blank to keep the same name"))
	charNote := wrappedLabel("")
	charNote.Importance = widget.LowImportance

	var (
		activeSource    syncSourceChoice
		discoveredChars []launcher.CharacterProfile
		charByLabel     map[string]launcher.CharacterProfile
		syncing         bool
		copyBtn         *widget.Button
		closeBtn        *widget.Button
		sourceSelect    *widget.Select
		statusLabel     = wrappedLabel("")
	)
	statusLabel.Importance = widget.LowImportance
	statusLabel.Hide()

	refreshCharControls := func() {
		hasChars := len(discoveredChars) > 0
		charsActive := copyChars.Checked && hasChars && !syncing
		setEnabled(sourceCharSelect, charsActive)
		setEnabled(targetRealmEntry, charsActive)
		specificChar := charsActive && sourceCharSelect.Selected != "" && sourceCharSelect.Selected != allCharsOption && sourceCharSelect.Selected != noCharsOption
		setEnabled(targetCharEntry, specificChar)
		if !specificChar {
			targetCharEntry.SetText("")
		}
		if activeSource.same {
			targetCharEntry.SetPlaceHolder(u.tr("New character name (required for same realm)"))
		} else {
			targetCharEntry.SetPlaceHolder(u.tr("Leave blank to keep the same name"))
		}
	}

	loadSource := func(choice syncSourceChoice) {
		activeSource = choice
		chars, _ := launcher.DiscoverCharacterProfiles(choice.root)
		discoveredChars = chars
		charByLabel = make(map[string]launcher.CharacterProfile, len(chars))

		if choice.same {
			copyAddons.SetChecked(false)
			copyConfig.SetChecked(false)
			copyAccount.SetChecked(false)
			copyAddons.Disable()
			copyConfig.Disable()
			copyAccount.Disable()
		} else {
			copyAddons.Enable()
			copyConfig.Enable()
			copyAccount.Enable()
			copyAddons.SetChecked(true)
			copyConfig.SetChecked(true)
			copyAccount.SetChecked(true)
		}

		if len(chars) == 0 {
			copyChars.SetChecked(false)
			copyChars.Disable()
			sourceCharSelect.Options = []string{noCharsOption}
			sourceCharSelect.SetSelected(noCharsOption)
			charNote.SetText(u.tr("No character profiles found in %s.", choice.label))
			charNote.Show()
		} else {
			copyChars.Enable()
			copyChars.SetChecked(true)
			var options []string
			if !choice.same {
				options = append(options, allCharsOption)
			}
			for _, cp := range chars {
				lbl := cp.Label()
				charByLabel[lbl] = cp
				options = append(options, lbl)
			}
			sourceCharSelect.Options = options
			sourceCharSelect.SetSelected(options[0])
			if choice.same {
				charNote.SetText(u.tr("Pick a character to copy its UI, chat, keybinds, and macros to a new character."))
			} else {
				charNote.SetText(u.tr("Copy all characters to %s, or pick one to copy to a new character name.", u.profileShortName(destSlug)))
			}
			charNote.Show()
		}
		refreshCharControls()
	}

	copyChars.OnChanged = func(bool) { refreshCharControls() }
	sourceCharSelect.OnChanged = func(string) { refreshCharControls() }
	sourceSelect = widget.NewSelect(sourceLabels, func(selected string) {
		if choice, ok := sourceByLabel[selected]; ok {
			loadSource(choice)
		}
	})
	sourceSelect.SetSelected(sourceLabels[0])

	sourcePanel := settingsSectionPanel(u.tr("SOURCE"), container.New(layout.NewFormLayout(),
		widget.NewLabel(u.tr("Copy from")), sourceSelect,
	))
	itemsPanel := settingsSectionPanel(u.tr("WHAT TO COPY"), container.NewVBox(
		copyAddons,
		copyConfig,
		copyAccount,
		copyChars,
	))
	charsPanel := settingsSectionPanel(u.tr("CHARACTER PROFILES"), container.New(layout.NewCustomPaddedVBoxLayout(6),
		flushText(charNote),
		container.New(layout.NewFormLayout(),
			widget.NewLabel(u.tr("Source character")), sourceCharSelect,
			widget.NewLabel(u.tr("Target realm")), targetRealmEntry,
			widget.NewLabel(u.tr("New character name")), targetCharEntry,
		),
	))

	body := container.NewVScroll(container.New(layout.NewCustomPaddedVBoxLayout(10),
		flushText(intro),
		sourcePanel,
		itemsPanel,
		charsPanel,
		flushText(statusLabel),
	))

	var d *dialog.CustomDialog
	closeBtn = widget.NewButton(u.tr("Close"), func() { d.Hide() })
	copyBtn = widget.NewButton(u.tr("Copy"), func() {
		if syncing {
			return
		}
		if u.gameActionBusy() {
			statusLabel.Importance = widget.WarningImportance
			statusLabel.SetText(u.tr("Wait for the current game operation to finish before copying."))
			statusLabel.Show()
			return
		}
		opts := launcher.ProfileSyncOptions{
			CopyAddons:     copyAddons.Checked,
			CopyConfig:     copyConfig.Checked,
			CopyAccountWTF: copyAccount.Checked,
			CopyCharacters: copyChars.Checked,
			TargetRealm:    strings.TrimSpace(targetRealmEntry.Text),
		}
		if opts.CopyCharacters {
			if cp, ok := charByLabel[sourceCharSelect.Selected]; ok {
				copyCP := cp
				opts.SourceCharacter = &copyCP
				opts.TargetCharacter = strings.TrimSpace(targetCharEntry.Text)
			}
		}
		srcRoot := activeSource.root
		syncing = true
		copyBtn.Disable()
		closeBtn.Disable()
		sourceSelect.Disable()
		copyAddons.Disable()
		copyConfig.Disable()
		copyAccount.Disable()
		copyChars.Disable()
		refreshCharControls()
		statusLabel.Importance = widget.LowImportance
		statusLabel.SetText(u.tr("Copying files…"))
		statusLabel.Show()

		u.async(func(ctx context.Context) {
			res, syncErr := launcher.SyncProfileData(ctx, srcRoot, destAbs, opts)
			if ctx.Err() != nil {
				return
			}
			u.post(func() {
				syncing = false
				copyBtn.Enable()
				closeBtn.Enable()
				sourceSelect.Enable()
				if !activeSource.same {
					copyAddons.Enable()
					copyConfig.Enable()
					copyAccount.Enable()
				}
				if len(discoveredChars) > 0 {
					copyChars.Enable()
				}
				refreshCharControls()
				if syncErr != nil {
					statusLabel.Importance = widget.DangerImportance
					statusLabel.SetText(u.tr("Could not copy files: %s", u.tr.diagnostic(syncErr.Error())))
					statusLabel.Show()
					return
				}
				summary := formatSyncSummary(u.tr, res)
				statusLabel.Importance = widget.SuccessImportance
				statusLabel.SetText(summary)
				statusLabel.Show()
				if res.AddonsCopied {
					u.refreshAddons()
				}
			})
		})
	})
	copyBtn.Importance = widget.HighImportance

	d = dialog.NewCustomWithoutButtons(u.tr("Copy add-ons & settings · %s", u.profileShortName(destSlug)), body, u.w)
	d.SetButtons([]fyne.CanvasObject{closeBtn, copyBtn})
	size := u.w.Canvas().Size()
	d.Resize(fyne.NewSize(min(580, size.Width-32), min(540, size.Height-24)))
	d.Show()
}

func formatSyncSummary(tr translate, res launcher.ProfileSyncResult) string {
	var parts []string
	if res.AddonsCopied {
		parts = append(parts, tr("add-ons"))
	}
	if res.ConfigCopied {
		parts = append(parts, "Config.wtf")
	}
	if res.AccountsCopied > 0 {
		parts = append(parts, tr("%d account(s)", res.AccountsCopied))
	}
	if res.CharactersCopied > 0 {
		parts = append(parts, tr("%d character profile(s)", res.CharactersCopied))
	}
	if len(parts) == 0 {
		return tr("No matching files were found to copy.")
	}
	return fmt.Sprintf("%s (%d %s).", tr("Copied %s", strings.Join(parts, ", ")), res.FilesCopied, tr("files"))
}

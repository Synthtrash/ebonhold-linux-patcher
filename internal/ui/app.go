package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

const (
	colorBG     = "#080f19"
	colorRail   = "#0c1724"
	colorCard   = "#102032"
	colorButton = "#1b3247"
	colorRaised = "#26465f"
	colorBorder = "#304a63"
	colorText   = "#eaf4ff"
	colorMuted  = "#afc4d9"
	colorBlue   = "#91dcff"
	colorGreen  = "#8be2ad"
	colorAmber  = "#ffcc91"
	colorRed    = "#ff9fa8"
)

var terminalEscape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

var checkLauncherRelease = launcher.CheckLatestRelease

var frostColors = map[fyne.ThemeColorName]color.Color{
	theme.ColorNameBackground:          hexColor(colorBG),
	theme.ColorNameButton:              hexColor(colorButton),
	theme.ColorNameDisabledButton:      hexColor(colorRail),
	theme.ColorNameDisabled:            hexColor(colorMuted),
	theme.ColorNameError:               hexColor(colorRed),
	theme.ColorNameFocus:               color.NRGBA{R: 70, G: 127, B: 168, A: 199},
	theme.ColorNameForeground:          hexColor(colorText),
	theme.ColorNameHyperlink:           hexColor(colorBlue),
	theme.ColorNameForegroundOnError:   hexColor(colorBG),
	theme.ColorNameForegroundOnPrimary: hexColor(colorBG),
	theme.ColorNameHover:               hexColor(colorRaised),
	theme.ColorNameInputBackground:     hexColor(colorRail),
	theme.ColorNameInputBorder:         hexColor(colorBorder),
	theme.ColorNameOverlayBackground:   hexColor(colorCard),
	theme.ColorNamePlaceHolder:         hexColor(colorMuted),
	theme.ColorNamePrimary:             hexColor(colorBlue),
	theme.ColorNameScrollBar:           hexColor(colorBorder),
	theme.ColorNameSeparator:           hexColor(colorBorder),
	theme.ColorNameSelection:           hexColor(colorRaised),
	theme.ColorNameSuccess:             hexColor(colorGreen),
	theme.ColorNameWarning:             hexColor(colorAmber),
}

type frostTheme struct {
	fyne.Theme
	compact bool
}

func (t frostTheme) Color(n fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	if c, ok := frostColors[n]; ok {
		return c
	}
	return t.Theme.Color(n, v)
}

func (t frostTheme) Size(n fyne.ThemeSizeName) float32 {
	size := t.Theme.Size(n)
	if n == theme.SizeNameText && !t.compact {
		return size + 2
	}
	return size
}

func hexColor(s string) color.Color {
	var r, g, b uint8
	_, _ = fmt.Sscanf(s, "#%02x%02x%02x", &r, &g, &b)
	return color.NRGBA{R: r, G: g, B: b, A: 255}
}

func uiCard(content fyne.CanvasObject) fyne.CanvasObject {
	background := canvas.NewRectangle(color.NRGBA{R: 16, G: 32, B: 50, A: 242})
	background.StrokeColor = hexColor(colorBorder)
	background.StrokeWidth = 1
	background.CornerRadius = 10
	return container.NewStack(background, container.New(layout.NewCustomPaddedLayout(12, 12, 14, 14), content))
}

func uiGlassCard(content fyne.CanvasObject) fyne.CanvasObject {
	background := canvas.NewRectangle(color.NRGBA{R: 11, G: 23, B: 37, A: 214})
	background.StrokeColor = color.NRGBA{R: 145, G: 220, B: 255, A: 64}
	background.StrokeWidth = 1
	background.CornerRadius = 10
	return container.NewStack(background, container.New(layout.NewCustomPaddedLayout(12, 12, 14, 14), content))
}

func headingText(text string, size float32) *canvas.Text {
	label := canvas.NewText(text, hexColor(colorText))
	label.TextSize = size
	label.TextStyle = fyne.TextStyle{Bold: true}
	return label
}

type loginPrompt struct {
	win              fyne.Window
	tr               translate
	allowAutoLogin   bool
	initialAutoLogin bool
}

func (p loginPrompt) PromptLogin(ctx context.Context, allowRemember bool) (launcher.LoginCredentials, error) {
	type answer struct {
		login launcher.LoginCredentials
		ok    bool
	}
	done := make(chan answer, 1)
	fyne.Do(func() {
		if ctx.Err() != nil {
			return
		}
		user, pass := widget.NewEntry(), widget.NewPasswordEntry()
		user.SetPlaceHolder(p.tr("Username"))
		pass.SetPlaceHolder(p.tr("Password"))
		items := []*widget.FormItem{
			widget.NewFormItem(p.tr("Username"), user),
			widget.NewFormItem(p.tr("Password"), pass),
		}
		if !(allowRemember && p.allowAutoLogin) {
			note := wrappedLabel(p.tr("This signs you in for updates and add-ons. Sign in to WoW separately."))
			items = append(items, widget.NewFormItem("", note))
		}
		remember := widget.NewCheck(p.tr("Remember launcher password"), nil)
		autoLogin := widget.NewCheck(p.tr("Auto-login to WoW"), nil)
		autoLogin.Disable()
		height := float32(265)
		if allowRemember {
			items = append(items, widget.NewFormItem("", remember))
			if p.allowAutoLogin {
				remember.OnChanged = func(checked bool) {
					if checked {
						autoLogin.Enable()
						if p.initialAutoLogin {
							autoLogin.SetChecked(true)
						}
					} else {
						autoLogin.SetChecked(false)
						autoLogin.Disable()
					}
				}
				warning := wrappedLabel(p.tr("Encrypted locally, but readable by apps running as you (and passed on the WoW command line with Auto-login). Leave off on shared PCs."))
				warning.Importance = widget.WarningImportance
				items = append(items, widget.NewFormItem("", autoLogin), widget.NewFormItem("", warning))
				height = 335
			} else {
				warning := wrappedLabel(p.tr(launcher.RememberPasswordWarning))
				warning.Importance = widget.WarningImportance
				items = append(items, widget.NewFormItem("", warning))
				height = 385
			}
		}
		d := dialog.NewForm(p.tr("Sign in"), p.tr("Sign in"), p.tr("Cancel"), items, func(ok bool) {
			done <- answer{login: launcher.LoginCredentials{
				Username:  user.Text,
				Password:  pass.Text,
				Remember:  allowRemember && remember.Checked,
				AutoLogin: allowRemember && p.allowAutoLogin && remember.Checked && autoLogin.Checked,
			}, ok: ok}
		}, p.win)
		size := p.win.Canvas().Size()
		d.Resize(fyne.NewSize(min(540, size.Width-32), min(height, size.Height-32)))
		d.Show()
	})
	select {
	case result := <-done:
		if !result.ok {
			return launcher.LoginCredentials{}, context.Canceled
		}
		return result.login, nil
	case <-ctx.Done():
		return launcher.LoginCredentials{}, ctx.Err()
	}
}

func queryServerStatus(ctx context.Context, api launcher.API, root string) (launcher.ServerStatus, bool, error) {
	token, err := (&launcher.CredentialStore{Root: root}).Token()
	if err != nil {
		return launcher.ServerStatus{}, false, err
	}
	if token == "" {
		return launcher.ServerStatus{}, false, errors.New("no cached sign-in")
	}
	status, err := api.Status(ctx, token)
	var httpErr *launcher.HTTPError
	if errors.As(err, &httpErr) && (httpErr.StatusCode == 401 || httpErr.StatusCode == 403) {
		return launcher.ServerStatus{}, false, err
	}
	return status, true, err
}

func queryRealmOrServerStatus(ctx context.Context, api launcher.API, root string) (*launcher.RealmStatus, launcher.ServerStatus, bool, error) {
	token, err := (&launcher.CredentialStore{Root: root}).Token()
	if err != nil {
		return nil, launcher.ServerStatus{}, false, err
	}
	if token == "" {
		return nil, launcher.ServerStatus{}, false, errors.New("no cached sign-in")
	}
	var httpErr *launcher.HTTPError
	if realmAPI, ok := api.(launcher.RealmStatusAPI); ok {
		rs, realmErr := realmAPI.RealmStatus(ctx, token)
		if realmErr == nil {
			return &rs, launcher.ServerStatus{}, true, nil
		}
		if errors.As(realmErr, &httpErr) && (httpErr.StatusCode == 401 || httpErr.StatusCode == 403) {
			return nil, launcher.ServerStatus{}, false, realmErr
		}
	}
	status, err := api.Status(ctx, token)
	if errors.As(err, &httpErr) && (httpErr.StatusCode == 401 || httpErr.StatusCode == 403) {
		return nil, launcher.ServerStatus{}, false, err
	}
	return nil, status, true, err
}

func setEnabled(control fyne.Disableable, enabled bool) {
	if enabled {
		control.Enable()
	} else {
		control.Disable()
	}
}

func Run(api *launcher.HTTPAPI, launcherRoot string) error {
	if api == nil {
		return errors.New("launcher API is unavailable")
	}
	launcherPath, err := os.Executable()
	if err != nil || launcherPath == "" {
		launcherPath = filepath.Join(launcherRoot, filepath.Base(os.Args[0]))
	}
	launcherPath, err = filepath.Abs(launcherPath)
	if err != nil {
		return errors.New("could not resolve launcher executable path")
	}
	prefsStore, err := launcher.NewPreferencesStore()
	if err != nil {
		return err
	}
	prefs, err := prefsStore.Load()
	if err != nil {
		return err
	}
	if !launcher.ValidGameSlug(prefs.GameSlug) {
		prefs.GameSlug = launcher.DefaultGameSlug
	}
	tr := launcherText(prefs.LauncherLanguage)
	a := app.NewWithID("com.project-ebonhold.launcher")
	unlockThread, err := prepareWindowBackend()
	if err != nil {
		return fmt.Errorf("initialize window backend: %w", err)
	}
	defer unlockThread()
	workArea := launcherWorkArea()
	shortEdge := min(workArea.Width, workArea.Height)
	compact := shortEdge > 0 && shortEdge <= compactDisplayEdge
	if compact && !nativeWayland && os.Getenv("FYNE_DISABLE_DPI_DETECTION") == "" {
		// A small panel can have high physical DPI even at 100% desktop scale.
		if err := os.Setenv("FYNE_DISABLE_DPI_DETECTION", "1"); err != nil {
			return err
		}
	}
	a.Settings().SetTheme(frostTheme{Theme: theme.DefaultTheme(), compact: compact})
	a.SetIcon(launcherIcon)
	w := a.NewWindow(tr("Ebonhold Launcher"))
	w.SetIcon(launcherIcon)
	statusTicker := time.NewTicker(30 * time.Second)
	defer statusTicker.Stop()
	stop := setupWindow(w, api, launcherPath, prefsStore, prefs, statusTicker.C, api.News)
	defer stop()
	w.Show()
	configureWaylandSwapInterval(w)
	fitLauncherWindow(w, workArea)
	a.Run()
	return nil
}

func setupWindow(w fyne.Window, api launcher.API, launcherPath string, prefsStore *launcher.PreferencesStore, prefs launcher.Preferences, statusTicks <-chan time.Time, fetchNews func(context.Context) ([]launcher.NewsArticle, error)) func() {
	w.SetPadded(false)
	w.Resize(fyne.NewSize(1024, 710))
	var stop func()
	var render func(launcher.Preferences, string)
	render = func(prefs launcher.Preferences, notice string) {
		if stop != nil {
			stop()
			w.Canvas().Unfocus()
			w.SetTitle(launcherText(prefs.LauncherLanguage)("Ebonhold Launcher"))
		}
		stop = renderWindow(w, api, launcherPath, prefsStore, prefs, statusTicks, fetchNews, render, notice)
	}
	render(prefs, "")
	return func() { stop() }
}

type launcherUI struct {
	w               fyne.Window
	api             launcher.API
	launcherPath    string
	prefsStore      *launcher.PreferencesStore
	fetchNews       func(context.Context) ([]launcher.NewsArticle, error)
	reload          func(launcher.Preferences, string)
	runningLanguage string
	tr              translate

	windowCtx    context.Context
	cancelWindow context.CancelFunc
	copyWork     sync.WaitGroup

	mu                   sync.Mutex
	prefs                launcher.Preferences
	inForeground         bool
	statusRefreshPending bool
	statusInFlight       bool
	sessionChecked    bool
	signInNeeded      bool
	signingIn         bool
	statusTarget      uint64
	addonTarget       uint64
	updateResult      launcher.UpdateResult
	updateHasRun      bool
	updateInProgress  bool
	updateQuietCheck  bool
	updateFailed      bool
	updateVerify      bool
	updateCanceled    bool
	updateError       string
	updateCancel      context.CancelFunc
	downloadStarted   time.Time
	copyInProgress    bool
	copyCancel        context.CancelFunc
	checkingLaunch        bool
	discoveringGames      bool
	consolidating         bool
	consolidateDialogOpen bool
	launchAttempt         uint64
	addonBusy          bool
	addonRefreshing    bool
	addonLoadedKey     string
	addonCache         map[string]addonSnapshot
	addonRows          []addonRow
	visibleAddonRows  []addonRow
	addonConflicts    []launcher.AddonConflict
	addonCharacters   []launcher.AddonCharacter
	addonCharacterKey string
	addonEnableStates map[string]launcher.AddonEnableState
	addonCategory     string
	addonSelected     map[string]bool
	githubAddons      *launcher.GitHubAddonClient
	detectedManager   string
	installedManagers map[string]bool
	setupStep         int
	reviewFolderReady bool
	reviewLaunchReady bool

	profileSlugs        []string
	profileChoiceLabels []string
	labelToSlug         map[string]string
	slugToLabel         map[string]string
	managerNames        map[string]string
	managerChoices      []string

	// Core shared controls
	root                  *widget.Entry
	game                  *widget.Select
	homeProfileBar        *fyne.Container
	homeProfileButtons    []*widget.Button
	refreshRealmsBtn      *widget.Button
	setupRefreshRealmsBtn *widget.Button
	syncingGameSelect     bool
	status           *widget.Label
	statusRow        *fyne.Container
	profileHint      *widget.Label
	setupNotice      *widget.Label
	serverStatus        *widget.Label
	serverStatusDot     *canvas.Circle
	serverStatusHalo    *canvas.Circle
	serverStatusRule    *canvas.Rectangle
	serverStatusTap     *statusTapTarget
	lastRealmStatus     *launcher.RealmStatus
	lastServerStatus    *launcher.ServerStatus
	statusDialogRefresh func()
	header              *fyne.Container
	content         *fyne.Container
	screenStack     *fyne.Container
	screenViews     map[string]fyne.CanvasObject
	navIndicators   map[string]*canvas.Rectangle
	dimWallpaper    *canvas.Rectangle
	copyActivity    *widget.Label
	copyProgress    *widget.ProgressBarInfinite
	cancelCopyBtn   *widget.Button
	copyBanner        *fyne.Container
	consolidateBanner *fyne.Container
	consolidateLabel  *widget.Label
	releaseBanner     *fyne.Container
	releaseLabel     *widget.Label
	releaseLink      *widget.Hyperlink
	availableRelease *launcher.ReleaseInfo

	// Home view controls
	homeScroll         *container.Scroll
	updateState        *canvas.Text
	homeHeading        *widget.Label
	homeDescription    *widget.Label
	homeDescriptionRow *fyne.Container
	launchSummary      *widget.Label
	homeAddonStatus    *widget.Label
	fileActions        *fyne.Container
	launchRow          *fyne.Container
	playButton         *widget.Button
	updateBtn          *widget.Button
	verifyBtn          *widget.Button
	signInButton       *widget.Button
	signOutButton      *widget.Button
	settingsButton     *widget.Button
	launchSetupButton  *widget.Button
	openFolderButton   *widget.Button
	loadNews           func()

	// Update view controls
	updateFiles          *updateFilePane
	activityHeading      *widget.Label
	activityRealm        *widget.Label
	activityDescription  *widget.Label
	activityNotice       *fyne.Container
	activityStats        *fyne.Container
	statCheckedNum       *canvas.Text
	statMissingNum       *canvas.Text
	statIssuesNum        *canvas.Text
	progressText         *widget.Label
	progress             *widget.ProgressBar
	cancelUpdateBtn      *widget.Button
	activityProgress     *fyne.Container
	technicalButton      *widget.Button
	technicalAction      *fyne.Container
	updateActivityButton *widget.Button
	verifyActivityButton *widget.Button

	// Setup view controls
	browse              *widget.Button
	browseExecutable    *widget.Button
	searchFolders       *widget.Button
	copyPTR             *widget.Button
	copyPTRHint         *widget.Label
	copyPTRHintRow      *fyne.Container
	targetButton        *widget.Button
	copyPreset          *widget.Button
	testLaunch          *widget.Button
	setupBack           *widget.Button
	setupNext           *widget.Button
	firstRunChoices     *fyne.Container
	managerInstall      *fyne.Container
	setupPanel          *fyne.Container
	setupView           *fyne.Container
	setupScroll         *container.Scroll
	gameExecutableInfo  *widget.Label
	managerInfo         *widget.Label
	managerHint         *widget.Label
	reviewTitle         *widget.Label
	reviewNext          *widget.Label
	setupSummaryFolder  *widget.Label
	setupSummaryProfile *widget.Label
	setupSummaryManager *widget.Label
	preset              *widget.Entry
	advanced            *widget.Accordion
	managerButtons      map[string]*widget.Button
	managerDots         map[string]*canvas.Circle
	stepHeaders         []*widget.Label
	stepCircles         []*canvas.Circle
	stepHalos           []*canvas.Circle
	stepNumbers         []*canvas.Text
	stepRails           []*canvas.Rectangle
	setupScreens        map[int]fyne.CanvasObject

	// Add-ons view controls
	addonStatus         *widget.Label
	addonProgress       *widget.ProgressBar
	addonNotice         *widget.Label
	addonConflictLabel  *widget.Label
	addonConflictBtn    *widget.Button
	addonConflictBar    *fyne.Container
	addonEmptyLabel     *widget.Label
	addonCategoryBtns   map[string]*widget.Button
	addonListWidget     *widget.List
	addonEmpty          *fyne.Container
	addonActive         *fyne.Container
	addonListHost       *fyne.Container
	loadCatalog         *widget.Button
	addAddonBtn         *widget.Button
	addonCharSelect     *widget.Select
	addonCopyCharBtn    *widget.Button
	addonCharControls   *fyne.Container
	updateAllAddonsBtn  *widget.Button
	enableAddonsBtn      *widget.Button
	disableAddonsBtn     *widget.Button
	installAddon         *widget.Button
	removeAddon          *widget.Button
	addonSelectionBar    *fyne.Container
}

var githubAddonClientOverride *launcher.GitHubAddonClient

func resolveGitHubAddonClient(api launcher.API) *launcher.GitHubAddonClient {
	if githubAddonClientOverride != nil {
		return githubAddonClientOverride
	}
	if _, ok := api.(*launcher.HTTPAPI); ok {
		return launcher.NewDefaultGitHubAddonClient()
	}
	return nil
}

func renderWindow(w fyne.Window, api launcher.API, launcherPath string, prefsStore *launcher.PreferencesStore, prefs launcher.Preferences, statusTicks <-chan time.Time, fetchNews func(context.Context) ([]launcher.NewsArticle, error), reload func(launcher.Preferences, string), notice string) func() {
	ctx, cancel := context.WithCancel(context.Background())
	tr := launcherText(prefs.LauncherLanguage)
	u := &launcherUI{
		w:               w,
		api:             api,
		launcherPath:    launcherPath,
		prefsStore:      prefsStore,
		fetchNews:       fetchNews,
		reload:          reload,
		runningLanguage: prefs.LauncherLanguage,
		tr:              tr,
		windowCtx:       ctx,
		cancelWindow:    cancel,
		prefs:             prefs,
		inForeground:      true,
		addonCategory:     addonCategoryAll,
		addonCache:        make(map[string]addonSnapshot),
		addonSelected:     make(map[string]bool),
		addonEnableStates: make(map[string]launcher.AddonEnableState),
		addonCategoryBtns: make(map[string]*widget.Button),
		githubAddons:      resolveGitHubAddonClient(api),
		detectedManager:   tr("Detecting installed game managers…"),
		installedManagers: make(map[string]bool),
		setupStep:         1,
		managerNames: map[string]string{
			"":                tr("Start the game myself"),
			"steam":           "Steam",
			"lutris":          "Lutris",
			"bottles-native":  tr("Bottles (native)"),
			"bottles-flatpak": "Bottles (Flatpak)",
		},
		managerChoices: []string{"steam", "lutris", "bottles-native", "bottles-flatpak", ""},
		managerButtons: make(map[string]*widget.Button),
		managerDots:    make(map[string]*canvas.Circle),
		navIndicators:  make(map[string]*canvas.Rectangle),
	}
	w.SetOnClosed(u.cancelWindow)

	u.initSharedControls(notice)
	newsView, newsPreview, loadNews := newNewsView(u.windowCtx, u.tr, u.fetchNews, func() { u.switchScreen("news") }, func() {
		if u.homeScroll != nil {
			u.homeScroll.Refresh()
		}
	})
	u.loadNews = loadNews

	addonScreen := u.buildAddonsView()
	setupView := u.buildSetupView()
	updateView := u.buildUpdateView()
	homeScroll := u.buildHomeView(newsPreview)

	const screenInset = 22
	screenPadding := layout.NewCustomPaddedLayout(18, 18, screenInset, screenInset)
	homeView := container.New(screenPadding, homeScroll)
	updateScreen := container.New(screenPadding, updateView)
	setupScreen := container.New(screenPadding, setupView)
	addonsScreen := container.New(screenPadding, addonScreen)
	newsScreen := container.New(screenPadding, uiCard(newsView))

	u.dimWallpaper = canvas.NewRectangle(color.NRGBA{R: 7, G: 14, B: 23, A: 192})
	u.dimWallpaper.Hide()
	u.screenStack = container.NewStack(homeView)
	u.screenViews = map[string]fyne.CanvasObject{
		"home":   homeView,
		"update": updateScreen,
		"setup":  setupScreen,
		"addons": addonsScreen,
		"news":   newsScreen,
	}

	topbar := u.buildTopBar(screenInset)
	u.buildBanners(screenInset)
	background := container.NewStack(canvas.NewRectangle(hexColor(colorBG)), launcherBackdrop(), u.dimWallpaper)
	u.content = container.NewBorder(
		container.New(layout.NewCustomPaddedVBoxLayout(0), topbar, u.consolidateBanner, u.releaseBanner, u.copyBanner),
		nil, nil, nil, background, u.screenStack,
	)
	w.SetContent(u.content)

	if a := fyne.CurrentApp(); a != nil && a.Lifecycle() != nil {
		lifecycle := a.Lifecycle()
		lifecycle.SetOnExitedForeground(func() {
			u.mu.Lock()
			u.inForeground = false
			u.mu.Unlock()
		})
		lifecycle.SetOnEnteredForeground(func() {
			u.mu.Lock()
			u.inForeground = true
			pending := u.statusRefreshPending
			u.statusRefreshPending = false
			u.mu.Unlock()
			if pending {
				u.post(func() { u.checkServerStatus(false) })
			}
		})
	}
	u.refreshSetup()
	u.switchScreen("home")
	u.checkLiveConsolidation(true, true)
	u.startBackgroundWorkers(statusTicks)

	if notice == "" && setupFolderMissing(u.selectedRoot()) {
		u.switchScreen("setup")
	}

	return func() {
		if a := fyne.CurrentApp(); a != nil && a.Lifecycle() != nil {
			a.Lifecycle().SetOnEnteredForeground(nil)
			a.Lifecycle().SetOnExitedForeground(nil)
		}
		u.cancelWindow()
		u.copyProgress.Stop()
		u.copyWork.Wait()
	}
}

func (u *launcherUI) initSharedControls(notice string) {
	u.setupNotice = widget.NewLabel("")
	u.setupNotice.Wrapping = fyne.TextWrapWord

	u.root = widget.NewEntry()
	u.root.SetText(u.prefs.RootForProfile(u.prefs.GameSlug))
	u.root.SetPlaceHolder(u.tr("Select a separate %s game folder", u.profileShortName(u.prefs.GameSlug)))

	u.game = widget.NewSelect(nil, nil)
	u.syncProfileControls()

	statusMessage := u.tr("Choose a separate %s folder in Setup", u.profileShortName(u.prefs.GameSlug))
	if strings.TrimSpace(u.prefs.RootForProfile(u.prefs.GameSlug)) != "" {
		statusMessage = u.tr("Client folder selected · ready to update or verify")
	}
	if notice != "" {
		statusMessage = u.tr(notice)
	}
	u.status = widget.NewLabel(statusMessage)
	u.status.Wrapping = fyne.TextWrapWord
	u.status.Importance = widget.LowImportance
	u.statusRow = flushText(u.status)

	u.serverStatus = widget.NewLabel(u.tr("Checking server status…"))
	u.serverStatus.Truncation = fyne.TextTruncateEllipsis
	u.serverStatusDot = canvas.NewCircle(hexColor(colorAmber))
	u.serverStatusHalo = canvas.NewCircle(statusHaloColor(hexColor(colorAmber)))
	u.serverStatusRule = canvas.NewRectangle(color.NRGBA{R: 48, G: 74, B: 99, A: 170})
	u.serverStatusTap = newStatusTapTarget(u.showServerStatusDialog)

	u.root.OnChanged = u.onRootChanged
	u.game.OnChanged = u.onGameChanged
}

func statusHaloColor(tint color.Color) color.Color {
	r, g, b, _ := tint.RGBA()
	return color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 58}
}

func (u *launcherUI) buildTopBar(screenInset float32) fyne.CanvasObject {
	const underlineHeight = 3
	navItem := func(name, label string) fyne.CanvasObject {
		button := widget.NewButton(u.tr(label), func() { u.switchScreen(name) })
		button.Importance = widget.LowImportance
		indicator := canvas.NewRectangle(color.Transparent)
		indicator.SetMinSize(fyne.NewSize(0, underlineHeight))
		u.navIndicators[name] = indicator
		return container.NewVBox(button, indicator)
	}

	brandLogo := canvas.NewImageFromResource(launcherIcon)
	brandLogo.FillMode = canvas.ImageFillContain
	brandLogo.SetMinSize(fyne.NewSquareSize(56))
	logoFrame := canvas.NewRectangle(hexColor(colorCard))
	logoFrame.StrokeColor = color.NRGBA{R: 145, G: 220, B: 255, A: 85}
	logoFrame.StrokeWidth = 1
	logoFrame.CornerRadius = 8
	brandTile := container.NewStack(logoFrame, container.New(layout.NewCustomPaddedLayout(2, 2, 2, 2), brandLogo))
	brandSubtitle := widget.NewLabel(u.tr("Linux · %s", launcher.BuildVersion()))
	brandSubtitle.Importance = widget.LowImportance
	brandSubtitle.Truncation = fyne.TextTruncateEllipsis
	subtitle := container.New(layout.NewCustomPaddedLayout(-theme.InnerPadding(), -theme.InnerPadding(), -theme.InnerPadding(), -theme.InnerPadding()), brandSubtitle)
	brand := container.NewBorder(nil, nil, container.NewCenter(brandTile), nil, container.NewVBox(
		layout.NewSpacer(), headingText("Ebonhold", 18), subtitle, layout.NewSpacer(),
	))
	captionWidth := fyne.MeasureText(brandSubtitle.Text, theme.TextSize(), brandSubtitle.TextStyle).Width
	brandWidth := brandTile.MinSize().Width + theme.Padding() + min(float32(130), float32(math.Ceil(float64(captionWidth))))
	navigation := container.New(layout.NewCustomPaddedHBoxLayout(theme.Padding()/2),
		navItem("home", "Home"),
		navItem("update", "Update"),
		navItem("setup", "Setup"),
		navItem("addons", "Add-ons"),
		navItem("news", "News"),
	)
	// Balance the underline and its gap so the tab labels share the header's centerline.
	nav := container.New(layout.NewCustomPaddedLayout(underlineHeight+theme.Padding(), 0, 0, 0), navigation)
	u.header = container.New(headerLayout{status: u.serverStatus, brandWidth: brandWidth}, brand, nav, u.serverStatusRule, u.serverStatusHalo, u.serverStatusDot, u.serverStatus, u.serverStatusTap)
	bar := container.New(layout.NewCustomPaddedLayout(8, 8, screenInset, screenInset), u.header)
	rule := canvas.NewRectangle(hexColor(colorBorder))
	rule.SetMinSize(fyne.NewSize(1, 1))
	return container.NewStack(canvas.NewRectangle(hexColor(colorRail)), container.NewBorder(nil, rule, nil, nil, bar))
}

func (u *launcherUI) buildBanners(screenInset float32) {
	u.copyActivity = wrappedLabel("")
	u.copyActivity.TextStyle.Bold = true
	u.copyProgress = widget.NewProgressBarInfinite()
	meter := container.NewGridWrap(fyne.NewSize(152, u.copyProgress.MinSize().Height), u.copyProgress)
	u.copyProgress.Stop()
	u.cancelCopyBtn = widget.NewButton(u.tr("Cancel"), func() {
		u.mu.Lock()
		cancel := u.copyCancel
		u.mu.Unlock()
		if cancel != nil {
			u.cancelCopyBtn.Disable()
			u.copyActivity.SetText(u.tr("Canceling…"))
			cancel()
		}
	})
	u.cancelCopyBtn.Importance = widget.LowImportance
	u.copyBanner = container.NewStack(
		canvas.NewRectangle(hexColor(colorRail)),
		container.New(layout.NewCustomPaddedLayout(2, 6, screenInset, screenInset),
			container.NewBorder(nil, nil, nil, container.NewHBox(meter, u.cancelCopyBtn), u.copyActivity)),
	)
	u.copyBanner.Hide()

	u.releaseLabel = widget.NewLabel("")
	u.releaseLabel.Importance = widget.LowImportance
	u.releaseLink = widget.NewHyperlink(u.tr("Download"), nil)
	openUpdate := widget.NewButton(u.tr("Update…"), func() {
		if u.availableRelease != nil {
			u.showLauncherUpdateDialog(*u.availableRelease)
		}
	})
	openUpdate.Importance = widget.HighImportance
	dismiss := widget.NewButton(u.tr("Dismiss"), func() {
		u.releaseBanner.Hide()
		if u.content != nil {
			u.content.Refresh()
		}
	})
	dismiss.Importance = widget.LowImportance
	releaseRule := canvas.NewRectangle(hexColor(colorBorder))
	releaseRule.SetMinSize(fyne.NewSize(1, 1))
	u.releaseBanner = container.NewStack(
		canvas.NewRectangle(hexColor(colorCard)),
		container.NewBorder(nil, releaseRule, nil, nil,
			container.New(layout.NewCustomPaddedLayout(4, 4, screenInset, screenInset),
				container.NewBorder(nil, nil, u.releaseLabel, container.NewHBox(openUpdate, container.NewCenter(u.releaseLink), dismiss)))),
	)
	u.releaseBanner.Hide()

	u.consolidateLabel = widget.NewLabel(u.tr("Multiple live game copies found. Choose which one to keep to free disk space."))
	u.consolidateLabel.Importance = widget.WarningImportance
	u.consolidateLabel.Truncation = fyne.TextTruncateEllipsis
	openConsolidate := widget.NewButton(u.tr("Choose copy…"), func() {
		u.mu.Lock()
		prefs := u.prefs
		u.mu.Unlock()
		plan := launcher.PlanLiveConsolidation(prefs)
		if plan.NeedsPrompt {
			u.showConsolidateClientsDialog(plan, prefs.GameSlug)
		} else {
			u.checkLiveConsolidation(false, false)
		}
	})
	openConsolidate.Importance = widget.HighImportance
	consolidateRule := canvas.NewRectangle(hexColor(colorBorder))
	consolidateRule.SetMinSize(fyne.NewSize(1, 1))
	u.consolidateBanner = container.NewStack(
		canvas.NewRectangle(hexColor(colorCard)),
		container.NewBorder(nil, consolidateRule, nil, nil,
			container.New(layout.NewCustomPaddedLayout(4, 4, screenInset, screenInset),
				container.NewBorder(nil, nil, nil, openConsolidate, u.consolidateLabel))),
	)
	u.consolidateBanner.Hide()
}

func (u *launcherUI) startBackgroundWorkers(statusTicks <-chan time.Time) {
	go func() {
		for {
			select {
			case <-u.windowCtx.Done():
				return
			case <-statusTicks:
				u.mu.Lock()
				visible := u.inForeground
				if !visible {
					u.statusRefreshPending = true
				}
				u.mu.Unlock()
				if visible {
					u.post(func() { u.checkServerStatus(false) })
				}
			}
		}
	}()
	go func() {
		managers := launcher.DetectManagers(u.windowCtx)
		if u.windowCtx.Err() != nil {
			return
		}
		var names []string
		detected := make(map[string]bool)
		for _, manager := range managers {
			if manager.Installed {
				names = append(names, manager.Name)
				switch manager.Name {
				case "Steam":
					detected["steam"] = true
				case "Lutris":
					detected["lutris"] = true
				case "Bottles":
					detected["bottles-native"] = true
					detected["bottles-flatpak"] = true
				}
			}
		}
		u.post(func() {
			u.installedManagers = detected
			if len(names) == 0 {
				u.detectedManager = u.tr("No launch apps detected.")
				u.managerInstall.Show()
			} else {
				u.detectedManager = u.tr("Detected as installed: ") + strings.Join(names, ", ") + "."
			}
			u.refreshSetup()
		})
	}()
	go func() {
		if checkLauncherRelease == nil {
			return
		}
		info, ok := checkLauncherRelease(u.windowCtx, launcher.BuildVersion(), nativeWayland)
		if !ok || u.windowCtx.Err() != nil {
			return
		}
		u.post(func() {
			u.availableRelease = &info
			if u.w.Canvas().Overlays().Top() == nil {
				u.showLauncherUpdateDialog(info)
			} else {
				u.showReleaseBanner(info)
			}
		})
	}()

	var migrateRoots []string
	for _, root := range u.prefs.AllProfileRoots() {
		migrateRoots = append(migrateRoots, root)
	}
	u.migrateSavedPasswords(migrateRoots...)
	u.loadNews()
	u.refreshServerStatus()
	u.refreshAddons()
}

func (u *launcherUI) post(fn func()) {
	fyne.Do(func() {
		if u.windowCtx.Err() == nil {
			fn()
		}
	})
}

func (u *launcherUI) async(task func(context.Context)) { go task(u.windowCtx) }

func (u *launcherUI) save() bool {
	u.mu.Lock()
	err := u.prefsStore.Save(u.prefs)
	u.mu.Unlock()
	if err != nil && u.status != nil {
		u.status.SetText(u.tr("Preferences not saved: %s", err.Error()))
	}
	return err == nil
}

func (u *launcherUI) profileShortName(slug string) string {
	return u.profileDisplayLabel(slug)
}

func (u *launcherUI) profileDisplayLabel(slug string) string {
	switch slug {
	case "", launcher.DefaultGameSlug:
		return u.tr("Live")
	case launcher.PTRGameSlug:
		return u.tr("PTR")
	default:
		u.mu.Lock()
		info, ok := u.prefs.DiscoveredGameInfo(slug)
		u.mu.Unlock()
		if launcher.IsKnownUnifiedLiveSlug(slug) || (ok && strings.EqualFold(info.Name, "Fresh I")) {
			return u.tr("Fresh Realm")
		}
		if ok && info.Name != "" {
			return info.Name
		}
		return slug
	}
}

func (u *launcherUI) syncProfileControls() {
	u.mu.Lock()
	slugs := u.prefs.ProfileSlugs()
	active := u.prefs.GameSlug
	u.mu.Unlock()
	if !launcher.ValidGameSlug(active) {
		active = launcher.DefaultGameSlug
	}
	labels := make([]string, 0, len(slugs))
	labelToSlug := make(map[string]string, len(slugs))
	slugToLabel := make(map[string]string, len(slugs))
	for _, slug := range slugs {
		label := u.profileDisplayLabel(slug)
		if _, dup := labelToSlug[label]; dup {
			label = fmt.Sprintf("%s (%s)", label, slug)
		}
		labels = append(labels, label)
		labelToSlug[label] = slug
		slugToLabel[slug] = label
	}
	u.profileSlugs = slugs
	u.profileChoiceLabels = labels
	u.labelToSlug = labelToSlug
	u.slugToLabel = slugToLabel

	if u.game != nil {
		u.syncingGameSelect = true
		u.game.SetOptions(labels)
		if selected := slugToLabel[active]; selected != "" {
			u.game.SetSelected(selected)
		} else if len(labels) > 0 {
			u.game.SetSelected(labels[0])
		}
		u.syncingGameSelect = false
	}
	u.rebuildHomeProfileButtons()
	if u.profileHint != nil {
		u.profileHint.SetText(u.profileHintText(active))
	}
	if u.activityRealm != nil && u.game != nil {
		u.activityRealm.SetText(u.game.Selected)
	}
	if u.setupSummaryProfile != nil && u.game != nil {
		u.setupSummaryProfile.SetText(u.game.Selected)
	}
}

func (u *launcherUI) applyDiscoveredGames(games []launcher.Game) int {
	if len(games) == 0 {
		return 0
	}
	u.mu.Lock()
	before := make(map[string]bool)
	for _, slug := range u.prefs.ProfileSlugs() {
		before[slug] = true
	}
	changed := u.prefs.SetDiscoveredGames(games)
	after := u.prefs.ProfileSlugs()
	u.mu.Unlock()
	added := 0
	for _, slug := range after {
		if !before[slug] {
			added++
		}
	}
	if changed {
		u.save()
		u.syncProfileControls()
		if u.lastRealmStatus != nil {
			u.renderHeaderServerStatus()
		}
		if u.statusDialogRefresh != nil {
			u.statusDialogRefresh()
		}
		u.checkLiveConsolidation(false, true)
	}
	return added
}

func (u *launcherUI) selectedRoot() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.prefs.RootForProfile(u.prefs.GameSlug)
}

func (u *launcherUI) selectedGame() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.prefs.GameSlug
}

func (u *launcherUI) launchTarget() launcher.LaunchTarget {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.prefs.LaunchTargetForProfile(u.prefs.GameSlug)
}

func (u *launcherUI) gameActionBusy() bool {
	return u.updateInProgress || u.copyInProgress || u.signingIn || u.checkingLaunch || u.discoveringGames || u.addonBusy || u.consolidating
}

func (u *launcherUI) setServerStatus(text string, tint color.Color) {
	if u.serverStatus.Text == text && u.serverStatusDot.FillColor == tint {
		return
	}
	u.serverStatus.SetText(text)
	u.serverStatusDot.FillColor = tint
	u.serverStatusDot.Refresh()
	if u.serverStatusHalo != nil {
		u.serverStatusHalo.FillColor = statusHaloColor(tint)
		u.serverStatusHalo.Refresh()
	}
	if u.header != nil {
		u.header.Refresh()
	}
}

func (u *launcherUI) setCopyActivity(message string, cancel context.CancelFunc) {
	u.mu.Lock()
	u.copyCancel = cancel
	u.mu.Unlock()
	u.copyInProgress = message != ""
	if u.copyInProgress {
		u.setupNotice.SetText("")
		u.copyActivity.SetText(u.tr(message))
		setEnabled(u.cancelCopyBtn, cancel != nil)
		u.copyBanner.Show()
		u.copyProgress.Start()
	} else {
		u.copyProgress.Stop()
		u.copyBanner.Hide()
	}
	if u.content != nil {
		u.content.Refresh()
	}
	u.refreshSetup()
}

func (u *launcherUI) resetUpdate() {
	u.updateHasRun, u.updateFailed, u.updateVerify, u.updateCanceled = false, false, false, false
	u.updateResult = launcher.UpdateResult{}
	u.updateError = ""
	if u.updateFiles != nil {
		u.updateFiles.reset(u.tr("Run Update to see files that change."))
	}
}

func (u *launcherUI) clientTargetChanged() {
	u.sessionChecked = false
	u.mu.Lock()
	u.statusTarget++
	u.addonTarget++
	u.mu.Unlock()
	u.refreshSetup()
	u.refreshServerStatus()
	u.refreshAddons()
}

func (u *launcherUI) onRootChanged(s string) {
	u.mu.Lock()
	profile := u.prefs.GameSlug
	updated := u.prefs
	u.mu.Unlock()
	previousRoot := updated.RootForProfile(profile)
	if previousRoot == s {
		return
	}
	if err := updated.ValidateRootForProfile(profile, s); err != nil {
		u.root.SetText(updated.RootForProfile(profile))
		u.setupNotice.SetText(u.tr(err.Error()))
		u.status.SetText(u.tr(err.Error()))
		return
	}
	u.mu.Lock()
	u.prefs.SetRootForProfile(profile, s)
	u.mu.Unlock()
	if !u.save() {
		u.mu.Lock()
		u.prefs = updated
		u.mu.Unlock()
		u.root.SetText(previousRoot)
		return
	}
	u.setupNotice.SetText("")
	u.resetUpdate()
	if strings.TrimSpace(s) == "" {
		u.status.SetText(u.tr("Choose a separate %s folder in Setup", u.profileShortName(profile)))
	} else {
		u.status.SetText(u.tr("Client folder selected · ready to update or verify"))
	}
	if u.profileHint != nil {
		u.profileHint.SetText(u.profileHintText(profile))
	}
	u.clientTargetChanged()
}

func (u *launcherUI) onGameChanged(s string) {
	if u.syncingGameSelect {
		return
	}
	newSlug, ok := u.labelToSlug[s]
	if !ok || !launcher.ValidGameSlug(newSlug) {
		newSlug = launcher.DefaultGameSlug
	}
	u.mu.Lock()
	changed := u.prefs.GameSlug != newSlug
	u.prefs.GameSlug = newSlug
	newRoot := u.prefs.RootForProfile(newSlug)
	u.mu.Unlock()
	u.syncHomeProfileButtons()
	if changed {
		u.resetUpdate()
	}
	u.root.SetPlaceHolder(u.tr("Select a separate %s game folder", u.profileShortName(newSlug)))
	if u.root.Text != newRoot {
		u.root.SetText(newRoot)
	}
	if strings.TrimSpace(newRoot) == "" {
		u.status.SetText(u.tr("Choose a separate %s folder in Setup", u.profileShortName(newSlug)))
	} else {
		u.status.SetText(u.tr("Client folder selected · ready to update or verify"))
	}
	if u.profileHint != nil {
		u.profileHint.SetText(u.profileHintText(newSlug))
	}
	if changed && u.lastRealmStatus != nil {
		u.renderHeaderServerStatus()
	}
	u.save()
	if changed {
		u.clientTargetChanged()
	}
}

func (u *launcherUI) switchScreen(name string) {
	view, ok := u.screenViews[name]
	if !ok {
		return
	}
	if name == "addons" && !u.addonBusy {
		u.refreshAddons()
	}
	if name == "home" || name == "setup" {
		if name == "setup" && u.setupStep != 1 && u.selectedGame() != launcher.DefaultGameSlug && setupFolderMissing(u.selectedRoot()) {
			u.setSetupStep(1)
		} else {
			u.refreshSetup()
		}
	}
	if name == "home" {
		u.dimWallpaper.Hide()
		u.profileHint.SetText(u.profileHintText(u.selectedGame()))
		u.homeScroll.ScrollToTop()
	} else {
		u.dimWallpaper.Show()
	}
	u.screenStack.Objects = []fyne.CanvasObject{view}
	u.screenStack.Refresh()
	for key, indicator := range u.navIndicators {
		indicator.FillColor = color.Transparent
		if key == name {
			indicator.FillColor = hexColor(colorBlue)
		}
		indicator.Refresh()
	}
}

func (u *launcherUI) candidateCredentialRoots(primaryRoot string) []string {
	u.mu.Lock()
	prefs := u.prefs
	u.mu.Unlock()
	var roots []string
	seen := make(map[string]bool)
	add := func(r string) {
		trimmed := strings.TrimSpace(r)
		if trimmed == "" {
			return
		}
		if abs, err := filepath.Abs(trimmed); err == nil {
			trimmed = abs
		}
		if seen[trimmed] {
			return
		}
		seen[trimmed] = true
		roots = append(roots, trimmed)
	}
	add(primaryRoot)
	for _, slug := range prefs.ProfileSlugs() {
		add(prefs.RootForProfile(slug))
	}
	return roots
}

func (u *launcherUI) savedLoginFor(primaryRoot string) (launcher.LoginCredentials, bool) {
	for _, root := range u.candidateCredentialRoots(primaryRoot) {
		if saved, err := (&launcher.CredentialStore{Root: root}).SavedLogin(); err == nil && saved.Username != "" && saved.Password != "" {
			return saved, true
		}
	}
	return launcher.LoginCredentials{}, false
}

func (u *launcherUI) hasSavedLoginFor(primaryRoot string) bool {
	for _, root := range u.candidateCredentialRoots(primaryRoot) {
		if (&launcher.CredentialStore{Root: root}).HasSavedLogin() {
			return true
		}
	}
	return false
}

func (u *launcherUI) newAuthenticator(profile, root string, readOnly bool) *launcher.Authenticator {
	u.mu.Lock()
	target := u.prefs.LaunchTargetForProfile(profile)
	settings := u.prefs.GameSettingsForProfile(profile)
	u.mu.Unlock()
	allowAutoLogin := strings.HasPrefix(target.Manager, "bottles-")
	var onSignIn func(remembered, autoLogin bool)
	if !readOnly {
		onSignIn = func(remembered, autoLogin bool) {
			u.mu.Lock()
			current := u.prefs.GameSettingsForProfile(profile)
			next := current.AutoLogin
			if allowAutoLogin {
				next = remembered && autoLogin
			} else if !remembered {
				next = false
			}
			if next == current.AutoLogin {
				u.mu.Unlock()
				return
			}
			current.AutoLogin = next
			u.prefs.SetGameSettingsForProfile(profile, current)
			err := u.prefsStore.Save(u.prefs)
			u.mu.Unlock()
			if err != nil {
				u.post(func() {
					if u.status != nil {
						u.status.SetText(u.tr("Preferences not saved: %s", err.Error()))
					}
				})
			}
		}
	}
	return &launcher.Authenticator{
		API:   u.api,
		Store: &launcher.CredentialStore{Root: root},
		Prompt: loginPrompt{
			win:              u.w,
			tr:               u.tr,
			allowAutoLogin:   allowAutoLogin,
			initialAutoLogin: settings.AutoLogin,
		},
		ReadOnly: readOnly,
		OnSignIn: onSignIn,
	}
}

func (u *launcherUI) showDetails(title, details string) {
	details = u.tr("Launcher version: %s", launcher.BuildVersion()) + "\n\n" + details
	entry := widget.NewMultiLineEntry()
	entry.Wrapping = fyne.TextWrapBreak
	entry.Scroll = fyne.ScrollVerticalOnly
	entry.TextStyle.Monospace = true
	entry.SetText(details)
	entry.Disable()
	copyBtn := widget.NewButton(u.tr("Copy details"), func() { u.w.Clipboard().SetContent(details) })
	d := dialog.NewCustom(u.tr(title), u.tr("Close"), container.NewBorder(nil, copyBtn, nil, nil, entry), u.w)
	size := u.w.Canvas().Size()
	d.Resize(fyne.NewSize(min(680, size.Width-32), min(420, size.Height-32)))
	d.Show()
}

func (u *launcherUI) showAuthWarning(auth *launcher.Authenticator) {
	if auth.Warning == "" {
		return
	}
	warning := auth.Warning
	auth.Warning = ""
	u.post(func() { u.showDetails(u.tr("Sign-in warning"), u.tr(warning)) })
}

func authDetails(details string, auth *launcher.Authenticator) string {
	if auth.Warning != "" {
		return details + "\n\n" + auth.Warning
	}
	return details
}

func (u *launcherUI) showErr(title string, e error) {
	if e == nil {
		return
	}
	u.post(func() { u.status.SetText(u.tr(title)); u.showDetails(title, u.tr(e.Error())) })
}

func (u *launcherUI) clientRoot() (string, error) {
	u.mu.Lock()
	current := u.prefs
	u.mu.Unlock()
	if err := current.ValidateRoots(); err != nil {
		return "", err
	}
	root := current.RootForProfile(current.GameSlug)
	if strings.TrimSpace(root) == "" {
		return "", errors.New(u.tr("Choose a separate %s folder in Setup", u.profileShortName(current.GameSlug)))
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", errors.New("could not resolve the selected game folder")
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("client folder must be an existing, non-symlink directory")
	}
	return absolute, nil
}

func selectedGameExecutable(root string) (string, error) {
	data, err := os.Lstat(filepath.Join(root, "Data"))
	if err != nil || !data.IsDir() || data.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("selected folder must contain a real Data/ directory")
	}
	path := filepath.Join(root, "Wow.exe")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("selected folder must contain a regular, non-symlink Wow.exe")
	}
	return path, nil
}

func (u *launcherUI) gameRoot() (string, error) {
	rootPath, err := u.clientRoot()
	if err == nil {
		_, err = selectedGameExecutable(rootPath)
	}
	return rootPath, err
}

func (u *launcherUI) refreshServerStatus() {
	u.checkServerStatus(true)
}

func (u *launcherUI) checkServerStatus(showChecking bool) {
	rootPath, err := u.clientRoot()
	if err != nil {
		u.lastRealmStatus = nil
		u.lastServerStatus = nil
		u.setServerStatus(u.tr("Server status unknown"), hexColor(colorAmber))
		if u.statusDialogRefresh != nil {
			u.statusDialogRefresh()
		}
		return
	}
	u.mu.Lock()
	if u.statusInFlight {
		u.mu.Unlock()
		return
	}
	u.statusInFlight = true
	target := u.statusTarget
	profile := u.prefs.GameSlug
	u.mu.Unlock()
	if u.lastRealmStatus == nil && (showChecking || !u.sessionChecked) {
		u.setServerStatus(u.tr("Checking server status…"), hexColor(colorAmber))
	}
	go func() {
		realm, server, authenticated, err := queryRealmOrServerStatus(u.windowCtx, u.api, rootPath)
		if u.windowCtx.Err() != nil {
			return
		}
		u.post(func() {
			u.mu.Lock()
			currentRoot, rootErr := filepath.Abs(u.prefs.RootForProfile(profile))
			current := u.statusTarget == target && u.prefs.GameSlug == profile && rootErr == nil && currentRoot == rootPath
			u.statusInFlight = false
			u.mu.Unlock()
			if current {
				needed := !authenticated
				changed := !u.sessionChecked || u.signInNeeded != needed
				u.sessionChecked, u.signInNeeded = true, needed
				if changed {
					u.refreshUpdateUI()
				}
				switch {
				case err != nil && !authenticated:
					u.lastRealmStatus = nil
					u.lastServerStatus = nil
					u.setServerStatus(u.tr("Server · sign in"), hexColor(colorAmber))
				case err != nil:
					u.lastRealmStatus = nil
					u.lastServerStatus = nil
					u.setServerStatus(u.tr("Server status unavailable"), hexColor(colorAmber))
				case realm != nil:
					rs := *realm
					u.lastRealmStatus = &rs
					u.lastServerStatus = nil
					u.renderHeaderServerStatus()
				default:
					ss := server
					u.lastRealmStatus = nil
					u.lastServerStatus = &ss
					u.renderHeaderServerStatus()
				}
				if u.statusDialogRefresh != nil {
					u.statusDialogRefresh()
				}
			} else {
				u.refreshServerStatus()
			}
		})
	}()
}

func (u *launcherUI) refreshAfterSignIn() {
	u.mu.Lock()
	u.statusTarget++
	u.mu.Unlock()
	u.refreshServerStatus()
	u.refreshAddons()
}

func (u *launcherUI) migrateSavedPasswords(roots ...string) {
	u.async(func(ctx context.Context) {
		var failures []string
		for _, root := range roots {
			if ctx.Err() != nil {
				return
			}
			if root == "" {
				continue
			}
			if err := (&launcher.CredentialStore{Root: root}).RemoveLegacyPassword(); err != nil {
				failures = append(failures, root+": "+err.Error())
			}
		}
		if len(failures) != 0 {
			u.post(func() {
				u.showDetails(u.tr("Saved password check incomplete"), strings.Join(failures, "\n"))
			})
		}
	})
}

func (u *launcherUI) cvarsFor(profile, folder string) func(string) (bool, error) {
	return func(input string) (bool, error) {
		if u.gameActionBusy() || u.selectedGame() != profile || u.selectedRoot() != folder {
			return false, errors.New(u.tr("Wait for the current operation to finish, then reopen Game CVars for the selected folder."))
		}
		rootPath, err := u.gameRoot()
		if err != nil {
			return false, err
		}
		return launcher.ApplyGameCVars(rootPath, input)
	}
}

func (u *launcherUI) showLaunchHelp(manager string, issue launchIssue, output string) {
	var openCVars func()
	if _, err := u.gameRoot(); err == nil && !u.gameActionBusy() {
		profileName := u.game.Selected
		apply := u.cvarsFor(u.selectedGame(), u.selectedRoot())
		openCVars = func() { showGameCVars(u.w, u.tr, profileName, apply) }
	}
	showTroubleshoot(u.w, u.tr, u.managerNames[manager], issue, output, openCVars)
}

func (u *launcherUI) newTroubleshootButton() *widget.Button {
	button := widget.NewButton(u.tr("Troubleshoot"), func() { u.showLaunchHelp(u.launchTarget().Manager, "", "") })
	button.Importance = widget.LowImportance
	return button
}

func (u *launcherUI) launchFailed(manager string, issue launchIssue, output string, report func(string)) {
	report(u.tr("Could not launch game"))
	u.showLaunchHelp(manager, issue, output)
}

func scrubLaunchSecrets(text string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text
}

func (u *launcherUI) startGame(command *exec.Cmd, rootPath, profile, manager string, secrets []string, report func(string)) {
	attempt := u.launchAttempt
	fail := func(err error) {
		u.launchFailed(manager, classifyLaunchIssue(manager, err, ""), scrubLaunchSecrets(err.Error(), secrets), report)
	}
	// The manager can outlive this window. A file keeps its output open without a reader in the launcher.
	log, err := os.CreateTemp("", "ebonhold-launch-*")
	if err != nil {
		fail(err)
		return
	}
	if err := os.Remove(log.Name()); err != nil {
		log.Close()
		fail(err)
		return
	}
	command.Stdout, command.Stderr = log, log
	if err := command.Start(); err != nil {
		log.Close()
		fail(err)
		return
	}
	report(u.tr("Launch requested from %s.", u.managerNames[manager]))
	go func() {
		defer log.Close()
		waitErr := command.Wait()
		if u.windowCtx.Err() != nil {
			return
		}
		var output string
		const maxLaunchDetails = 16 << 10
		if info, err := log.Stat(); err == nil && info.Size() > 0 {
			size := min(info.Size(), maxLaunchDetails)
			buf := make([]byte, size)
			n, _ := log.ReadAt(buf, info.Size()-size)
			output = strings.TrimSpace(string(buf[:n]))
		}
		output = terminalEscape.ReplaceAllString(output, "")
		output = scrubLaunchSecrets(output, secrets)
		issue := classifyLaunchIssue(manager, waitErr, output)
		if issue == "" {
			return
		}
		if waitErr != nil {
			output = strings.TrimSpace(scrubLaunchSecrets(waitErr.Error(), secrets) + "\n\n" + output)
		}
		u.post(func() {
			currentRoot, _ := u.clientRoot()
			if attempt == u.launchAttempt && u.selectedGame() == profile && currentRoot == rootPath {
				u.launchFailed(manager, issue, output, report)
			}
		})
	}()
}

func (u *launcherUI) launchGame(testOnly bool) {
	if u.gameActionBusy() {
		return
	}
	rootPath, err := u.gameRoot()
	if err != nil {
		u.showErr(u.tr("Choose a client folder"), err)
		return
	}
	u.mu.Lock()
	profile := u.prefs.GameSlug
	target, settings := u.prefs.LaunchTargetForProfile(profile), u.prefs.GameSettingsForProfile(profile)
	err = u.prefs.ValidateLaunchTargetForProfile(profile, target)
	u.mu.Unlock()
	if err != nil {
		u.showErr(u.tr("Could not launch game"), err)
		return
	}
	if launcher.ProfileNeedsInstall(rootPath, profile) {
		msg := u.tr("Update this copy before playing.")
		if profile == launcher.PTRGameSlug {
			msg = u.tr("Update this PTR copy before playing.")
		}
		u.showErr(u.tr("Could not launch game"), errors.New(msg))
		return
	}
	u.launchAttempt++
	report := func(text string) {
		u.status.SetText(text)
		if testOnly {
			u.setupNotice.SetText(text)
		}
	}
	// Closing the launcher must not stop the game.
	buildCommand := func() (*exec.Cmd, []string, error) {
		var args []string
		var secrets []string
		if strings.HasPrefix(target.Manager, "bottles-") {
			u.mu.Lock()
			info, _ := u.prefs.DiscoveredGameInfo(profile)
			currentSettings := u.prefs.GameSettingsForProfile(profile)
			u.mu.Unlock()
			var login launcher.LoginCredentials
			if currentSettings.AutoLogin {
				if saved, ok := u.savedLoginFor(rootPath); ok {
					login = saved
					if login.Password != "" {
						secrets = append(secrets, login.Password)
					}
				}
			}
			args = launcher.BottlesLaunchArguments(currentSettings, info, login)
		}
		cmd, err := target.Command(context.Background(), rootPath, args...)
		return cmd, secrets, err
	}
	command, secrets, err := buildCommand()
	if err != nil {
		u.launchFailed(target.Manager, classifyLaunchIssue(target.Manager, err, ""), scrubLaunchSecrets(err.Error(), secrets), report)
		return
	}
	requestLaunch := func() {
		if settings.ShouldUpdateBeforePlay() && !testOnly && (&launcher.CredentialStore{Root: rootPath}).HasSavedSignIn() {
			u.runUpdate(rootPath, profile, settings, false, func() {
				if _, err := selectedGameExecutable(rootPath); err != nil {
					u.showErr(u.tr("Could not launch game"), err)
					return
				}
				cmd, freshSecrets, err := buildCommand()
				if err != nil {
					u.launchFailed(target.Manager, classifyLaunchIssue(target.Manager, err, ""), scrubLaunchSecrets(err.Error(), freshSecrets), report)
					return
				}
				u.startGame(cmd, rootPath, profile, target.Manager, freshSecrets, report)
			})
			return
		}
		u.startGame(command, rootPath, profile, target.Manager, secrets, report)
	}
	if target.Manager != "bottles-flatpak" {
		requestLaunch()
		return
	}
	u.checkingLaunch = true
	report(u.tr("Checking whether Bottles can read Wow.exe…"))
	u.refreshSetup()
	u.async(func(ctx context.Context) {
		issue := checkFlatpakLaunch(ctx, target.Manager, filepath.Join(rootPath, "Wow.exe"))
		u.post(func() {
			u.checkingLaunch = false
			u.refreshSetup()
			currentRoot, _ := u.clientRoot()
			if u.gameActionBusy() || currentRoot != rootPath || u.selectedGame() != profile || u.launchTarget() != target {
				return
			}
			if issue != "" {
				u.launchFailed(target.Manager, issue, "", report)
				return
			}
			requestLaunch()
		})
	})
}

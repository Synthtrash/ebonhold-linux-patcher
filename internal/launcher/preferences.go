package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

type ProfileConfig struct {
	Root     string       `json:"root,omitempty"`
	Launch   LaunchTarget `json:"launch,omitzero"`
	Settings GameSettings `json:"settings,omitzero"`
}

type DiscoveredGame struct {
	Slug           string `json:"slug"`
	Name           string `json:"name,omitempty"`
	Realmlist      string `json:"realmlist,omitempty"`
	RealmName      string `json:"realm_name,omitempty"`
	FileSourceSlug string `json:"file_source_slug,omitempty"`
	OpensAt        string `json:"opens_at,omitempty"`
}

type Preferences struct {
	ProductionRoot     string                   `json:"production_root,omitempty"`
	PTRRoot            string                   `json:"ptr_root,omitempty"`
	GameSlug           string                   `json:"game_slug"`
	ProductionLaunch   LaunchTarget             `json:"production_launch,omitzero"`
	PTRLaunch          LaunchTarget             `json:"ptr_launch,omitzero"`
	ProductionSettings GameSettings             `json:"production_settings,omitzero"`
	PTRSettings        GameSettings             `json:"ptr_settings,omitzero"`
	ExtraProfiles      map[string]ProfileConfig `json:"extra_profiles,omitempty"`
	DiscoveredGames    []DiscoveredGame         `json:"discovered_games,omitempty"`
	AutoLogin          bool                     `json:"auto_login,omitempty"`
	LauncherLanguage   string                   `json:"launcher_language,omitempty"`
	CustomGitHubAddons []GitHubAddonEntry       `json:"custom_github_addons,omitempty"`
}

type GameSettings struct {
	Language             string `json:"language,omitempty"`
	ManageHD             bool   `json:"manage_hd,omitempty"`
	HDCharacters         bool   `json:"hd_characters,omitempty"`
	HDCreatures          bool   `json:"hd_creatures,omitempty"`
	SkipUpdateBeforePlay bool   `json:"skip_update_before_play,omitempty"`
	AutoLogin            bool   `json:"auto_login,omitempty"`
	BottlesFlags         string `json:"bottles_flags,omitempty"`
}

// ShouldUpdateBeforePlay reports whether Play runs a fast update check before
// launching WoW (enabled by default; opt out via SkipUpdateBeforePlay).
func (s GameSettings) ShouldUpdateBeforePlay() bool {
	return !s.SkipUpdateBeforePlay
}

// BottlesArguments returns one game argument per line, preserving internal spaces.
func (s GameSettings) BottlesArguments() []string {
	var args []string
	for line := range strings.SplitSeq(s.BottlesFlags, "\n") {
		if arg := strings.TrimSpace(line); arg != "" {
			args = append(args, arg)
		}
	}
	return args
}

func (p *Preferences) UnmarshalJSON(data []byte) error {
	type current Preferences
	var stored struct {
		current
		ClientRoot string `json:"client_root"`
		Manager    string `json:"manager"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	*p = Preferences(stored.current)
	if p.ProductionLaunch.Manager == "" && stored.Manager != "unknown" {
		p.ProductionLaunch.Manager = stored.Manager
	}
	if stored.ClientRoot != "" && p.ProductionRoot == "" {
		// The legacy folder's profile is unknowable; keep it out of PTR to avoid updating a shared Production install.
		p.ProductionRoot = stored.ClientRoot
	}
	if len(p.ExtraProfiles) > 0 {
		cleaned := make(map[string]ProfileConfig, len(p.ExtraProfiles))
		for slug, cfg := range p.ExtraProfiles {
			if !isExtraProfileSlug(slug) || cfg == (ProfileConfig{}) {
				continue
			}
			cleaned[slug] = cfg
		}
		if len(cleaned) == 0 {
			p.ExtraProfiles = nil
		} else {
			p.ExtraProfiles = cleaned
		}
	}
	if len(p.DiscoveredGames) > 0 {
		p.DiscoveredGames = sanitizeDiscoveredGames(p.DiscoveredGames)
	}
	if p.SharedAutoLogin() {
		p.SetAutoLogin(true)
	}
	return nil
}

func normalizeGameSlug(gameSlug string) string {
	if gameSlug == "" {
		return DefaultGameSlug
	}
	return gameSlug
}

func isExtraProfileSlug(gameSlug string) bool {
	return gameSlug != "" && gameSlug != DefaultGameSlug && gameSlug != PTRGameSlug && ValidGameSlug(gameSlug)
}

// IsKnownUnifiedLiveSlug reports whether slug is a known live-realm alias that
// shares the single Production client files (e.g. Fresh Realm).
func IsKnownUnifiedLiveSlug(slug string) bool {
	return slug == "roguelike-fresh" || strings.HasPrefix(slug, "roguelike-fresh-")
}

// IsUnifiedLiveSlug reports whether gameSlug is a live-realm profile that
// shares Production's game files and should not maintain an extra client copy.
func (p Preferences) IsUnifiedLiveSlug(gameSlug string) bool {
	if !isExtraProfileSlug(gameSlug) {
		return false
	}
	if IsKnownUnifiedLiveSlug(gameSlug) {
		return true
	}
	if info, ok := p.DiscoveredGameInfo(gameSlug); ok && info.FileSourceSlug == DefaultGameSlug {
		return true
	}
	return false
}

func sanitizeGameLabel(text string) string {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 128 {
		return ""
	}
	if strings.ContainsFunc(text, unicode.IsControl) {
		return ""
	}
	return text
}

func sanitizeDiscoveredGames(games []DiscoveredGame) []DiscoveredGame {
	seen := make(map[string]bool, len(games))
	out := make([]DiscoveredGame, 0, len(games))
	for _, g := range games {
		if !ValidGameSlug(g.Slug) || seen[g.Slug] {
			continue
		}
		seen[g.Slug] = true
		source := g.FileSourceSlug
		if !ValidGameSlug(source) {
			source = ""
		}
		out = append(out, DiscoveredGame{
			Slug:           g.Slug,
			Name:           sanitizeGameLabel(g.Name),
			Realmlist:      sanitizeGameLabel(g.Realmlist),
			RealmName:      sanitizeGameLabel(g.RealmName),
			FileSourceSlug: source,
			OpensAt:        sanitizeGameLabel(g.OpensAt),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (p *Preferences) SetDiscoveredGames(games []Game) bool {
	raw := make([]DiscoveredGame, 0, len(games))
	for _, g := range games {
		raw = append(raw, DiscoveredGame{
			Slug:           g.Slug,
			Name:           g.DisplayName(),
			Realmlist:      g.Realmlist,
			RealmName:      g.RealmName,
			FileSourceSlug: g.FileSourceSlug,
			OpensAt:        g.OpensAt,
		})
	}
	next := sanitizeDiscoveredGames(raw)
	if slices.Equal(p.DiscoveredGames, next) {
		return false
	}
	p.DiscoveredGames = next
	return true
}

func (p Preferences) DiscoveredGameInfo(slug string) (DiscoveredGame, bool) {
	for _, g := range p.DiscoveredGames {
		if g.Slug == slug {
			return g, true
		}
	}
	return DiscoveredGame{}, false
}

// ProfileSlugs returns all standalone client profiles in display order:
// Production first, followed by any independent discovered/configured games
// (excluding live realms that share Production's client files), then PTR.
func (p Preferences) ProfileSlugs() []string {
	slugs := []string{DefaultGameSlug}
	seen := map[string]bool{
		DefaultGameSlug: true,
		PTRGameSlug:     true,
	}
	for _, g := range p.DiscoveredGames {
		if ValidGameSlug(g.Slug) && !seen[g.Slug] && !p.IsUnifiedLiveSlug(g.Slug) {
			seen[g.Slug] = true
			slugs = append(slugs, g.Slug)
		}
	}
	var extras []string
	for slug := range p.ExtraProfiles {
		if isExtraProfileSlug(slug) && !seen[slug] && !p.IsUnifiedLiveSlug(slug) {
			seen[slug] = true
			extras = append(extras, slug)
		}
	}
	if isExtraProfileSlug(p.GameSlug) && !seen[p.GameSlug] && !p.IsUnifiedLiveSlug(p.GameSlug) {
		seen[p.GameSlug] = true
		extras = append(extras, p.GameSlug)
	}
	slices.Sort(extras)
	slugs = append(slugs, extras...)
	return append(slugs, PTRGameSlug)
}

func (p Preferences) AllProfileRoots() map[string]string {
	roots := make(map[string]string)
	if strings.TrimSpace(p.ProductionRoot) != "" {
		roots[DefaultGameSlug] = p.ProductionRoot
	}
	if strings.TrimSpace(p.PTRRoot) != "" {
		roots[PTRGameSlug] = p.PTRRoot
	}
	for slug, cfg := range p.ExtraProfiles {
		if isExtraProfileSlug(slug) && strings.TrimSpace(cfg.Root) != "" {
			roots[slug] = cfg.Root
		}
	}
	return roots
}

// ProtectedRootsExcept returns every configured client root except those
// belonging to excludeSlugs.
func (p Preferences) ProtectedRootsExcept(excludeSlugs ...string) []string {
	excluded := make(map[string]bool, len(excludeSlugs))
	for _, slug := range excludeSlugs {
		excluded[normalizeGameSlug(slug)] = true
	}
	all := p.AllProfileRoots()
	slugs := make([]string, 0, len(all))
	for slug := range all {
		if !excluded[slug] {
			slugs = append(slugs, slug)
		}
	}
	slices.Sort(slugs)
	roots := make([]string, 0, len(slugs))
	for _, slug := range slugs {
		roots = append(roots, all[slug])
	}
	return roots
}

// DeleteExtraProfile removes an extra profile entry from ExtraProfiles.
func (p *Preferences) DeleteExtraProfile(gameSlug string) {
	if !isExtraProfileSlug(gameSlug) || len(p.ExtraProfiles) == 0 {
		return
	}
	if _, ok := p.ExtraProfiles[gameSlug]; !ok {
		return
	}
	cloned := maps.Clone(p.ExtraProfiles)
	delete(cloned, gameSlug)
	if len(cloned) == 0 {
		p.ExtraProfiles = nil
	} else {
		p.ExtraProfiles = cloned
	}
}

func (p *Preferences) updateExtraProfile(gameSlug string, edit func(*ProfileConfig)) {
	if !isExtraProfileSlug(gameSlug) {
		return
	}
	cloned := maps.Clone(p.ExtraProfiles)
	if cloned == nil {
		cloned = make(map[string]ProfileConfig)
	}
	cfg := cloned[gameSlug]
	edit(&cfg)
	if cfg == (ProfileConfig{}) {
		delete(cloned, gameSlug)
	} else {
		cloned[gameSlug] = cfg
	}
	if len(cloned) == 0 {
		p.ExtraProfiles = nil
	} else {
		p.ExtraProfiles = cloned
	}
}

func (p Preferences) RootForProfile(gameSlug string) string {
	switch normalizeGameSlug(gameSlug) {
	case PTRGameSlug:
		return p.PTRRoot
	case DefaultGameSlug:
		return p.ProductionRoot
	default:
		return p.ExtraProfiles[gameSlug].Root
	}
}

func (p *Preferences) SetRootForProfile(gameSlug, root string) {
	if p.RootForProfile(gameSlug) != root {
		target := p.LaunchTargetForProfile(gameSlug)
		target.ID = ""
		p.SetLaunchTargetForProfile(gameSlug, target)
	}
	switch normalizeGameSlug(gameSlug) {
	case PTRGameSlug:
		p.PTRRoot = root
	case DefaultGameSlug:
		p.ProductionRoot = root
	default:
		p.updateExtraProfile(gameSlug, func(cfg *ProfileConfig) { cfg.Root = root })
	}
}

func (p Preferences) LaunchTargetForProfile(gameSlug string) LaunchTarget {
	switch normalizeGameSlug(gameSlug) {
	case PTRGameSlug:
		return p.PTRLaunch
	case DefaultGameSlug:
		return p.ProductionLaunch
	default:
		return p.ExtraProfiles[gameSlug].Launch
	}
}

func (p *Preferences) SetLaunchTargetForProfile(gameSlug string, target LaunchTarget) {
	switch normalizeGameSlug(gameSlug) {
	case PTRGameSlug:
		p.PTRLaunch = target
	case DefaultGameSlug:
		p.ProductionLaunch = target
	default:
		p.updateExtraProfile(gameSlug, func(cfg *ProfileConfig) { cfg.Launch = target })
	}
}

func (p Preferences) ValidateLaunchTargetForProfile(gameSlug string, target LaunchTarget) error {
	if err := target.Validate(); err != nil {
		return err
	}
	if target.Manager == "steam" || target.Manager == "lutris" {
		slug := normalizeGameSlug(gameSlug)
		for _, otherSlug := range p.ProfileSlugs() {
			if otherSlug == slug {
				continue
			}
			if target == p.LaunchTargetForProfile(otherSlug) {
				if (slug == DefaultGameSlug || slug == PTRGameSlug) && (otherSlug == DefaultGameSlug || otherSlug == PTRGameSlug) {
					return errors.New("Live and PTR need different shortcuts in this manager")
				}
				return errors.New("Each game profile needs a different shortcut in this manager")
			}
		}
	}
	return nil
}

// SharedAutoLogin reports whether Bottles WoW auto-login is enabled across clients.
func (p Preferences) SharedAutoLogin() bool {
	if p.AutoLogin || p.ProductionSettings.AutoLogin || p.PTRSettings.AutoLogin {
		return true
	}
	for _, cfg := range p.ExtraProfiles {
		if cfg.Settings.AutoLogin {
			return true
		}
	}
	return false
}

// SetAutoLogin sets Bottles WoW auto-login consistently across all configured profiles.
func (p *Preferences) SetAutoLogin(enabled bool) {
	p.AutoLogin = enabled
	p.ProductionSettings.AutoLogin = enabled
	p.PTRSettings.AutoLogin = enabled
	if len(p.ExtraProfiles) > 0 {
		cloned := make(map[string]ProfileConfig, len(p.ExtraProfiles))
		for slug, cfg := range p.ExtraProfiles {
			cfg.Settings.AutoLogin = enabled
			cloned[slug] = cfg
		}
		p.ExtraProfiles = cloned
	}
}

func (p Preferences) GameSettingsForProfile(gameSlug string) GameSettings {
	var settings GameSettings
	switch normalizeGameSlug(gameSlug) {
	case PTRGameSlug:
		settings = p.PTRSettings
	case DefaultGameSlug:
		settings = p.ProductionSettings
	default:
		settings = p.ExtraProfiles[gameSlug].Settings
	}
	settings.AutoLogin = p.SharedAutoLogin()
	return settings
}

func (p *Preferences) SetGameSettingsForProfile(gameSlug string, settings GameSettings) {
	autoLogin := settings.AutoLogin
	switch normalizeGameSlug(gameSlug) {
	case PTRGameSlug:
		p.PTRSettings = settings
	case DefaultGameSlug:
		p.ProductionSettings = settings
	default:
		p.updateExtraProfile(gameSlug, func(cfg *ProfileConfig) { cfg.Settings = settings })
	}
	p.SetAutoLogin(autoLogin)
}

func (p Preferences) ValidateRootForProfile(gameSlug, root string) error {
	p.SetRootForProfile(gameSlug, root)
	return p.ValidateRoots()
}

func (p Preferences) ValidateRoots() error {
	type configuredRoot struct {
		slug     string
		resolved string
		info     os.FileInfo
		infoErr  error
	}
	slugs := []string{DefaultGameSlug, PTRGameSlug}
	var extras []string
	for slug := range p.ExtraProfiles {
		if isExtraProfileSlug(slug) {
			extras = append(extras, slug)
		}
	}
	slices.Sort(extras)
	slugs = append(slugs, extras...)

	var roots []configuredRoot
	for _, slug := range slugs {
		raw := p.RootForProfile(slug)
		if strings.TrimSpace(raw) == "" {
			continue
		}
		resolved, err := resolvedRoot(raw)
		if err != nil {
			switch slug {
			case DefaultGameSlug:
				return errors.New("could not resolve the Live folder")
			case PTRGameSlug:
				return errors.New("could not resolve the PTR folder")
			default:
				return fmt.Errorf("could not resolve the %s folder", slug)
			}
		}
		info, infoErr := os.Stat(resolved)
		roots = append(roots, configuredRoot{slug: slug, resolved: resolved, info: info, infoErr: infoErr})
	}
	for i := 0; i < len(roots); i++ {
		for j := i + 1; j < len(roots); j++ {
			a, b := roots[i], roots[j]
			same := a.infoErr == nil && b.infoErr == nil && os.SameFile(a.info, b.info)
			if inside(a.resolved, b.resolved) || inside(b.resolved, a.resolved) || same {
				if (a.slug == DefaultGameSlug || a.slug == PTRGameSlug) && (b.slug == DefaultGameSlug || b.slug == PTRGameSlug) {
					return errors.New("Live and PTR must use separate client folders")
				}
				return errors.New("Each game profile must use a separate client folder")
			}
		}
	}
	return nil
}

func resolvedRoot(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		absolute = resolved
	}
	return filepath.Clean(absolute), nil
}

type PreferencesStore struct {
	path string
}

func NewPreferencesStore() (*PreferencesStore, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		var err error
		base, err = os.UserConfigDir()
		if err != nil {
			return nil, errors.New("could not determine the user configuration directory")
		}
	}
	return &PreferencesStore{path: filepath.Join(base, "ebonhold-launcher", "config.json")}, nil
}

func (s *PreferencesStore) Load() (Preferences, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Preferences{}, nil
		}
		return Preferences{}, errors.New("could not read launcher preferences")
	}
	var p Preferences
	if err := json.Unmarshal(data, &p); err != nil {
		return Preferences{}, errors.New("launcher preferences are invalid; choose the client folder again")
	}
	return p, nil
}

func (s *PreferencesStore) Save(p Preferences) error {
	if err := p.ValidateRoots(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.New("could not create launcher preferences directory")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !ownedByCurrentUser(info) {
		return errors.New("launcher preferences directory is unsafe")
	}
	if info.Mode().Perm() != 0700 {
		if err := os.Chmod(dir, 0700); err != nil {
			return errors.New("could not secure launcher preferences directory")
		}
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return errors.New("could not create temporary preferences file")
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return errors.New("could not secure preferences file")
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return errors.New("could not write launcher preferences")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return errors.New("could not sync launcher preferences")
	}
	if err := tmp.Close(); err != nil {
		return errors.New("could not close launcher preferences")
	}
	if info, err := os.Lstat(s.path); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || !ownedByCurrentUser(info) {
			return errors.New("refusing an unsafe launcher preferences file")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return errors.New("could not inspect launcher preferences file")
	}
	if err := os.Rename(name, s.path); err != nil {
		return errors.New("could not save launcher preferences")
	}
	ok = true
	return nil
}

func ResolveLauncherRoot(argv0 string) (string, error) {
	if !strings.ContainsRune(argv0, filepath.Separator) {
		resolved, err := exec.LookPath(argv0)
		if err != nil {
			return "", errors.New("could not resolve the launcher executable path")
		}
		argv0 = resolved
	}
	abs, err := filepath.Abs(argv0)
	if err != nil {
		return "", errors.New("could not resolve the launcher directory")
	}
	root := filepath.Dir(abs)
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return root, nil
}

type Manager struct {
	Name      string
	Installed bool
}

func DetectManagers(ctx context.Context) []Manager {
	flatpaks := flatpakApplications(ctx)
	return []Manager{
		{Name: "Steam", Installed: commandOrFlatpak("steam", "com.valvesoftware.Steam", flatpaks)},
		{Name: "Lutris", Installed: commandOrFlatpak("lutris", "net.lutris.Lutris", flatpaks)},
		{Name: "Bottles", Installed: commandOrFlatpak("bottles", "com.usebottles.bottles", flatpaks)},
	}
}

func flatpakApplications(ctx context.Context) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "flatpak", "list", "--app", "--columns=application")
	output, err := cmd.Output()
	if err != nil {
		return nil
	}
	apps := make(map[string]bool)
	for _, line := range strings.Split(string(output), "\n") {
		apps[strings.TrimSpace(line)] = true
	}
	return apps
}

func commandOrFlatpak(command, appID string, flatpaks map[string]bool) bool {
	if _, err := exec.LookPath(command); err == nil {
		return true
	}
	return flatpaks[appID]
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func (t LaunchTarget) Preset(launcherPath, clientRoot, gameSlug string, gameArgs ...string) string {
	if clientRoot == "" {
		return "Choose a client folder before applying this preset."
	}
	prefix := shellQuote(launcherPath) + " --client-dir=" + shellQuote(clientRoot) + " --game=" + shellQuote(gameSlug) + " --quiet"
	switch t.Manager {
	case "steam":
		return prefix + " -- %command%"
	case "lutris":
		return prefix + " --"
	case "bottles-flatpak", "bottles-native":
		if err := t.Validate(); err != nil {
			return ""
		}
		command := "bottles-cli"
		if t.Manager == "bottles-flatpak" {
			command = "flatpak run --command=bottles-cli com.usebottles.bottles"
		}
		var script strings.Builder
		script.WriteString("#!/bin/sh\nexec " + prefix + " -- \\\n  " + command + " run --bottle=" + shellQuote(t.ID) + " -e " + shellQuote(filepath.Join(clientRoot, "Wow.exe")))
		if len(gameArgs) > 0 {
			script.WriteString(" --")
			for _, arg := range gameArgs {
				script.WriteByte(' ')
				script.WriteString(shellQuote(arg))
			}
		}
		return script.String()
	default:
		return ""
	}
}

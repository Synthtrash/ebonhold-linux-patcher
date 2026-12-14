package launcher

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type cliManifestAPI struct {
	*updaterAPI
	manifestCalls int
	manifest      Manifest
}

func (a *cliManifestAPI) Games(context.Context, string) (Manifest, error) {
	a.manifestCalls++
	return a.manifest, nil
}

func TestParseArgsPreservesManagerArguments(t *testing.T) {
	got, err := ParseArgs([]string{
		"--quick",
		"--client-dir=/home/player/Games/Ebonhold",
		"--",
		"/usr/bin/flatpak",
		"run",
		"--game=manager-option",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Quick || got.ClientDir != "/home/player/Games/Ebonhold" {
		t.Fatalf("parsed options = %+v", got)
	}
	if strings.Join(got.GameArguments, " ") != "/usr/bin/flatpak run --game=manager-option" {
		t.Fatalf("game arguments = %q", got.GameArguments)
	}
}

func TestParseArgsParsesManifestOptionOverrides(t *testing.T) {
	got, err := ParseArgs([]string{"--language=frFR", "--hd-characters", "--option=hd-g", "--", "game"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Language != "frFR" || !got.HDCharacters || strings.Join(got.OptionSlugs, ",") != "hd-g" || strings.Join(got.GameArguments, ",") != "game" {
		t.Fatalf("parsed options = %+v", got)
	}
}

func TestParseArgsRejectsInvalidModeCombinations(t *testing.T) {
	for _, args := range [][]string{
		{"--quick", "--full"},
		{"--verify", "--dry-run"},
		{"--client-dir="},
		{"--gui", "--client-dir=/games"},
	} {
		if _, err := ParseArgs(args); err == nil {
			t.Errorf("ParseArgs(%q) accepted an invalid combination", args)
		}
	}
}

func TestRunCLIVersionDoesNotNeedGameFolderOrConnection(t *testing.T) {
	var stdout, stderr strings.Builder
	console := NewConsole(strings.NewReader(""), &stdout, &stderr, false, false)
	args := []string{"--client-dir=" + filepath.Join(t.TempDir(), "not installed"), "--version"}
	if err := RunCLI(context.Background(), nil, "", args, console); err != nil {
		t.Fatal(err)
	}
	if out := stdout.String(); out != "ebonhold-launcher "+BuildVersion()+"\n" || stderr.Len() != 0 {
		t.Fatalf("version = %q, stderr = %q", out, stderr.String())
	}
}

func TestRunCLITargetsSelectedClientFolder(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	clientRoot := t.TempDir()
	seedToken(t, clientRoot, "client-token")
	launcherRoot := t.TempDir()
	api := &authFake{gamesErr: map[string]error{}}
	var stdout, stderr strings.Builder
	console := NewConsole(strings.NewReader(""), &stdout, &stderr, false, false)

	err := RunCLI(context.Background(), api, launcherRoot, []string{"--client-dir=" + clientRoot, "--status"}, console)
	if err != nil {
		t.Fatal(err)
	}
	if api.loginCalls != 0 {
		t.Fatalf("used interactive login instead of client-folder token: %d login calls", api.loginCalls)
	}
}

func TestRunCLIRemovesAddonsWithoutNetworkAccess(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	root := t.TempDir()
	manager := NewAddonManager(nil, root)
	addonsDir, err := manager.addonsDir(true)
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(addonsDir, "Example")
	if err := os.Mkdir(folder, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "example.lua"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := manager.saveState(addonState{Addons: map[string]addonRecord{
		"7": {Name: "Example", Folders: []string{"Example"}},
	}}); err != nil {
		t.Fatal(err)
	}
	api := &authFake{loginErr: errors.New("network must not be used")}
	var stdout, stderr strings.Builder
	console := NewConsole(strings.NewReader(""), &stdout, &stderr, false, false)

	if err := RunCLI(context.Background(), api, root, []string{"--remove-addons=Example"}, console); err != nil {
		t.Fatal(err)
	}
	if api.loginCalls != 0 {
		t.Fatalf("offline removal made %d login requests", api.loginCalls)
	}
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("addon folder still exists: %v", err)
	}
}

func TestRunGamePassesArgumentsUnchanged(t *testing.T) {
	var stdout, stderr strings.Builder
	console := NewConsole(strings.NewReader(""), &stdout, &stderr, false, false)
	args := []string{"sh", "-c", `printf '<%s>\n' "$@"`, "game", "--quiet", "--game=forwarded"}
	if err := runGame(context.Background(), args, console); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "<--quiet>\n<--game=forwarded>\n"; got != want {
		t.Fatalf("game args output = %q, want %q", got, want)
	}
}

func TestRunGamePreservesChildExitStatus(t *testing.T) {
	var stdout, stderr strings.Builder
	console := NewConsole(strings.NewReader(""), &stdout, &stderr, false, false)
	err := runGame(context.Background(), []string{"sh", "-c", "exit 37"}, console)

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("runGame error = %v, want child exit error", err)
	}
	if got := exitErr.ExitCode(); got != 37 {
		t.Fatalf("child exit status = %d, want 37", got)
	}
}

func TestRunCLIVerifyNamesStaleFilesWithoutRemovingThem(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	seedToken(t, root, "token")
	const canonical, stale = "Data/Patch-A.MPQ", "Data/patch-a.MPQ"
	data := []byte("patch")
	mustWrite(t, filepath.Join(root, canonical), data)
	mustWrite(t, filepath.Join(root, stale), []byte("old patch"))
	api := &cliManifestAPI{
		updaterAPI: &updaterAPI{},
		manifest:   manifest(nil, Game{Slug: "roguelike-prod", Files: []ManifestFile{file("1", canonical, data, nil)}}),
	}
	var stdout, stderr strings.Builder
	console := NewConsole(strings.NewReader(""), &stdout, &stderr, false, false)
	if err := RunCLI(t.Context(), api, root, []string{"--verify", "--quiet"}, console); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), stale) || strings.Contains(stdout.String(), canonical) {
		t.Fatalf("quiet verification stdout=%q, stderr=%q", stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(root, stale)); err != nil {
		t.Fatalf("verification removed stale file: %v", err)
	}
}

func TestRunCLIFailedQuickUpdateDoesNotLaunchGame(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	seedToken(t, root, "token")
	common := file("1", "common.dat", []byte("common"), nil)
	dll := file("2", "Data/game.dll", []byte("dll"), nil)
	api := &cliManifestAPI{
		updaterAPI: &updaterAPI{badDownload: true, urlCalls: make(map[string]int)},
		manifest:   manifest([]ManifestFile{common}, Game{Slug: "roguelike-prod", Files: []ManifestFile{dll}}),
	}
	marker := filepath.Join(t.TempDir(), "launched")
	console := NewConsole(strings.NewReader(""), &strings.Builder{}, &strings.Builder{}, false, false)
	err := RunCLI(context.Background(), api, root, []string{"--quick", "--", "sh", "-c", "touch \"$1\"", "game", marker}, console)
	if err == nil {
		t.Fatal("RunCLI succeeded despite failed required-file downloads")
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("game launched after update failure: %v", err)
	}
	if api.urlCalls["1"] == 0 || api.urlCalls["2"] == 0 {
		t.Fatalf("missing download request for shared file or game DLL: %v (%v)", api.urlCalls, err)
	}
}

func TestRunCLIUpdatesPTRBeforeLaunching(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	production, ptr := t.TempDir(), t.TempDir()
	const dllPath = "version.dll"
	const realmPath = "Data/enUS/realmlist.wtf"
	mustWrite(t, filepath.Join(production, dllPath), []byte("production DLL"))
	mustWrite(t, filepath.Join(production, realmPath), []byte("set realmlist prod.example\n"))
	mustWrite(t, filepath.Join(ptr, ptrInstallMarker), nil)
	mustWrite(t, filepath.Join(ptr, dllPath), []byte("original copy"))
	seedToken(t, ptr, "ptr-session")
	dll := []byte("PTR DLL")
	api := &cliManifestAPI{
		updaterAPI: &updaterAPI{data: map[string][]byte{"2": dll}, urlCalls: map[string]int{}},
		manifest: manifest(nil,
			Game{Slug: "roguelike-prod", Realmlist: "prod.example", Files: []ManifestFile{file("1", dllPath, []byte("production DLL"), nil)}},
			Game{Slug: "roguelike", Realmlist: "ptr.example", Files: []ManifestFile{file("2", dllPath, dll, nil)}},
		),
	}
	// The child reads the files itself, so it fails if launch precedes the update.
	const checkClient = `test "$(cat "$1/version.dll")" = 'PTR DLL' &&
		test "$(cat "$1/Data/enUS/realmlist.wtf")" = 'set realmlist ptr.example' &&
		printf 'PTR client started\n'`
	var stdout, stderr strings.Builder
	console := NewConsole(strings.NewReader(""), &stdout, &stderr, false, false)
	wrong := []string{"--client-dir=" + ptr, "--", "sh", "-c", "echo wrongly launched"}
	if err := RunCLI(t.Context(), api, production, wrong, console); err == nil || !strings.Contains(err.Error(), "--game=roguelike") {
		t.Fatalf("default profile did not reject the new copy: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(ptr, dllPath)); err != nil || string(got) != "original copy" || strings.Contains(stdout.String(), "wrongly launched") {
		t.Fatalf("rejected launch still changed or ran the client: %q, %v", got, err)
	}
	args := []string{"--game=roguelike", "--client-dir=" + ptr, "--", "sh", "-c", checkClient, "game", ptr}
	if err := RunCLI(t.Context(), api, production, args, console); err != nil {
		t.Fatalf("PTR launch: %v\n%s%s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "PTR client started\n") {
		t.Fatal("PTR was updated but the launch command did not run")
	}
	for path, want := range map[string]string{dllPath: "production DLL", realmPath: "set realmlist prod.example\n"} {
		got, err := os.ReadFile(filepath.Join(production, path))
		if err != nil || string(got) != want {
			t.Errorf("Production %s changed: got %q, err %v; want %q", path, got, err, want)
		}
	}
}

func TestRunCLIRejectsMismatchedSavedRealm(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	production, ptr := t.TempDir(), t.TempDir()
	store, err := NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(Preferences{ProductionRoot: production, PTRRoot: ptr}); err != nil {
		t.Fatal(err)
	}
	const dll = "version.dll"
	games := manifest(nil,
		Game{Slug: "roguelike-prod", Files: []ManifestFile{file("1", dll, []byte("Production DLL"), nil)}},
		Game{Slug: "roguelike", Files: []ManifestFile{file("2", dll, []byte("PTR DLL"), nil)}},
	)
	for _, tc := range []struct {
		name, root, contents, correctFlag string
		args                              []string
	}{
		{"PTR into Production", production, "Production DLL", "--game=roguelike-prod", []string{"--game=roguelike"}},
		{"default Production into PTR", ptr, "PTR DLL", "--game=roguelike", []string{"--full"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tc.root, dll)
			starting := "old " + tc.contents
			mustWrite(t, path, []byte(starting))
			seedToken(t, tc.root, "fixture-token")
			api := &cliManifestAPI{
				updaterAPI: &updaterAPI{
					data:     map[string][]byte{"1": []byte("Production DLL"), "2": []byte("PTR DLL")},
					urlCalls: make(map[string]int),
				},
				manifest: games,
			}
			console := NewConsole(strings.NewReader(""), &strings.Builder{}, &strings.Builder{}, false, false)
			args := append([]string{"--client-dir=" + tc.root, "--quiet"}, tc.args...)
			err := RunCLI(t.Context(), api, tc.root, args, console)
			got, readErr := os.ReadFile(path)
			if err == nil || !strings.Contains(err.Error(), tc.correctFlag) || api.manifestCalls != 0 || readErr != nil || string(got) != starting {
				t.Fatalf("wanted refusal before authentication or writes; err=%v, manifest requests=%d, DLL=%q, read err=%v", err, api.manifestCalls, got, readErr)
			}
			if err := RunCLI(t.Context(), api, tc.root, []string{"--client-dir=" + tc.root, "--quiet", tc.correctFlag}, console); err != nil {
				t.Fatalf("update with the matching profile: %v", err)
			}
			got, readErr = os.ReadFile(path)
			if readErr != nil || string(got) != tc.contents {
				t.Fatalf("matching profile did not update the DLL: got %q, err %v; want %q", got, readErr, tc.contents)
			}
		})
	}
}

func TestRunCLIListGamesOutputsSlugsAndRealmlists(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	seedToken(t, root, "token")
	api := &cliManifestAPI{
		updaterAPI: &updaterAPI{},
		manifest: manifest(nil,
			Game{Slug: "roguelike-prod", Realmlist: "project-ebonhold.com", Files: []ManifestFile{file("1", "Data/a.MPQ", []byte("a"), nil)}},
			Game{Slug: "roguelike-fresh", NameSideBar: "Fresh Realm", Realmlist: "fresh.project-ebonhold.com", RealmName: "Ebonhold Fresh", FileSourceSlug: "roguelike-prod"},
		),
	}

	var stdout, stderr strings.Builder
	console := NewConsole(strings.NewReader(""), &stdout, &stderr, false, false)
	if err := RunCLI(t.Context(), api, root, []string{"--list-games"}, console); err != nil {
		t.Fatal(err)
	}
	out := stdout.String()
	for _, want := range []string{
		"Available games:",
		"roguelike-prod (realmlist: project-ebonhold.com, 1 files)",
		"roguelike-fresh — Fresh Realm (realmlist: fresh.project-ebonhold.com, realm: Ebonhold Fresh, files from: roguelike-prod, 0 files)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("--list-games output missing %q:\n%s", want, out)
		}
	}

	stdout.Reset()
	if err := RunCLI(t.Context(), api, root, []string{"--list-games", "--quiet"}, console); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "roguelike-prod\nroguelike-fresh\n"; got != want {
		t.Fatalf("--list-games --quiet = %q, want %q", got, want)
	}

	for _, bad := range [][]string{
		{"--list-games", "--game=roguelike"},
		{"--list-games", "--verify"},
		{"--list-games", "--status"},
		{"--list-games", "--", "Wow.exe"},
	} {
		if _, err := ParseArgs(bad); err == nil {
			t.Errorf("ParseArgs(%q) accepted invalid combination", bad)
		}
	}
}

func TestRunCLIRejectsConflictWithSavedExtraProfile(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	seasonal := t.TempDir()
	seedToken(t, seasonal, "token")
	store, err := NewPreferencesStore()
	if err != nil {
		t.Fatal(err)
	}
	var prefs Preferences
	prefs.SetRootForProfile("roguelike-seasonal", seasonal)
	if err := store.Save(prefs); err != nil {
		t.Fatal(err)
	}
	api := &cliManifestAPI{
		updaterAPI: &updaterAPI{},
		manifest:   manifest(nil, Game{Slug: "roguelike-prod"}),
	}
	console := NewConsole(strings.NewReader(""), &strings.Builder{}, &strings.Builder{}, false, false)
	err = RunCLI(t.Context(), api, seasonal, []string{"--client-dir=" + seasonal, "--game=roguelike-prod"}, console)
	if err == nil || !strings.Contains(err.Error(), "--game=roguelike-seasonal") || api.manifestCalls != 0 {
		t.Fatalf("expected conflict with saved extra profile before API call; err=%v calls=%d", err, api.manifestCalls)
	}
}

func TestRunCLIFallsBackUnifiedFreshSlugToProduction(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	seedToken(t, root, "token")
	patch := []byte("unified patch")
	api := &cliManifestAPI{
		updaterAPI: &updaterAPI{
			data:     map[string][]byte{"1": patch},
			urlCalls: make(map[string]int),
		},
		manifest: manifest(nil, Game{
			Slug:      DefaultGameSlug,
			Realmlist: "prod.example",
			Files:     []ManifestFile{file("1", "Data/patch-4.MPQ", patch, nil)},
		}),
	}
	var stdout, stderr strings.Builder
	console := NewConsole(strings.NewReader(""), &stdout, &stderr, false, false)
	if err := RunCLI(t.Context(), api, root, []string{"--client-dir=" + root, "--game=roguelike-fresh-1"}, console); err != nil {
		t.Fatalf("CLI fallback for unified fresh slug failed: %v", err)
	}
	if !strings.Contains(stderr.String(), "using roguelike-prod") {
		t.Fatalf("expected fallback notice on stderr, got %q", stderr.String())
	}
	if got, err := os.ReadFile(filepath.Join(root, "Data", "patch-4.MPQ")); err != nil || string(got) != string(patch) {
		t.Fatalf("downloaded file = %q, %v", got, err)
	}
}

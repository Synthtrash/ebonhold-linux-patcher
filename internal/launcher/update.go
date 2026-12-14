package launcher

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

type Updater struct {
	api        API
	auth       *Authenticator
	root       string
	retryDelay func(attempt int) time.Duration
}

func NewUpdater(api API, auth *Authenticator, root string) *Updater {
	return &Updater{api: api, auth: auth, root: root}
}

const cachePendingName = ".ebonhold-cache-pending"

var numericFileID = regexp.MustCompile(`^[1-9][0-9]*$`)

func (u *Updater) Run(ctx context.Context, manifest Manifest, token string, opts UpdateOptions, progress ProgressFunc) (result UpdateResult, runErr error) {
	result.Token = token
	var game *Game
	for i := range manifest.Data.Games {
		if manifest.Data.Games[i].Slug == opts.GameSlug {
			game = &manifest.Data.Games[i]
			break
		}
	}
	if game == nil {
		return result, fmt.Errorf("game %q not found in manifest", opts.GameSlug)
	}
	var selectedOptions map[string]bool
	var options []GameOption
	if len(opts.OptionSlugs) > 0 || opts.ManageHD || opts.HDCharacters || opts.HDCreatures || opts.Language != "" && opts.Language != "enUS" {
		selectedOptions = make(map[string]bool)
		options = AvailableGameOptions(manifest, game.Slug)
	}
	locale := opts.Language
	if locale != "" && locale != "enUS" && locale != "frFR" && locale != "deDE" && locale != "esES" {
		return result, fmt.Errorf("unsupported game language %q", locale)
	}
	var localeRealmlist string
	if locale != "" && locale != "enUS" {
		localeRealmlist = filepath.Join("Data", locale, "realmlist.wtf")
	}
	if locale != "" && locale != "enUS" {
		found := false
		for _, option := range options {
			if option.Kind == "language" && option.Locale == locale {
				selectedOptions[option.Slug] = true
				found = true
			}
		}
		if !found {
			if err := u.validateLocalePack(locale); err != nil {
				return result, fmt.Errorf("language %s has no manifest pack; install it using https://project-ebonhold.com/support/installation-guide: %w", locale, err)
			}
		}
	}
	for _, option := range options {
		if option.Kind == "hd-characters" && opts.HDCharacters || option.Kind == "hd-creatures" && opts.HDCreatures {
			selectedOptions[option.Slug] = true
		}
	}
	if opts.HDCharacters && !hasGameOption(options, "hd-characters") {
		return result, errors.New("character HD option is not available in the manifest")
	}
	if opts.HDCreatures && !hasGameOption(options, "hd-creatures") {
		return result, errors.New("creature HD option is not available in the manifest")
	}
	for _, slug := range opts.OptionSlugs {
		selectedOptions[slug] = true
	}
	for slug := range selectedOptions {
		found := false
		for _, option := range options {
			found = found || option.Slug == slug
		}
		if !found {
			return result, fmt.Errorf("game option %q not found in manifest", slug)
		}
	}
	gameFiles, err := resolveGameFiles(manifest, game)
	if err != nil {
		return result, err
	}
	files := make([]ManifestFile, 0, len(manifest.Data.Common.Files)+len(gameFiles))
	appendSet := func(entries []ManifestFile, common bool) {
		for _, f := range entries {
			if strings.EqualFold(f.Path, "Data/enUS/realmlist.wtf") || localeRealmlist != "" && strings.EqualFold(f.Path, localeRealmlist) {
				continue
			}
			if opts.Full || (f.OptionSlug == nil && (!opts.Quick || (!common && patchPath(f.Path)))) || (f.OptionSlug != nil && selectedOptions[*f.OptionSlug]) {
				files = append(files, f)
			}
		}
	}
	appendSet(manifest.Data.Common.Files, true)
	appendSet(gameFiles, false)
	if len(files) == 0 {
		return result, errors.New("no files found in manifest for game")
	}
	if err := u.validateFiles(files); err != nil {
		return result, err
	}
	if opts.Verify {
		return u.verify(ctx, files, result, progress)
	}
	var markCachePending func() error
	var installation *os.Root
	if !opts.DryRun {
		unlock, err := acquireFileLock(filepath.Join(u.root, installationLock))
		if err != nil {
			return result, fmt.Errorf("could not lock installation: %w", err)
		}
		defer unlock()
		installation, err = openInstallation(u.root)
		if err != nil {
			return result, err
		}
		defer installation.Close()
		pendingInstall, err := pendingInstallSlugIn(installation)
		if err != nil {
			return result, errors.New("unsafe pending install marker")
		}
		if pendingInstall != "" && game.Slug != pendingInstall && !(game.Slug == DefaultGameSlug && IsKnownUnifiedLiveSlug(pendingInstall)) {
			if pendingInstall == PTRGameSlug {
				return result, errors.New("this folder needs its first PTR install; select the PTR profile before updating")
			}
			return result, fmt.Errorf("this folder needs its first %s install; select the %s profile before updating", pendingInstall, pendingInstall)
		}
		info, err := installation.Lstat(cachePendingName)
		if err == nil && !info.Mode().IsRegular() {
			return result, errors.New("unsafe pending cache marker")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return result, fmt.Errorf("check pending cache refresh: %w", err)
		}
		cachePending := err == nil
		markCachePending = sync.OnceValue(func() error {
			if cachePending {
				return nil
			}
			marker, err := installation.OpenFile(cachePendingName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return fmt.Errorf("mark cache for refresh: %w", err)
			}
			cachePending = true
			return marker.Close()
		})
		// Keep the pending marker across runs until refresh succeeds, even on a partial update.
		defer func() {
			if cachePending {
				removed, err := clearCache(installation, progress)
				result.RemovedPaths = append(result.RemovedPaths, removed...)
				if err == nil {
					err = installation.Remove(cachePendingName)
				}
				if err != nil {
					runErr = errors.Join(runErr, fmt.Errorf("could not finish game cache refresh: %w", err))
				}
			}
			if runErr == nil {
				current, pathErr := os.Lstat(u.root)
				pinned, statErr := installation.Stat(".")
				if pathErr != nil || statErr != nil || !os.SameFile(current, pinned) {
					runErr = errors.New("game folder changed during the update")
				}
			}
			if runErr == nil && pendingInstall != "" && (game.Slug == pendingInstall || (game.Slug == DefaultGameSlug && IsKnownUnifiedLiveSlug(pendingInstall))) && !opts.Quick {
				if err := installation.Remove(ptrInstallMarker); err != nil && !errors.Is(err, os.ErrNotExist) {
					if pendingInstall == PTRGameSlug {
						runErr = fmt.Errorf("could not mark PTR installed: %w", err)
					} else {
						runErr = fmt.Errorf("could not mark %s installed: %w", pendingInstall, err)
					}
				}
			}
		}()
	}

	cache := loadHashCache(u.root)
	if !opts.DryRun {
		defer cache.Save()
	}
	checkNow := time.Now()
	type checkOutcome struct {
		missing    bool
		mismatched bool
		err        error
	}
	outcomes := make([]checkOutcome, len(files))
	checkCtx, cancelCheck := context.WithCancel(ctx)
	defer cancelCheck()
	workers := min(4, max(1, runtime.GOMAXPROCS(0)), len(files))
	jobsCh := make(chan int, len(files))
	for i := range files {
		jobsCh <- i
	}
	close(jobsCh)
	var checkMu sync.Mutex
	checkedCount := 0
	var checkWG sync.WaitGroup
	for range workers {
		checkWG.Add(1)
		go func() {
			defer checkWG.Done()
			for idx := range jobsCh {
				if err := checkCtx.Err(); err != nil {
					outcomes[idx].err = err
					return
				}
				f := files[idx]
				path, err := u.destination(f.Path)
				if err != nil {
					outcomes[idx].err = err
					cancelCheck()
					return
				}
				info, err := os.Lstat(path)
				if errors.Is(err, os.ErrNotExist) {
					outcomes[idx].missing = true
					cache.Delete(f.Path)
				} else if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
					outcomes[idx].err = fmt.Errorf("unsafe destination: %s", f.Path)
					cancelCheck()
					return
				} else if !installOnlyIfMissing(f) {
					actual, hit := cache.Lookup(f.Path, info, checkNow)
					if !hit {
						actual, err = hashFileForCheck(checkCtx, path)
						if err != nil {
							outcomes[idx].err = err
							cancelCheck()
							return
						}
						cache.Store(f.Path, info, actual)
					}
					want, _ := manifestMD5(f.Hash)
					if actual != want {
						outcomes[idx].mismatched = true
					}
				}
				if progress != nil {
					checkMu.Lock()
					checkedCount++
					progress(Progress{Stage: "check", Path: f.Path, Current: checkedCount, Total: len(files)})
					checkMu.Unlock()
				}
			}
		}()
	}
	checkWG.Wait()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	needed := make([]ManifestFile, 0, len(files))
	for i, f := range files {
		o := outcomes[i]
		if o.err != nil {
			return result, o.err
		}
		switch {
		case o.missing:
			result.Missing++
			needed = append(needed, f)
		case o.mismatched:
			result.Mismatched++
			needed = append(needed, f)
		default:
			result.Current++
		}
	}
	result.Checked = len(files)
	for _, f := range needed {
		result.PlannedPaths = append(result.PlannedPaths, f.Path)
		if progress != nil {
			progress(Progress{Stage: "plan", Path: f.Path})
		}
	}
	if opts.DryRun {
		return result, nil
	}
	failed, newToken := u.downloadFiles(ctx, installation, needed, result.Token, markCachePending, progress)
	result.Token = newToken
	result.Downloaded = len(needed) - len(failed)
	result.FilesUpdated = result.Downloaded > 0
	if result.Downloaded > 0 {
		failedSet := make(map[string]bool, len(failed))
		for _, item := range failed {
			failedSet[item.Path] = true
		}
		for _, f := range needed {
			if failedSet[f.Path] || installOnlyIfMissing(f) {
				continue
			}
			want, err := manifestMD5(f.Hash)
			if err != nil {
				continue
			}
			if path, err := u.destination(f.Path); err == nil {
				if info, err := os.Lstat(path); err == nil {
					cache.Store(f.Path, info, want)
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if len(failed) != 0 {
		result.FailedFiles = failed
		return result, fileFailuresError("failed to download", failed)
	}
	if err := visitStaleCaseVariants(ctx, installation, files, func(dir *os.File, stale string) error {
		if err := markCachePending(); err != nil {
			return err
		}
		if err := unix.Unlinkat(int(dir.Fd()), filepath.Base(stale), 0); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return fmt.Errorf("remove stale game file %s: %w", stale, err)
		}
		result.RemovedPaths = append(result.RemovedPaths, stale)
		result.FilesUpdated = true
		if progress != nil {
			progress(Progress{Stage: "remove", Path: stale})
		}
		return nil
	}); err != nil {
		return result, err
	}
	if locale != "" {
		if err := u.validateLocalePack(locale); err != nil {
			return result, err
		}
	}
	if strings.TrimSpace(game.Realmlist) != "" {
		formatted, err := formatRealmlist(game.Realmlist)
		if err != nil {
			return result, err
		}
		realmPaths := [2]string{"Data/enUS/realmlist.wtf", localeRealmlist}
		contents := []byte(formatted)
		for _, rel := range realmPaths {
			if rel == "" {
				continue
			}
			updated, err := writeRealmlist(installation, rel, contents, markCachePending)
			if err != nil {
				return result, err
			}
			if updated {
				result.RealmlistUpdated = true
				if progress != nil {
					progress(Progress{Stage: "update", Path: rel})
				}
			}
		}
	}
	var configCVars []gameCVar
	if locale != "" {
		configCVars = append(configCVars, gameCVar{"locale", locale})
	}
	if realmName := sanitizeRealmNameCVar(game.RealmName); realmName != "" && game.Slug != DefaultGameSlug {
		configCVars = append(configCVars, gameCVar{"realmName", realmName})
	}
	if len(configCVars) > 0 {
		updated, err := writeGameCVars(installation, configCVars, false, markCachePending)
		if err != nil {
			return result, err
		}
		if updated {
			result.FilesUpdated = true
			if progress != nil {
				progress(Progress{Stage: "update", Path: "WTF/Config.wtf"})
			}
		}
	}
	if opts.ManageHD && !opts.Full && !opts.Quick {
		removed, err := disableHDPatches(installation, options, selectedOptions, markCachePending, progress)
		result.RemovedPaths = append(result.RemovedPaths, removed...)
		result.FilesUpdated = result.FilesUpdated || len(removed) > 0
		if err != nil {
			return result, err
		}
	}
	return result, nil
}

func patchPath(path string) bool {
	for _, part := range strings.Split(strings.ToLower(filepath.ToSlash(path)), "/") {
		if strings.HasPrefix(part, "patch") {
			return true
		}
	}
	return false
}

func manifestMD5(encoded string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(b) != md5.Size {
		return "", errors.New("invalid manifest checksum")
	}
	return hex.EncodeToString(b), nil
}

func (u *Updater) validateFiles(files []ManifestFile) error {
	for _, f := range files {
		if !numericFileID.MatchString(f.ID) {
			return fmt.Errorf("invalid manifest file ID for %s", f.Path)
		}
		if _, err := manifestMD5(f.Hash); err != nil {
			return fmt.Errorf("invalid manifest checksum for %s", f.Path)
		}
		clean, err := safeRelativePath(f.Path)
		if err != nil {
			return fmt.Errorf("unsafe manifest path %q", f.Path)
		}
		top, _, _ := strings.Cut(clean, "/")
		if strings.EqualFold(top, savedLoginFile) || strings.EqualFold(top, tokenFile) {
			return fmt.Errorf("manifest path %q is reserved for launcher sign-in", f.Path)
		}
		if _, err := u.destination(clean); err != nil {
			return err
		}
	}
	return nil
}

func safeRelativePath(path string) (string, error) {
	if path == "" || filepath.IsAbs(path) || strings.ContainsAny(path, "|\x00\r\n") {
		return "", errors.New("unsafe path")
	}
	path = filepath.ToSlash(path)
	for _, p := range strings.Split(path, "/") {
		if p == "" || p == "." || p == ".." {
			return "", errors.New("unsafe path")
		}
	}
	clean := filepath.Clean(filepath.FromSlash(path))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("unsafe path")
	}
	return clean, nil
}

// destination validates a path for readers. Writes use pinned directory handles.
func (u *Updater) destination(rel string) (string, error) {
	clean, err := safeRelativePath(rel)
	if err != nil {
		return "", fmt.Errorf("unsafe destination %q", rel)
	}
	root, err := filepath.Abs(u.root)
	if err != nil {
		return "", err
	}
	if info, err := os.Lstat(root); err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return "", errors.New("unsafe installation root")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	current := root
	parts := strings.Split(clean, string(filepath.Separator))
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, statErr := os.Lstat(current)
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return "", statErr
		}
		if statErr == nil && (info.Mode()&os.ModeSymlink != 0 || (i < len(parts)-1 && !info.IsDir())) {
			return "", fmt.Errorf("unsafe destination parent: %s", current)
		}
	}
	return current, nil
}

var hashFileForCheck = fileMD5

func fileMD5(ctx context.Context, path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file: %s", path)
	}
	h := md5.New()
	if _, err := io.Copy(h, contextReader{ctx: ctx, reader: f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (u *Updater) verify(ctx context.Context, files []ManifestFile, result UpdateResult, progress ProgressFunc) (UpdateResult, error) {
	cache := loadHashCache(u.root)
	defer cache.Save()
	type verifyOutcome struct {
		issue  string
		detail string
	}
	outcomes := make([]verifyOutcome, len(files))
	workers := min(4, max(1, runtime.GOMAXPROCS(0)), len(files))
	jobsCh := make(chan int, len(files))
	for i := range files {
		jobsCh <- i
	}
	close(jobsCh)
	var progressMu sync.Mutex
	done := make([]bool, len(files))
	nextEmit := 0
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobsCh {
				if ctx.Err() != nil {
					return
				}
				f := files[idx]
				var got string
				path, err := u.destination(f.Path)
				if err == nil {
					got, err = hashFileForCheck(ctx, path)
				}
				if ctx.Err() != nil {
					return
				}
				want, _ := manifestMD5(f.Hash)
				var issue, detail string
				switch {
				case errors.Is(err, os.ErrNotExist):
					issue, detail = "missing", "file is missing"
					cache.Delete(f.Path)
				case err != nil:
					issue, detail = "unreadable", err.Error()
				case !installOnlyIfMissing(f) && got != want:
					issue, detail = "mismatch", "checksum mismatch"
					if info, statErr := os.Lstat(path); statErr == nil {
						cache.Store(f.Path, info, got)
					}
				default:
					if !installOnlyIfMissing(f) {
						if info, statErr := os.Lstat(path); statErr == nil {
							cache.Store(f.Path, info, got)
						}
					}
				}
				outcomes[idx] = verifyOutcome{issue: issue, detail: detail}
				if progress != nil {
					progressMu.Lock()
					done[idx] = true
					for nextEmit < len(files) && done[nextEmit] {
						emitted := files[nextEmit]
						o := outcomes[nextEmit]
						progress(Progress{Stage: "verify", Path: emitted.Path, Current: nextEmit + 1, Total: len(files), Issue: o.issue, Message: o.detail})
						nextEmit++
					}
					progressMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	var bad []FileFailure
	for i, f := range files {
		o := outcomes[i]
		result.Checked++
		switch o.issue {
		case "missing":
			result.Missing++
		case "unreadable", "mismatch":
			result.Mismatched++
		default:
			result.Current++
		}
		if o.issue != "" {
			bad = append(bad, FileFailure{Path: f.Path, Reason: o.detail})
		}
	}
	var verifyErr error
	if len(bad) != 0 {
		result.FailedFiles = bad
		verifyErr = fileFailuresError("verification failed", bad)
	}
	if progress != nil {
		installation, err := openInstallation(u.root)
		if err != nil {
			return result, errors.Join(verifyErr, err)
		}
		defer installation.Close()
		err = visitStaleCaseVariants(ctx, installation, files, func(_ *os.File, stale string) error {
			progress(Progress{Stage: "stale", Message: "case-only stale file", Path: stale})
			return nil
		})
		return result, errors.Join(verifyErr, err)
	}
	return result, verifyErr
}

func fileFailuresError(summary string, failed []FileFailure) error {
	var report strings.Builder
	report.WriteString(summary)
	report.WriteString(":")
	for _, file := range failed {
		report.WriteByte('\n')
		report.WriteString(file.Path)
		report.WriteString(": ")
		report.WriteString(file.Reason)
	}
	return errors.New(report.String())
}

func downloadCause(err error) string {
	var status *HTTPError
	if errors.As(err, &status) {
		// The response message may include a signed URL. Only report the status.
		return strings.TrimSpace(fmt.Sprintf("HTTP %d %s", status.StatusCode, http.StatusText(status.StatusCode)))
	}
	var request *url.Error
	if errors.As(err, &request) {
		if request.Timeout() {
			return "network request timed out"
		}
		return "network request failed"
	}
	return err.Error()
}

type downloadJob struct {
	file ManifestFile
	url  string
}
type downloadResult struct {
	job downloadJob
	err error
}

func formatRealmlist(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.EqualFold(trimmed, "set realmlist") {
		return "", errors.New("manifest realmlist is invalid")
	}
	if len(trimmed) >= len("set realmlist ") && strings.EqualFold(trimmed[:len("set realmlist ")], "set realmlist ") {
		trimmed = strings.TrimSpace(trimmed[len("set realmlist "):])
	}
	if trimmed == "" || strings.ContainsFunc(trimmed, unicode.IsControl) {
		return "", errors.New("manifest realmlist is invalid")
	}
	return "set realmlist " + trimmed + "\n", nil
}

func (u *Updater) downloadLink(ctx context.Context, token string, f ManifestFile) (downloadJob, error) {
	const maxLinkAttempts = 4
	var lastErr error
	for attempt := 0; attempt < maxLinkAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return downloadJob{file: f}, err
		}
		raw, err := u.api.DownloadURL(ctx, token, f.ID)
		if err == nil {
			err = validHTTPS(raw)
		}
		if err == nil {
			return downloadJob{file: f, url: raw}, nil
		}
		lastErr = err
		if !retryableLinkError(ctx, err) || attempt == maxLinkAttempts-1 {
			break
		}
		if err := u.waitRetry(ctx, attempt, err); err != nil {
			return downloadJob{file: f}, err
		}
	}
	return downloadJob{file: f}, lastErr
}

func retryableLinkError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || unauthorized(err) {
		return false
	}
	var status *HTTPError
	if errors.As(err, &status) {
		return status.StatusCode == http.StatusRequestTimeout ||
			status.StatusCode == http.StatusTooManyRequests ||
			(status.StatusCode >= 500 && status.StatusCode < 600)
	}
	var netErr net.Error
	var urlErr *url.Error
	if errors.As(err, &netErr) || errors.As(err, &urlErr) {
		return true
	}
	msg := err.Error()
	return msg == "API request timed out" || msg == "API request failed"
}

func (u *Updater) waitRetry(ctx context.Context, attempt int, err error) error {
	delay := min(250*time.Millisecond*time.Duration(1<<attempt), 5*time.Second)
	var status *HTTPError
	if u.retryDelay != nil {
		delay = u.retryDelay(attempt)
	} else if errors.As(err, &status) && status.RetryAfter > delay {
		delay = min(status.RetryAfter, maxRetryAfter)
	}
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (u *Updater) downloadFiles(ctx context.Context, installation *os.Root, files []ManifestFile, token string, beforeWrite func() error, progress ProgressFunc) ([]FileFailure, string) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	results := make(chan downloadResult, len(files))
	for _, f := range files {
		wg.Add(1)
		go func(f ManifestFile) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			job, err := u.downloadLink(ctx, token, f)
			results <- downloadResult{job: job, err: err}
		}(f)
	}
	wg.Wait()
	close(results)
	var downloadJobs []downloadJob
	var authJobs []downloadResult
	var failed []FileFailure
	failLink := func(path string, err error) {
		failed = append(failed, FileFailure{Path: path, Reason: "request download link: " + downloadCause(err)})
	}
	for r := range results {
		switch {
		case r.err == nil:
			downloadJobs = append(downloadJobs, r.job)
		case unauthorized(r.err):
			authJobs = append(authJobs, r)
		default:
			failLink(r.job.file.Path, r.err)
		}
	}
	if len(authJobs) > 0 {
		if u.auth == nil {
			for _, r := range authJobs {
				failLink(r.job.file.Path, r.err)
			}
		} else {
			renewed, _, err := u.auth.Refresh(ctx)
			if err != nil || renewed == "" {
				if err == nil {
					err = errors.New("no session token returned")
				}
				reason := "renew sign-in: " + downloadCause(err)
				for _, r := range authJobs {
					failed = append(failed, FileFailure{Path: r.job.file.Path, Reason: reason})
				}
			} else {
				token = renewed
				for _, r := range authJobs {
					job, err := u.downloadLink(ctx, token, r.job.file)
					if err != nil {
						failLink(r.job.file.Path, err)
						continue
					}
					downloadJobs = append(downloadJobs, job)
				}
			}
		}
	}
	failed = append(failed, u.transfer(ctx, installation, downloadJobs, token, beforeWrite, progress)...)
	slices.SortFunc(failed, func(a, b FileFailure) int { return strings.Compare(a.Path, b.Path) })
	return failed, token
}

func validHTTPS(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(raw, "\r\n\x00") {
		return errors.New("refusing invalid or non-HTTPS download URL")
	}
	return nil
}

func retryableDownloadError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	var status *HTTPError
	if errors.As(err, &status) {
		switch status.StatusCode {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusGone:
			return false
		}
	}
	return true
}

func (u *Updater) transfer(ctx context.Context, installation *os.Root, jobs []downloadJob, token string, beforeWrite func() error, progress ProgressFunc) []FileFailure {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	var mu sync.Mutex
	var failed []FileFailure
	var progressMu sync.Mutex
	completed := 0
	activeBytes := make([]int64, len(jobs))
	activeTotal := make([]int64, len(jobs))
	done := make([]bool, len(jobs))
	snapshot := func() (bytesCurrent, bytesTotal int64, fraction float64) {
		var sumFrac float64
		for i := range jobs {
			bytesCurrent += activeBytes[i]
			bytesTotal += activeTotal[i]
			if done[i] {
				sumFrac += 1
			} else if activeTotal[i] > 0 {
				sumFrac += min(1.0, float64(activeBytes[i])/float64(activeTotal[i]))
			}
		}
		if len(jobs) > 0 {
			fraction = sumFrac / float64(len(jobs))
		}
		return bytesCurrent, bytesTotal, fraction
	}
	for jobIdx, job := range jobs {
		wg.Add(1)
		go func(idx int, job downloadJob) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			parent := filepath.Dir(job.file.Path)
			dir, err := openUpdateDir(installation, parent, unix.O_PATH, true)
			if err == nil {
				defer dir.Close()
				refreshedLink := false
				const maxTransferAttempts = 4
				for attempt := 0; attempt < maxTransferAttempts; attempt++ {
					if ctx.Err() != nil {
						err = ctx.Err()
						break
					}
					if progress != nil {
						progressMu.Lock()
						activeBytes[idx] = 0
						activeTotal[idx] = 0
						progressMu.Unlock()
					}
					var onBytes func(written, total int64)
					if progress != nil {
						onBytes = func(written, total int64) {
							progressMu.Lock()
							activeBytes[idx] = written
							if total > 0 {
								activeTotal[idx] = total
							}
							bytesCurrent, bytesTotal, fraction := snapshot()
							progress(Progress{
								Stage:        "download_progress",
								Path:         job.file.Path,
								Current:      completed,
								Total:        len(jobs),
								BytesCurrent: bytesCurrent,
								BytesTotal:   bytesTotal,
								Fraction:     fraction,
							})
							progressMu.Unlock()
						}
					}
					err = downloadAtomic(ctx, u.api, job.url, dir, filepath.Base(job.file.Path), job.file.Hash, beforeWrite, onBytes)
					if err == nil {
						err = checkUpdateDirectory(installation, parent, dir)
						break
					}
					if !retryableDownloadError(ctx, err) || attempt == maxTransferAttempts-1 {
						break
					}
					if unauthorized(err) && !refreshedLink {
						refreshedLink = true
						if fresh, linkErr := u.downloadLink(ctx, token, job.file); linkErr == nil {
							job.url = fresh.url
						}
					}
					if waitErr := u.waitRetry(ctx, attempt, err); waitErr != nil {
						err = waitErr
						break
					}
				}
			}
			if err != nil {
				reason := downloadCause(err)
				mu.Lock()
				failed = append(failed, FileFailure{Path: job.file.Path, Reason: reason})
				mu.Unlock()
			} else if progress != nil {
				progressMu.Lock()
				done[idx] = true
				completed++
				bytesCurrent, bytesTotal, fraction := snapshot()
				progress(Progress{
					Stage:        "download",
					Path:         job.file.Path,
					Current:      completed,
					Total:        len(jobs),
					BytesCurrent: bytesCurrent,
					BytesTotal:   bytesTotal,
					Fraction:     fraction,
				})
				progressMu.Unlock()
			}
		}(jobIdx, job)
	}
	wg.Wait()
	return failed
}

type downloadMeterWriter struct {
	dst        io.Writer
	hash       io.Writer
	written    int64
	total      int64
	lastReport time.Time
	onBytes    func(written, total int64)
}

func (w *downloadMeterWriter) SetContentLength(n int64) {
	w.total = n
	if w.onBytes != nil {
		w.lastReport = time.Now()
		w.onBytes(w.written, w.total)
	}
}

func (w *downloadMeterWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if n > 0 {
		_, _ = w.hash.Write(p[:n])
		w.written += int64(n)
		if w.onBytes != nil {
			now := time.Now()
			if w.lastReport.IsZero() || now.Sub(w.lastReport) >= 80*time.Millisecond {
				w.lastReport = now
				w.onBytes(w.written, w.total)
			}
		}
	}
	return n, err
}

func downloadAtomic(ctx context.Context, api API, rawURL string, dir *os.File, name, encodedHash string, beforeWrite func() error, onBytes func(written, total int64)) error {
	if err := validHTTPS(rawURL); err != nil {
		return err
	}
	want, err := manifestMD5(encodedHash)
	if err != nil {
		return err
	}
	return commitUpdateFile(dir, name, func(dst io.Writer) error {
		hash := md5.New()
		meter := &downloadMeterWriter{dst: dst, hash: hash, onBytes: onBytes}
		if err := api.Download(ctx, rawURL, meter); err != nil {
			return err
		}
		if hex.EncodeToString(hash.Sum(nil)) != want {
			return errors.New("download checksum mismatch")
		}
		if onBytes != nil && meter.written > 0 {
			onBytes(meter.written, max(meter.total, meter.written))
		}
		return nil
	}, beforeWrite)
}

func writeRealmlist(root *os.Root, rel string, contents []byte, beforeWrite func() error) (bool, error) {
	dir, err := openUpdateDir(root, filepath.Dir(rel), unix.O_PATH, true)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	name := filepath.Base(rel)
	old, err := readUpdateBytes(dir, name)
	if err == nil && bytes.Equal(old, contents) {
		return false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := writeUpdateBytes(dir, name, contents, beforeWrite); err != nil {
		return false, err
	}
	return true, nil
}

func clearCache(installation *os.Root, progress ProgressFunc) ([]string, error) {
	cache, err := openUpdateDir(installation, "Cache", os.O_RDONLY, true)
	if err != nil {
		return nil, err
	}
	defer cache.Close()
	var removed []string
	if err := removeCacheFiles(cache, "Cache", &removed, progress); err != nil {
		return removed, err
	}
	fd, err := unix.Openat(int(cache.Fd()), "invalid", os.O_CREATE|os.O_WRONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0644)
	if err != nil {
		return removed, &os.PathError{Op: "write cache marker", Path: "Cache/invalid", Err: err}
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return removed, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return removed, errors.New("unsafe game cache marker")
	}
	return removed, nil
}

func removeCacheFiles(dir *os.File, relative string, removed *[]string, progress ProgressFunc) error {
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return err
	}
	slices.Sort(names)
	parent := int(dir.Fd())
	for _, name := range names {
		path := filepath.Join(relative, name)
		var entry unix.Stat_t
		if err := unix.Fstatat(parent, name, &entry, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return &os.PathError{Op: "inspect game cache", Path: path, Err: err}
		}
		switch entry.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			fd, err := unix.Openat(parent, name, updateDirectoryFlags|unix.O_CLOEXEC, 0)
			if err != nil {
				return &os.PathError{Op: "open game cache", Path: path, Err: err}
			}
			child := os.NewFile(uintptr(fd), path)
			err = removeCacheFiles(child, path, removed, progress)
			child.Close()
			if err != nil {
				return err
			}
		case unix.S_IFREG:
			if !strings.EqualFold(filepath.Ext(name), ".wdb") {
				continue
			}
			if err := unix.Unlinkat(parent, name, 0); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return &os.PathError{Op: "remove cached game data", Path: path, Err: err}
			}
			*removed = append(*removed, path)
			if progress != nil {
				progress(Progress{Stage: "remove", Path: path})
			}
		}
	}
	return nil
}

func AvailableGameOptions(manifest Manifest, gameSlug string) []GameOption {
	bySlug := make(map[string]*GameOption)
	add := func(file ManifestFile) {
		if file.OptionSlug == nil {
			return
		}
		option := bySlug[*file.OptionSlug]
		if option == nil {
			option = &GameOption{Slug: *file.OptionSlug, Kind: "other"}
			bySlug[*file.OptionSlug] = option
		}
		option.Paths = append(option.Paths, file.Path)
		switch strings.ToLower(filepath.ToSlash(file.Path)) {
		case "data/patch-h.mpq":
			option.Kind = "hd-characters"
		case "data/patch-g.mpq":
			option.Kind = "hd-creatures"
		}
		parts := strings.Split(filepath.ToSlash(file.Path), "/")
		if len(parts) > 1 && strings.EqualFold(parts[0], "Data") {
			switch strings.ToLower(parts[1]) {
			case "enus":
				option.Kind, option.Locale = "language", "enUS"
			case "frfr":
				option.Kind, option.Locale = "language", "frFR"
			case "dede":
				option.Kind, option.Locale = "language", "deDE"
			case "eses":
				option.Kind, option.Locale = "language", "esES"
			}
		}
	}
	for _, file := range manifest.Data.Common.Files {
		add(file)
	}
	for i := range manifest.Data.Games {
		if manifest.Data.Games[i].Slug == gameSlug {
			gameFiles, err := resolveGameFiles(manifest, &manifest.Data.Games[i])
			if err == nil {
				for _, file := range gameFiles {
					add(file)
				}
			}
		}
	}
	options := make([]GameOption, 0, len(bySlug))
	for _, option := range bySlug {
		options = append(options, *option)
	}
	sort.Slice(options, func(i, j int) bool { return options[i].Slug < options[j].Slug })
	return options
}

func installOnlyIfMissing(f ManifestFile) bool {
	return strings.EqualFold(strings.TrimSpace(f.UpdatePolicy), "install_only_if_missing")
}

func sanitizeRealmNameCVar(raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > 128 || strings.ContainsAny(name, `"\`) || strings.ContainsFunc(name, unicode.IsControl) {
		return ""
	}
	return name
}

func resolveGameFiles(manifest Manifest, game *Game) ([]ManifestFile, error) {
	if game == nil {
		return nil, nil
	}
	sourceSlug := strings.TrimSpace(game.FileSourceSlug)
	if sourceSlug == "" || sourceSlug == game.Slug {
		return game.Files, nil
	}
	bySlug := make(map[string]*Game, len(manifest.Data.Games))
	for i := range manifest.Data.Games {
		bySlug[manifest.Data.Games[i].Slug] = &manifest.Data.Games[i]
	}
	visited := map[string]bool{game.Slug: true}
	var chain []*Game
	cur := game
	for {
		nextSlug := strings.TrimSpace(cur.FileSourceSlug)
		if nextSlug == "" || nextSlug == cur.Slug {
			break
		}
		if visited[nextSlug] {
			return nil, fmt.Errorf("file_source_slug cycle involving %q", nextSlug)
		}
		visited[nextSlug] = true
		source := bySlug[nextSlug]
		if source == nil {
			return nil, fmt.Errorf("file source game %q not found in manifest", nextSlug)
		}
		chain = append(chain, source)
		cur = source
	}
	// Apply base files first (deepest source -> immediate source -> game), letting child override matching paths.
	layers := make([][]ManifestFile, 0, len(chain)+1)
	for i := len(chain) - 1; i >= 0; i-- {
		layers = append(layers, chain[i].Files)
	}
	layers = append(layers, game.Files)
	var merged []ManifestFile
	indexByPath := make(map[string]int)
	for _, layer := range layers {
		for _, f := range layer {
			key := strings.ToLower(filepath.ToSlash(f.Path))
			if idx, exists := indexByPath[key]; exists {
				merged[idx] = f
			} else {
				indexByPath[key] = len(merged)
				merged = append(merged, f)
			}
		}
	}
	return merged, nil
}
func hasGameOption(options []GameOption, kind string) bool {
	for _, option := range options {
		if option.Kind == kind {
			return true
		}
	}
	return false
}

func (u *Updater) validateLocalePack(locale string) error {
	rel := filepath.Join("Data", locale)
	path, err := u.destination(rel)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return fmt.Errorf("game language pack is missing under %s", rel)
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.EqualFold(filepath.Ext(entry.Name()), ".mpq") {
			return nil
		}
	}
	return fmt.Errorf("no game language files (*.MPQ) found under %s", rel)
}

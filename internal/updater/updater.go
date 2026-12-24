package updater

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EnvWaitPID passes the replaced process PID to the relaunched binary so it can
// wait briefly before cleaning up any Windows ".old" backup executable.
const EnvWaitPID = "REAPERS_HELPER_WAIT_PID"

const (
	defaultStartupDelay        = 3 * time.Second
	defaultRestartDelay        = 300 * time.Millisecond
	defaultManualCheckDebounce = 5 * time.Second
)

// Status describes the current update check and installation state exposed to the UI.
type Status struct {
	State          string `json:"state"`
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion,omitempty"`
	ReleaseURL     string `json:"releaseUrl,omitempty"`
	StoreManaged   bool   `json:"storeManaged,omitempty"`
	StoreURL       string `json:"storeUrl,omitempty"`
	LastCheckAt    string `json:"lastCheckAt,omitempty"`
	NextCheckAt    string `json:"nextCheckAt,omitempty"`
	Message        string `json:"message,omitempty"`
	Error          string `json:"error,omitempty"`
}

type pendingUpdate struct {
	tagName     string
	releaseURL  string
	assetName   string
	assetURL    string
	checksumURL string
	sigURL      string
}

// Options configures an Updater.
type Options struct {
	Enabled             bool
	Repo                string
	CurrentVersion      string
	StoreManaged        *bool
	StoreProductID      string
	CheckInterval       time.Duration
	ManualCheckDebounce time.Duration
	StartupDelay        time.Duration
	RestartDelay        time.Duration
	StatePath           string
	APIBaseURL          string
	AllowLoopbackHTTP   bool
	// ReleasePublicKey overrides the embedded release signing key (tests only).
	ReleasePublicKey ed25519.PublicKey
	HTTPClient       *http.Client
	GOOS             string
	GOARCH           string
	ExePath          string
	Args             []string
	Now              func() time.Time
	OnStatus         func(Status)
	OnRestart        func()
	ReplaceFn        func(targetPath, stagedPath string) (string, error)
	RelaunchFn       func(exePath string, args []string, waitPID int) error
}

// Updater checks GitHub Releases at most once per CheckInterval (default 4h) and
// notifies the UI when a newer release is available. Downloading, SHA-256 verification,
// binary replacement, and relaunching only occur when ApplyUpdate is explicitly invoked.
type Updater struct {
	opts           Options
	client         *http.Client
	now            func() time.Time
	manualDebounce time.Duration
	storeManaged   bool
	replaceFn      func(targetPath, stagedPath string) (string, error)
	relaunchFn     func(exePath string, args []string, waitPID int) error

	mu                sync.Mutex
	inFlight          bool
	lastManualCheckAt time.Time
	pending           *pendingUpdate
	status            Status
	onStatus          func(Status)
	onRestart         func()
}

// HandleStartupHandoff waits for an exiting predecessor process (when relaunched
// after a self-update) and deletes any leftover ".old" backup binary.
func HandleStartupHandoff() {
	if rawPID := strings.TrimSpace(os.Getenv(EnvWaitPID)); rawPID != "" {
		_ = os.Unsetenv(EnvWaitPID)
		if pid, err := strconv.Atoi(rawPID); err == nil && pid > 0 && pid != os.Getpid() {
			waitForPIDExit(pid, 10*time.Second)
		}
	}
	CleanupStaleBackup("")
}

// CleanupStaleBackup removes "<exePath>.old" if present, retrying briefly in case
// the previous process is still releasing its file lock on Windows.
func CleanupStaleBackup(exeOverride string) {
	exePath, err := resolveExecutablePath(exeOverride)
	if err != nil {
		return
	}
	backupPath := exePath + ".old"
	if _, err := os.Stat(backupPath); errors.Is(err, os.ErrNotExist) {
		return
	}
	for i := 0; i < 5; i++ {
		if err := os.Remove(backupPath); err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// New constructs an Updater with production defaults for unset options.
func New(opts Options) *Updater {
	if opts.CheckInterval <= 0 {
		opts.CheckInterval = 4 * time.Hour
	}
	if opts.ManualCheckDebounce <= 0 {
		opts.ManualCheckDebounce = defaultManualCheckDebounce
	}
	if opts.StartupDelay < 0 {
		opts.StartupDelay = 0
	} else if opts.StartupDelay == 0 {
		opts.StartupDelay = defaultStartupDelay
	}
	if opts.RestartDelay < 0 {
		opts.RestartDelay = 0
	} else if opts.RestartDelay == 0 {
		opts.RestartDelay = defaultRestartDelay
	}
	if opts.StatePath == "" {
		opts.StatePath = DefaultStatePath()
	}
	if opts.APIBaseURL == "" {
		opts.APIBaseURL = defaultGitHubAPIBase
	}
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.GOARCH == "" {
		opts.GOARCH = runtime.GOARCH
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.ReleasePublicKey == nil {
		opts.ReleasePublicKey = embeddedReleasePublicKey()
	}
	if opts.ReplaceFn == nil {
		opts.ReplaceFn = replaceExecutable
	}
	if opts.RelaunchFn == nil {
		opts.RelaunchFn = relaunchExecutable
	}

	storeManaged := isPackagedMSIX()
	if opts.StoreManaged != nil {
		storeManaged = *opts.StoreManaged
	}

	initialState := "idle"
	initialMsg := "Update checks enabled"
	if storeManaged {
		initialMsg = "Updates are managed by the Microsoft Store"
	}
	if !opts.Enabled {
		initialState = "disabled"
		initialMsg = "Update checks disabled"
	} else if _, err := ParseSemver(opts.CurrentVersion); err != nil {
		initialState = "disabled"
		initialMsg = "Update checks disabled for development build"
	}

	return &Updater{
		opts:           opts,
		client:         newSafeHTTPClient(opts.HTTPClient, opts.AllowLoopbackHTTP),
		now:            opts.Now,
		manualDebounce: opts.ManualCheckDebounce,
		storeManaged:   storeManaged,
		replaceFn:      opts.ReplaceFn,
		relaunchFn:     opts.RelaunchFn,
		onStatus:       opts.OnStatus,
		onRestart:      opts.OnRestart,
		status: Status{
			State:          initialState,
			CurrentVersion: opts.CurrentVersion,
			StoreManaged:   storeManaged,
			Message:        initialMsg,
		},
	}
}

// SetOnStatus installs or replaces the callback invoked whenever update status changes.
func (u *Updater) SetOnStatus(fn func(Status)) {
	u.mu.Lock()
	u.onStatus = fn
	u.mu.Unlock()
}

// SetOnRestart installs or replaces the callback invoked after a successful update relaunch.
func (u *Updater) SetOnRestart(fn func()) {
	u.mu.Lock()
	u.onRestart = fn
	u.mu.Unlock()
}

// Status returns a copy of the latest update status.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

func (u *Updater) setStatus(mut func(*Status)) {
	u.mu.Lock()
	mut(&u.status)
	snap := u.status
	cb := u.onStatus
	u.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

// Run schedules periodic GitHub Releases checks until ctx is cancelled.
// Checks never occur more frequently than CheckInterval (persisted across restarts).
func (u *Updater) Run(ctx context.Context) {
	if !u.isActive() {
		u.setStatus(func(s *Status) {
			s.State = "disabled"
		})
		return
	}

	st := loadState(u.opts.StatePath)
	now := u.now().UTC()
	delay := nextCheckDelay(now, st.LastCheckAt, u.opts.CheckInterval)
	if delay == 0 && u.opts.StartupDelay > 0 {
		delay = u.opts.StartupDelay
	}
	if !st.LastCheckAt.IsZero() {
		nextAt := now.Add(delay)
		u.setStatus(func(s *Status) {
			s.LastCheckAt = st.LastCheckAt.UTC().Format(time.RFC3339)
			s.NextCheckAt = nextAt.Format(time.RFC3339)
			if st.LastKnownVersion != "" {
				s.LatestVersion = st.LastKnownVersion
			}
		})
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			u.CheckForUpdate(ctx)
			timer.Reset(u.opts.CheckInterval)
		}
	}
}

func (u *Updater) isActive() bool {
	if !u.opts.Enabled || strings.TrimSpace(u.opts.Repo) == "" {
		return false
	}
	_, err := ParseSemver(u.opts.CurrentVersion)
	return err == nil
}

func (u *Updater) storeURL() string {
	id := strings.TrimSpace(u.opts.StoreProductID)
	if id != "" {
		return "ms-windows-store://pdp/?productid=" + id
	}
	return "ms-windows-store://downloadsandupdates"
}

func (u *Updater) releasePageURL(rel githubRelease) string {
	candidate := strings.TrimSpace(rel.HTMLURL)
	if candidate != "" && validateURL(candidate, u.opts.AllowLoopbackHTTP) == nil {
		return candidate
	}
	if strings.TrimSpace(u.opts.Repo) != "" && strings.TrimSpace(rel.TagName) != "" {
		return fmt.Sprintf("https://github.com/%s/releases/tag/%s", u.opts.Repo, rel.TagName)
	}
	return ""
}

// CheckForUpdate runs at most one GitHub Releases check per CheckInterval.
// When a newer stable release is found, it records the pending release metadata
// and sets Status.State to "available" without downloading or modifying any binary.
func (u *Updater) CheckForUpdate(ctx context.Context) {
	u.check(ctx, false)
}

// CheckForUpdateNow immediately checks GitHub Releases for the latest release,
// bypassing the periodic CheckInterval while debouncing repeated manual triggers
// for ManualCheckDebounce (default 5 seconds).
func (u *Updater) CheckForUpdateNow(ctx context.Context) Status {
	return u.check(ctx, true)
}

func (u *Updater) check(ctx context.Context, manual bool) Status {
	if manual {
		if strings.TrimSpace(u.opts.Repo) == "" {
			return u.Status()
		}
	} else if !u.isActive() {
		return u.Status()
	}

	now := u.now().UTC()
	u.mu.Lock()
	if u.inFlight {
		snap := u.status
		u.mu.Unlock()
		return snap
	}
	if manual && !u.lastManualCheckAt.IsZero() && !now.Before(u.lastManualCheckAt) && now.Sub(u.lastManualCheckAt) < u.manualDebounce {
		snap := u.status
		u.mu.Unlock()
		return snap
	}
	if manual {
		u.lastManualCheckAt = now
	}
	u.inFlight = true
	u.mu.Unlock()

	defer func() {
		u.mu.Lock()
		u.inFlight = false
		u.mu.Unlock()
	}()

	st := loadState(u.opts.StatePath)
	if !manual {
		if delay := nextCheckDelay(now, st.LastCheckAt, u.opts.CheckInterval); delay > 0 {
			u.setStatus(func(s *Status) {
				s.LastCheckAt = st.LastCheckAt.UTC().Format(time.RFC3339)
				s.NextCheckAt = now.Add(delay).Format(time.RFC3339)
			})
			return u.Status()
		}
	}

	// Persist check attempt timestamp immediately so failures/rate limits still respect the 4-hour cap.
	st.LastCheckAt = now
	if err := saveState(u.opts.StatePath, st); err != nil {
		log.Printf("WARN updater save state: %v", err)
	}

	nextCheck := now.Add(u.opts.CheckInterval).Format(time.RFC3339)
	lastCheck := now.Format(time.RFC3339)
	u.setStatus(func(s *Status) {
		s.State = "checking"
		s.LastCheckAt = lastCheck
		s.NextCheckAt = nextCheck
		s.Message = "Checking for updates…"
		s.Error = ""
	})

	etag := ""
	if st.LastCheckedVersion == u.opts.CurrentVersion {
		etag = st.ETag
	}

	res, err := fetchLatestRelease(ctx, u.client, u.opts.APIBaseURL, u.opts.Repo, u.opts.CurrentVersion, etag, u.opts.AllowLoopbackHTTP)
	if err != nil {
		log.Printf("WARN updater check release: %v", err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.Message = "Update check failed"
			s.Error = err.Error()
		})
		return u.Status()
	}

	_, curSemverErr := ParseSemver(u.opts.CurrentVersion)
	disabledMode := curSemverErr != nil || !u.opts.Enabled

	if res.notModified {
		u.setStatus(func(s *Status) {
			if disabledMode {
				s.State = "disabled"
				if st.LastKnownVersion != "" {
					s.LatestVersion = st.LastKnownVersion
					if curSemverErr != nil {
						s.Message = fmt.Sprintf("Development build (%s) — latest GitHub release is %s", u.opts.CurrentVersion, st.LastKnownVersion)
					} else {
						s.Message = fmt.Sprintf("Auto-update is disabled — latest GitHub release is %s", st.LastKnownVersion)
					}
				} else {
					s.Message = "Up to date"
				}
			} else {
				s.State = "up_to_date"
				if st.LastKnownVersion != "" {
					s.LatestVersion = st.LastKnownVersion
				}
				s.Message = "Up to date"
			}
			s.Error = ""
		})
		return u.Status()
	}

	if disabledMode {
		u.mu.Lock()
		u.pending = nil
		u.mu.Unlock()

		releaseURL := u.releasePageURL(res.release)
		st.ETag = res.etag
		st.LastCheckedVersion = u.opts.CurrentVersion
		st.LastKnownVersion = res.release.TagName
		if err := saveState(u.opts.StatePath, st); err != nil {
			log.Printf("WARN updater save state: %v", err)
		}
		u.setStatus(func(s *Status) {
			s.State = "disabled"
			s.LatestVersion = res.release.TagName
			s.ReleaseURL = releaseURL
			if curSemverErr != nil {
				s.Message = fmt.Sprintf("Development build (%s) — latest GitHub release is %s", u.opts.CurrentVersion, res.release.TagName)
			} else {
				s.Message = fmt.Sprintf("Auto-update is disabled — latest GitHub release is %s", res.release.TagName)
			}
			s.Error = ""
		})
		return u.Status()
	}

	newer, err := IsNewer(res.release.TagName, u.opts.CurrentVersion)
	if err != nil {
		log.Printf("WARN updater compare version %q vs %q: %v", res.release.TagName, u.opts.CurrentVersion, err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.Message = "Invalid release tag"
			s.Error = err.Error()
		})
		return u.Status()
	}

	if !newer {
		u.mu.Lock()
		u.pending = nil
		u.mu.Unlock()

		st.ETag = res.etag
		st.LastCheckedVersion = u.opts.CurrentVersion
		st.LastKnownVersion = res.release.TagName
		if err := saveState(u.opts.StatePath, st); err != nil {
			log.Printf("WARN updater save state: %v", err)
		}
		u.setStatus(func(s *Status) {
			s.State = "up_to_date"
			s.LatestVersion = res.release.TagName
			s.ReleaseURL = ""
			s.Message = "Up to date"
			s.Error = ""
		})
		return u.Status()
	}

	releaseURL := u.releasePageURL(res.release)

	// MSIX / Microsoft Store installs must never download or replace executables outside
	// the Store; instead, notify the user and deep-link to the Microsoft Store.
	if u.storeManaged {
		u.mu.Lock()
		u.pending = nil
		u.mu.Unlock()

		st.LastKnownVersion = res.release.TagName
		if err := saveState(u.opts.StatePath, st); err != nil {
			log.Printf("WARN updater save state: %v", err)
		}
		u.setStatus(func(s *Status) {
			s.State = "available"
			s.LatestVersion = res.release.TagName
			s.ReleaseURL = releaseURL
			s.StoreManaged = true
			s.StoreURL = u.storeURL()
			s.Message = fmt.Sprintf("A new version of Reapers Helper (%s) is available from the Microsoft Store.", res.release.TagName)
			s.Error = ""
		})
		return u.Status()
	}

	assetName := AssetName(u.opts.GOOS, u.opts.GOARCH)
	var binaryAsset, sumsAsset, sigAsset *githubAsset
	for i := range res.release.Assets {
		a := &res.release.Assets[i]
		switch a.Name {
		case assetName:
			binaryAsset = a
		case "SHA256SUMS.txt":
			sumsAsset = a
		case "SHA256SUMS.txt.sig":
			sigAsset = a
		}
	}

	if binaryAsset == nil {
		u.mu.Lock()
		u.pending = nil
		u.mu.Unlock()
		errMsg := fmt.Sprintf("release %s does not contain asset %s", res.release.TagName, assetName)
		log.Printf("WARN updater: %s", errMsg)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = res.release.TagName
			s.ReleaseURL = releaseURL
			s.Message = "Update asset unavailable for this platform"
			s.Error = errMsg
		})
		return u.Status()
	}

	if sumsAsset == nil || sigAsset == nil {
		u.mu.Lock()
		u.pending = nil
		u.mu.Unlock()
		errMsg := fmt.Sprintf("release %s has no signed SHA-256 checksum assets", res.release.TagName)
		log.Printf("WARN updater checksum %s: %s", res.release.TagName, errMsg)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = res.release.TagName
			s.ReleaseURL = releaseURL
			s.Message = "Update checksum verification failed"
			s.Error = errMsg
		})
		return u.Status()
	}

	u.mu.Lock()
	u.pending = &pendingUpdate{
		tagName:     res.release.TagName,
		releaseURL:  releaseURL,
		assetName:   assetName,
		assetURL:    binaryAsset.BrowserDownloadURL,
		checksumURL: sumsAsset.BrowserDownloadURL,
		sigURL:      sigAsset.BrowserDownloadURL,
	}
	u.mu.Unlock()

	st.LastKnownVersion = res.release.TagName
	if err := saveState(u.opts.StatePath, st); err != nil {
		log.Printf("WARN updater save state: %v", err)
	}

	u.setStatus(func(s *Status) {
		s.State = "available"
		s.LatestVersion = res.release.TagName
		s.ReleaseURL = releaseURL
		s.Message = fmt.Sprintf("Update %s available", res.release.TagName)
		s.Error = ""
	})
	return u.Status()
}

// ApplyUpdate downloads, SHA-256 verifies, stages, replaces the running executable,
// and relaunches using the pending update discovered by CheckForUpdate.
// It must only be invoked in response to explicit user confirmation.
func (u *Updater) ApplyUpdate(ctx context.Context) error {
	if !u.isActive() {
		return errors.New("updates are disabled for this build")
	}
	if u.storeManaged {
		return errors.New("updates are managed by the Microsoft Store")
	}

	u.mu.Lock()
	if u.inFlight {
		u.mu.Unlock()
		return errors.New("an update operation is already in progress")
	}
	if u.pending == nil {
		u.mu.Unlock()
		return errors.New("no update available to install")
	}
	p := *u.pending
	u.inFlight = true
	u.mu.Unlock()

	defer func() {
		u.mu.Lock()
		u.inFlight = false
		u.mu.Unlock()
	}()

	expectedSHA, shaErr := fetchChecksum(ctx, u.client, p.checksumURL, p.sigURL, p.assetName, u.opts.ReleasePublicKey, u.opts.CurrentVersion, u.opts.AllowLoopbackHTTP)
	if shaErr != nil {
		log.Printf("WARN updater checksum %s: %v", p.tagName, shaErr)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = p.tagName
			s.ReleaseURL = p.releaseURL
			s.Message = "Update checksum verification failed"
			s.Error = shaErr.Error()
		})
		return shaErr
	}

	realExePath, err := resolveExecutablePath(u.opts.ExePath)
	if err != nil {
		log.Printf("ERROR updater resolve executable: %v", err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = p.tagName
			s.ReleaseURL = p.releaseURL
			s.Message = "Unable to locate running binary"
			s.Error = err.Error()
		})
		return err
	}

	u.setStatus(func(s *Status) {
		s.State = "downloading"
		s.LatestVersion = p.tagName
		s.ReleaseURL = p.releaseURL
		s.Message = fmt.Sprintf("Downloading update %s…", p.tagName)
		s.Error = ""
	})

	stagedPath, err := downloadAndVerify(
		ctx,
		u.client,
		p.assetURL,
		expectedSHA,
		filepath.Dir(realExePath),
		u.opts.GOOS,
		u.opts.CurrentVersion,
		u.opts.AllowLoopbackHTTP,
	)
	if err != nil {
		log.Printf("ERROR updater download %s: %v", p.tagName, err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = p.tagName
			s.ReleaseURL = p.releaseURL
			s.Message = "Update download failed"
			s.Error = err.Error()
		})
		return err
	}

	u.setStatus(func(s *Status) {
		s.State = "applying"
		s.LatestVersion = p.tagName
		s.ReleaseURL = p.releaseURL
		s.Message = fmt.Sprintf("Installing update %s…", p.tagName)
		s.Error = ""
	})

	if _, err := u.replaceFn(realExePath, stagedPath); err != nil {
		_ = os.Remove(stagedPath)
		log.Printf("ERROR updater replace executable: %v", err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = p.tagName
			s.ReleaseURL = p.releaseURL
			s.Message = "Failed to replace binary"
			s.Error = err.Error()
		})
		return err
	}

	u.mu.Lock()
	u.pending = nil
	u.mu.Unlock()

	st := loadState(u.opts.StatePath)
	st.ETag = ""
	st.LastCheckedVersion = p.tagName
	st.LastKnownVersion = p.tagName
	if err := saveState(u.opts.StatePath, st); err != nil {
		log.Printf("WARN updater save state after apply: %v", err)
	}

	u.setStatus(func(s *Status) {
		s.State = "restarting"
		s.LatestVersion = p.tagName
		s.ReleaseURL = p.releaseURL
		s.Message = fmt.Sprintf("Updated to %s — restarting…", p.tagName)
		s.Error = ""
	})

	u.mu.Lock()
	restartCB := u.onRestart
	u.mu.Unlock()

	if restartCB != nil && u.opts.RestartDelay > 0 {
		select {
		case <-time.After(u.opts.RestartDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	args := u.opts.Args
	if args == nil && len(os.Args) > 1 {
		args = os.Args[1:]
	}
	if err := u.relaunchFn(realExePath, args, os.Getpid()); err != nil {
		log.Printf("ERROR updater relaunch: %v", err)
		u.setStatus(func(s *Status) {
			s.State = "updated"
			s.LatestVersion = p.tagName
			s.ReleaseURL = p.releaseURL
			s.Message = fmt.Sprintf("Updated to %s — please restart Reapers Helper.", p.tagName)
			s.Error = err.Error()
		})
		return err
	}

	if restartCB != nil {
		restartCB()
	}
	return nil
}

func mergeWaitPIDEnv(env []string, waitPID int) []string {
	prefix := EnvWaitPID + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	if waitPID > 0 {
		out = append(out, prefix+strconv.Itoa(waitPID))
	}
	return out
}

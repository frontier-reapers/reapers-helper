package updater

import (
	"context"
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
	defaultStartupDelay = 3 * time.Second
	defaultRestartDelay = 300 * time.Millisecond
)

// Status describes the current auto-update state exposed to the UI.
type Status struct {
	State          string `json:"state"`
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion,omitempty"`
	LastCheckAt    string `json:"lastCheckAt,omitempty"`
	NextCheckAt    string `json:"nextCheckAt,omitempty"`
	Message        string `json:"message,omitempty"`
	Error          string `json:"error,omitempty"`
}

// Options configures an Updater.
type Options struct {
	Enabled           bool
	Repo              string
	CurrentVersion    string
	CheckInterval     time.Duration
	StartupDelay      time.Duration
	RestartDelay      time.Duration
	StatePath         string
	APIBaseURL        string
	AllowLoopbackHTTP bool
	HTTPClient        *http.Client
	GOOS              string
	GOARCH            string
	ExePath           string
	Args              []string
	Now               func() time.Time
	OnStatus          func(Status)
	OnRestart         func()
	ReplaceFn         func(targetPath, stagedPath string) (string, error)
	RelaunchFn        func(exePath string, args []string, waitPID int) error
}

// Updater checks GitHub Releases at most once per CheckInterval (default 4h),
// downloads and SHA-256 verifies newer binaries, replaces the executable, and relaunches.
type Updater struct {
	opts       Options
	client     *http.Client
	now        func() time.Time
	replaceFn  func(targetPath, stagedPath string) (string, error)
	relaunchFn func(exePath string, args []string, waitPID int) error

	mu        sync.Mutex
	inFlight  bool
	status    Status
	onStatus  func(Status)
	onRestart func()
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
	if opts.ReplaceFn == nil {
		opts.ReplaceFn = replaceExecutable
	}
	if opts.RelaunchFn == nil {
		opts.RelaunchFn = relaunchExecutable
	}

	initialState := "idle"
	initialMsg := "Automatic updates enabled"
	if !opts.Enabled {
		initialState = "disabled"
		initialMsg = "Automatic updates disabled"
	} else if _, err := ParseSemver(opts.CurrentVersion); err != nil {
		initialState = "disabled"
		initialMsg = "Automatic updates disabled for development build"
	}

	return &Updater{
		opts:       opts,
		client:     newSafeHTTPClient(opts.HTTPClient, opts.AllowLoopbackHTTP),
		now:        opts.Now,
		replaceFn:  opts.ReplaceFn,
		relaunchFn: opts.RelaunchFn,
		onStatus:   opts.OnStatus,
		onRestart:  opts.OnRestart,
		status: Status{
			State:          initialState,
			CurrentVersion: opts.CurrentVersion,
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
			u.CheckAndUpdate(ctx)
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

// CheckAndUpdate runs at most one GitHub Releases check per CheckInterval.
// If a newer stable release exists with a matching SHA-256 verified binary,
// it atomically stages and replaces the running binary and triggers a relaunch.
func (u *Updater) CheckAndUpdate(ctx context.Context) {
	if !u.isActive() {
		return
	}

	u.mu.Lock()
	if u.inFlight {
		u.mu.Unlock()
		return
	}
	u.inFlight = true
	u.mu.Unlock()

	defer func() {
		u.mu.Lock()
		u.inFlight = false
		u.mu.Unlock()
	}()

	now := u.now().UTC()
	st := loadState(u.opts.StatePath)
	if delay := nextCheckDelay(now, st.LastCheckAt, u.opts.CheckInterval); delay > 0 {
		u.setStatus(func(s *Status) {
			s.LastCheckAt = st.LastCheckAt.UTC().Format(time.RFC3339)
			s.NextCheckAt = now.Add(delay).Format(time.RFC3339)
		})
		return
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
		return
	}

	if res.notModified {
		u.setStatus(func(s *Status) {
			s.State = "up_to_date"
			if st.LastKnownVersion != "" {
				s.LatestVersion = st.LastKnownVersion
			}
			s.Message = "Up to date"
			s.Error = ""
		})
		return
	}

	newer, err := IsNewer(res.release.TagName, u.opts.CurrentVersion)
	if err != nil {
		log.Printf("WARN updater compare version %q vs %q: %v", res.release.TagName, u.opts.CurrentVersion, err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.Message = "Invalid release tag"
			s.Error = err.Error()
		})
		return
	}

	if !newer {
		st.ETag = res.etag
		st.LastCheckedVersion = u.opts.CurrentVersion
		st.LastKnownVersion = res.release.TagName
		if err := saveState(u.opts.StatePath, st); err != nil {
			log.Printf("WARN updater save state: %v", err)
		}
		u.setStatus(func(s *Status) {
			s.State = "up_to_date"
			s.LatestVersion = res.release.TagName
			s.Message = "Up to date"
			s.Error = ""
		})
		return
	}

	assetName := AssetName(u.opts.GOOS, u.opts.GOARCH)
	var binaryAsset, perAssetSHA, sumsAsset *githubAsset
	for i := range res.release.Assets {
		a := &res.release.Assets[i]
		switch a.Name {
		case assetName:
			binaryAsset = a
		case assetName + ".sha256":
			perAssetSHA = a
		case "SHA256SUMS.txt":
			sumsAsset = a
		}
	}

	if binaryAsset == nil {
		errMsg := fmt.Sprintf("release %s does not contain asset %s", res.release.TagName, assetName)
		log.Printf("WARN updater: %s", errMsg)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = res.release.TagName
			s.Message = "Update asset unavailable for this platform"
			s.Error = errMsg
		})
		return
	}

	var expectedSHA string
	var shaErr error
	switch {
	case perAssetSHA != nil:
		expectedSHA, shaErr = fetchChecksum(ctx, u.client, perAssetSHA.BrowserDownloadURL, assetName, true, u.opts.CurrentVersion, u.opts.AllowLoopbackHTTP)
	case sumsAsset != nil:
		expectedSHA, shaErr = fetchChecksum(ctx, u.client, sumsAsset.BrowserDownloadURL, assetName, false, u.opts.CurrentVersion, u.opts.AllowLoopbackHTTP)
	default:
		shaErr = fmt.Errorf("release %s has no SHA-256 checksum asset", res.release.TagName)
	}
	if shaErr != nil {
		log.Printf("WARN updater checksum %s: %v", res.release.TagName, shaErr)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = res.release.TagName
			s.Message = "Update checksum verification failed"
			s.Error = shaErr.Error()
		})
		return
	}

	realExePath, err := resolveExecutablePath(u.opts.ExePath)
	if err != nil {
		log.Printf("ERROR updater resolve executable: %v", err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = res.release.TagName
			s.Message = "Unable to locate running binary"
			s.Error = err.Error()
		})
		return
	}

	u.setStatus(func(s *Status) {
		s.State = "downloading"
		s.LatestVersion = res.release.TagName
		s.Message = fmt.Sprintf("Downloading update %s…", res.release.TagName)
		s.Error = ""
	})

	stagedPath, err := downloadAndVerify(
		ctx,
		u.client,
		binaryAsset.BrowserDownloadURL,
		expectedSHA,
		filepath.Dir(realExePath),
		u.opts.CurrentVersion,
		u.opts.AllowLoopbackHTTP,
	)
	if err != nil {
		log.Printf("ERROR updater download %s: %v", res.release.TagName, err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = res.release.TagName
			s.Message = "Update download failed"
			s.Error = err.Error()
		})
		return
	}

	u.setStatus(func(s *Status) {
		s.State = "applying"
		s.LatestVersion = res.release.TagName
		s.Message = fmt.Sprintf("Installing update %s…", res.release.TagName)
		s.Error = ""
	})

	if _, err := u.replaceFn(realExePath, stagedPath); err != nil {
		_ = os.Remove(stagedPath)
		log.Printf("ERROR updater replace executable: %v", err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LatestVersion = res.release.TagName
			s.Message = "Failed to replace binary"
			s.Error = err.Error()
		})
		return
	}

	st.ETag = ""
	st.LastCheckedVersion = res.release.TagName
	st.LastKnownVersion = res.release.TagName
	if err := saveState(u.opts.StatePath, st); err != nil {
		log.Printf("WARN updater save state after apply: %v", err)
	}

	u.setStatus(func(s *Status) {
		s.State = "restarting"
		s.LatestVersion = res.release.TagName
		s.Message = fmt.Sprintf("Updated to %s — restarting…", res.release.TagName)
		s.Error = ""
	})

	u.mu.Lock()
	restartCB := u.onRestart
	u.mu.Unlock()

	if restartCB != nil && u.opts.RestartDelay > 0 {
		select {
		case <-time.After(u.opts.RestartDelay):
		case <-ctx.Done():
			return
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
			s.LatestVersion = res.release.TagName
			s.Message = fmt.Sprintf("Updated to %s — please restart Reapers Helper.", res.release.TagName)
			s.Error = err.Error()
		})
		return
	}

	if restartCB != nil {
		restartCB()
	}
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

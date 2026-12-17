package config

import (
	"fmt"
	"time"
)

// Limits for user-configurable settings.
const (
	DefaultFitCheckMinutes      = 10
	MinFitCheckMinutes          = 1
	MaxFitCheckMinutes          = 240
	DefaultSitrepRefreshSeconds = 60
	MinSitrepRefreshSeconds     = 60
	MaxSitrepRefreshSeconds     = 3600
	MaxSyncIntervalSeconds      = 600
)

// Settings are the user-editable options persisted in preferences.json.
type Settings struct {
	// FitPromptEnabled shows a banner when the current ship fit is not on Reapers Arsenal.
	FitPromptEnabled bool `json:"fitPromptEnabled"`
	// FitCheckMinutes is how often the current fit is compared with Reapers Arsenal.
	FitCheckMinutes int `json:"fitCheckMinutes"`
	// SitrepRefreshSeconds is the minimum time between SITREP pre-fill GhostProtocol reads.
	SitrepRefreshSeconds int `json:"sitrepRefreshSeconds"`
	// SyncIntervalSeconds is the background sync cadence while the game client is running.
	SyncIntervalSeconds int `json:"syncIntervalSeconds"`
	// MinimizeToTray hides the window to the system tray instead of exiting when it is closed.
	MinimizeToTray bool `json:"minimizeToTray"`
}

// DefaultSettings derives defaults from the process configuration (environment overrides included).
func DefaultSettings(cfg Config) Settings {
	sync := int(cfg.PollInterval / time.Second)
	if sync <= 0 {
		sync = int(DefaultPollInterval / time.Second)
	}
	return Settings{
		FitPromptEnabled:     true,
		FitCheckMinutes:      DefaultFitCheckMinutes,
		SitrepRefreshSeconds: DefaultSitrepRefreshSeconds,
		SyncIntervalSeconds:  sync,
		MinimizeToTray:       cfg.MinimizeToTray,
	}
}

// Validate reports the first out-of-range value.
func (s Settings) Validate() error {
	switch {
	case s.FitCheckMinutes < MinFitCheckMinutes || s.FitCheckMinutes > MaxFitCheckMinutes:
		return fmt.Errorf("fit check interval must be between %d and %d minutes", MinFitCheckMinutes, MaxFitCheckMinutes)
	case s.SitrepRefreshSeconds < MinSitrepRefreshSeconds || s.SitrepRefreshSeconds > MaxSitrepRefreshSeconds:
		return fmt.Errorf("SITREP refresh must be between %d and %d seconds", MinSitrepRefreshSeconds, MaxSitrepRefreshSeconds)
	case s.SyncIntervalSeconds < int(MinPollInterval/time.Second) || s.SyncIntervalSeconds > MaxSyncIntervalSeconds:
		return fmt.Errorf("sync interval must be between %d and %d seconds", int(MinPollInterval/time.Second), MaxSyncIntervalSeconds)
	}
	return nil
}

// FitCheckInterval returns the fit comparison cadence.
func (s Settings) FitCheckInterval() time.Duration {
	return time.Duration(s.FitCheckMinutes) * time.Minute
}

// SitrepRefreshInterval returns the SITREP pre-fill read cadence.
func (s Settings) SitrepRefreshInterval() time.Duration {
	return time.Duration(s.SitrepRefreshSeconds) * time.Second
}

// SyncInterval returns the background sync cadence.
func (s Settings) SyncInterval() time.Duration {
	return time.Duration(s.SyncIntervalSeconds) * time.Second
}

// EffectiveSettings returns the stored settings, or defaults when none are stored or they are invalid.
func (p Preferences) EffectiveSettings(cfg Config) Settings {
	if p.Settings != nil && p.Settings.Validate() == nil {
		return *p.Settings
	}
	return DefaultSettings(cfg)
}

// WindowState is the last known main window geometry.
type WindowState struct {
	X         int  `json:"x"`
	Y         int  `json:"y"`
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Maximised bool `json:"maximised,omitempty"`
}

// Window size limits (match the Wails window minimums).
const (
	MinWindowWidth  = 380
	MinWindowHeight = 280
	MaxWindowSize   = 10000
)

// Usable reports whether the stored size can be restored.
func (w WindowState) Usable() bool {
	return w.Width >= MinWindowWidth && w.Height >= MinWindowHeight &&
		w.Width <= MaxWindowSize && w.Height <= MaxWindowSize
}

// MaxDismissedFits bounds the remembered "don't ask again" fit fingerprints.
const MaxDismissedFits = 200

// DismissFit remembers a fit fingerprint, evicting the oldest beyond MaxDismissedFits.
func (p *Preferences) DismissFit(fingerprint string) {
	if fingerprint == "" || p.IsFitDismissed(fingerprint) {
		return
	}
	p.DismissedFits = append(p.DismissedFits, fingerprint)
	if over := len(p.DismissedFits) - MaxDismissedFits; over > 0 {
		p.DismissedFits = append([]string(nil), p.DismissedFits[over:]...)
	}
}

// IsFitDismissed reports whether the user chose not to be asked about this fit again.
func (p Preferences) IsFitDismissed(fingerprint string) bool {
	for _, f := range p.DismissedFits {
		if f == fingerprint {
			return true
		}
	}
	return false
}

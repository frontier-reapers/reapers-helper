package config

import (
	"fmt"
	"time"
)

// Limits for user-configurable settings.
const (
	DefaultSitrepRefreshSeconds = 60
	MinSitrepRefreshSeconds     = 60
	MaxSitrepRefreshSeconds     = 3600
	MaxSyncIntervalSeconds      = 600
)

// Settings are the user-editable options persisted in preferences.json.
type Settings struct {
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
		SitrepRefreshSeconds: DefaultSitrepRefreshSeconds,
		SyncIntervalSeconds:  sync,
		MinimizeToTray:       cfg.MinimizeToTray,
	}
}

// Validate reports the first out-of-range value.
func (s Settings) Validate() error {
	switch {
	case s.SitrepRefreshSeconds < MinSitrepRefreshSeconds || s.SitrepRefreshSeconds > MaxSitrepRefreshSeconds:
		return fmt.Errorf("SITREP refresh must be between %d and %d seconds", MinSitrepRefreshSeconds, MaxSitrepRefreshSeconds)
	case s.SyncIntervalSeconds < int(MinPollInterval/time.Second) || s.SyncIntervalSeconds > MaxSyncIntervalSeconds:
		return fmt.Errorf("sync interval must be between %d and %d seconds", int(MinPollInterval/time.Second), MaxSyncIntervalSeconds)
	}
	return nil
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

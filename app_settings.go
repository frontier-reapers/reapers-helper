package main

import (
	"fmt"
	"log"

	"github.com/frontier-reapers/reapers-helper/internal/config"
)

// SettingsView is returned to the Settings window.
type SettingsView struct {
	Settings config.Settings `json:"settings"`
	Defaults config.Settings `json:"defaults"`
	Path     string          `json:"path"`
}

// settings returns the effective user settings.
func (a *App) settings() config.Settings {
	a.prefsMu.Lock()
	defer a.prefsMu.Unlock()
	return a.prefs.EffectiveSettings(a.cfg)
}

// GetSettings returns the current settings, the defaults and where they are stored.
func (a *App) GetSettings() SettingsView {
	return SettingsView{Settings: a.settings(), Defaults: config.DefaultSettings(a.cfg), Path: a.prefsPath}
}

// SaveSettings validates, persists and applies new settings.
func (a *App) SaveSettings(s config.Settings) (AppState, error) {
	if err := s.Validate(); err != nil {
		return a.GetState(), err
	}
	return a.storeSettings(s)
}

// ResetSettings restores the default settings.
func (a *App) ResetSettings() (AppState, error) {
	return a.storeSettings(config.DefaultSettings(a.cfg))
}

func (a *App) storeSettings(s config.Settings) (AppState, error) {
	a.prefsMu.Lock()
	prev := a.prefs
	next := s
	a.prefs.Settings = &next
	err := config.SavePreferences(a.prefsPath, a.prefs)
	if err != nil {
		a.prefs = prev
	}
	a.prefsMu.Unlock()
	if err != nil {
		log.Printf("ERROR save settings %q: %v", a.prefsPath, err)
		return a.GetState(), fmt.Errorf("save settings: %w", err)
	}
	a.applySettings(s)
	a.emitState()
	return a.GetState(), nil
}

// applySettings pushes settings into the running components.
func (a *App) applySettings(s config.Settings) {
	a.sync.SetPollInterval(s.SyncInterval())
	if a.prefill != nil {
		a.prefill.SetMinInterval(s.SitrepRefreshInterval())
	}
}

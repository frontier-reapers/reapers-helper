// Package toast is a minimal no-op replacement for git.sr.ht/~jackmordaunt/go-toast/v2.
//
// Reapers Helper does not use OS toast notifications. Replacing go-toast removes its
// PowerShell fallback code ("PowerShell -ExecutionPolicy Bypass -File *.ps1") and
// embedded PowerShell template from Windows binaries, avoiding static AV heuristics.
package toast

import "git.sr.ht/~jackmordaunt/go-toast/v2/wintoast"

// AppData mirrors go-toast's application registration metadata.
type AppData = wintoast.AppData

// UserData mirrors go-toast's notification input key/value pair.
type UserData = wintoast.UserData

// ActivationType mirrors go-toast's activation type string.
type ActivationType = string

const (
	Foreground ActivationType = "foreground"
)

type toastDuration = string

const (
	Short toastDuration = "short"
)

type toastAudio = string

const (
	Default toastAudio = "ms-winsoundevent:Notification.Default"
)

// Input mirrors go-toast's toast input field.
type Input struct {
	ID          string
	Placeholder string
}

// Action mirrors go-toast's toast action button.
type Action struct {
	Content   string
	Arguments string
	InputID   string
}

// Notification mirrors the subset of go-toast's Notification struct used by Wails.
type Notification struct {
	AppID               string
	Title               string
	Body                string
	ActivationType      ActivationType
	ActivationArguments string
	Inputs              []Input
	Actions             []Action
	Audio               toastAudio
	Duration            toastDuration
}

// SetAppData is a no-op because OS toast notifications are disabled.
func SetAppData(AppData) error {
	return nil
}

// SetActivationCallback is a no-op because OS toast notifications are disabled.
func SetActivationCallback(func(args string, data []UserData)) {}

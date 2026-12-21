// Package wintoast is a minimal no-op replacement for git.sr.ht/~jackmordaunt/go-toast/v2/wintoast.
package wintoast

import "errors"

// AppData mirrors wintoast.AppData.
type AppData struct {
	AppID               string
	GUID                string
	ActivationExe       string
	IconPath            string
	IconBackgroundColor string
}

// UserData mirrors wintoast.UserData.
type UserData struct {
	Key   string
	Value string
}

// IClassFactory mirrors wintoast.IClassFactory for Wails's linkname binding.
type IClassFactory struct{}

// ClassFactory is a no-op placeholder for Wails's notification initialization.
var ClassFactory = &IClassFactory{}

// Push always reports that OS toast notifications are disabled.
func Push(appID, xml string) error {
	return errors.New("windows toast notifications are disabled")
}

// registerClassFactory satisfies Wails's //go:linkname binding in
// github.com/wailsapp/wails/v2/internal/frontend/desktop/windows/notifications.go.
//
//go:noinline
func registerClassFactory(_ *IClassFactory) error {
	return nil
}

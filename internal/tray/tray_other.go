//go:build !windows && !linux && !(darwin && cgo && (dev || production))

package tray

func startPlatform(Options) (*Handle, error) {
	return nil, ErrUnavailable
}

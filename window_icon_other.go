//go:build !windows && !linux

package main

func prepareWindowIcon() {}

func applyWindowIcon() func() {
	return nil
}

func focusMainWindow() {}

func windowsTrayIconEntry(int) ([]byte, error) {
	return nil, nil
}

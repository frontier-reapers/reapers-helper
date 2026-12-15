//go:build !windows

package main

func applyWindowIcon() func() {
	return nil
}

func focusMainWindow() {}

func windowsTrayIconEntry(int) ([]byte, error) {
	return nil, nil
}

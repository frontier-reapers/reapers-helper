//go:build !windows

package main

func applyWindowIcon() func() {
	return nil
}

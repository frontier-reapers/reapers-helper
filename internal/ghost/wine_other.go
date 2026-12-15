//go:build !linux

package ghost

func discoverLinuxWinePrefixes(_ string) []string {
	return nil
}

func detectRunningWineRuntime(_ string) WineRuntime {
	return WineRuntime{}
}

func samePrefix(a, b string) bool {
	return a != "" && a == b
}

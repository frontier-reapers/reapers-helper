//go:build !windows

package updater

func isPackagedMSIX() bool {
	return false
}

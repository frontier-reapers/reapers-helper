//go:build !windows

package ghost

func localFixedDrives() []string {
	return []string{"C:"}
}

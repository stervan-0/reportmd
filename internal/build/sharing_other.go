//go:build !windows

package build

// isSharingViolation は、err が Windows の共有違反かを返す（Windows 以外では常に false）。
func isSharingViolation(err error) bool {
	return false
}

//go:build !windows

package build

// Linux・macOS では、開いているファイルも置き換えられるので、ほかのアプリが出力先を開いていても
// 書き込みは失敗しない。権限のエラーは、そのまま示す。
// WSL から Windows のドライブ（/mnt/c など）に書くときは、Windows 側のアプリが開いていると失敗することが
// あるが、ここでは判定しない（権限のエラーとして、そのまま示す。docs/spec.md 4.6）。

// isSharingViolation は、err が Windows の共有違反かを返す（Windows 以外では常に false）。
func isSharingViolation(err error) bool {
	return false
}

// isAccessDenied は、err が Windows のアクセス拒否かを返す（Windows 以外では常に false）。
func isAccessDenied(err error) bool {
	return false
}

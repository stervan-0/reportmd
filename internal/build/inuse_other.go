//go:build !windows

package build

// Linux・macOS（Linux の上のファイルに書く WSL を含む）では、開いているファイルも置き換えられるので、
// ほかのアプリが出力先を開いていても書き込みは失敗しない。権限のエラーは、そのまま示す。
// WSL から Windows のドライブ（/mnt/c など）に書くときは、Windows 側のアプリが開いていても、ふつうは
// 置き換えられる（アプリは開き直すまで古い内容を表示する）。Windows の版やアプリによっては失敗することも
// あるが、ここでは判定もやり直しもしない（どのエラーになっても、閉じるようには知らせず、そのまま示す。
// docs/spec.md 4.6）。

// isSharingViolation は、err が Windows の共有違反かを返す（Windows 以外では常に false）。
func isSharingViolation(err error) bool {
	return false
}

// isAccessDenied は、err が Windows のアクセス拒否かを返す（Windows 以外では常に false）。
func isAccessDenied(err error) bool {
	return false
}

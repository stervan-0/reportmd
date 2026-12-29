package build

import (
	"errors"
	"syscall"
)

const (
	// errorAccessDenied は Windows の ERROR_ACCESS_DENIED（開いているファイルへの名前の変更などで起きる）。
	errorAccessDenied syscall.Errno = 5
	// errorSharingViolation は Windows の ERROR_SHARING_VIOLATION（ほかのプロセスがファイルを使用中）。
	errorSharingViolation syscall.Errno = 32
)

// isSharingViolation は、err が Windows の共有違反かを返す。
func isSharingViolation(err error) bool {
	return errors.Is(err, errorSharingViolation)
}

// isAccessDenied は、err が Windows のアクセス拒否かを返す。
func isAccessDenied(err error) bool {
	return errors.Is(err, errorAccessDenied)
}

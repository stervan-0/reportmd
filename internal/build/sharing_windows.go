package build

import (
	"errors"
	"syscall"
)

// errorSharingViolation は Windows の ERROR_SHARING_VIOLATION（ほかのプロセスがファイルを使用中）。
const errorSharingViolation syscall.Errno = 32

// isSharingViolation は、err が Windows の共有違反かを返す。
func isSharingViolation(err error) bool {
	return errors.Is(err, errorSharingViolation)
}

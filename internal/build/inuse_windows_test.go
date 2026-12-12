package build

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWritePDFErrorWindows(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "test.pdf")
	if err := os.WriteFile(output, []byte("%PDF-old"), 0o644); err != nil {
		t.Fatal(err)
	}
	rename := func(dst string, errno syscall.Errno) error {
		return &os.LinkError{Op: "rename", Old: dst + ".tmp", New: dst, Err: errno}
	}
	// ERROR_ACCESS_DENIED（5）と ERROR_SHARING_VIOLATION（32）：ほかのアプリが開いている
	for _, errno := range []syscall.Errno{errorAccessDenied, errorSharingViolation} {
		if err := writePDFError(output, rename(output, errno)); !errors.Is(err, ErrOutputInUse) {
			t.Errorf("%d: %q", errno, err)
		}
	}

	// 読み取り専用のファイルへのアクセス拒否は、そう示す
	readOnly := filepath.Join(dir, "readonly.pdf")
	if err := os.WriteFile(readOnly, []byte("%PDF-old"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(readOnly, 0o644) })
	if err := writePDFError(readOnly, rename(readOnly, errorAccessDenied)); errors.Is(err, ErrOutputInUse) || !strings.Contains(err.Error(), "readonly.pdf は読み取り専用") {
		t.Errorf("読み取り専用: %q", err)
	}

	// ディレクトリへのアクセス拒否は、ディレクトリと示す
	sub := filepath.Join(dir, "sub.pdf")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writePDFError(sub, rename(sub, errorAccessDenied)); errors.Is(err, ErrOutputInUse) || !strings.Contains(err.Error(), "sub.pdf はディレクトリ") {
		t.Errorf("ディレクトリ: %q", err)
	}
}

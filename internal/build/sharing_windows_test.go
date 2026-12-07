package build

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWritePDFErrorWindows(t *testing.T) {
	output := filepath.Join(t.TempDir(), "test.pdf")
	if err := os.WriteFile(output, []byte("%PDF-old"), 0o644); err != nil {
		t.Fatal(err)
	}
	// ERROR_ACCESS_DENIED（5）と ERROR_SHARING_VIOLATION（32）
	for _, errno := range []syscall.Errno{5, errorSharingViolation} {
		err := writePDFError(output, &os.LinkError{Op: "rename", Old: output + ".tmp", New: output, Err: errno})
		if !errors.Is(err, ErrOutputInUse) {
			t.Errorf("%d: %q", errno, err)
		}
	}
}

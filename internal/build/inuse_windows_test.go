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

// TestCopyAtomicOpenOutput は、出力先を実際に開いたまま copyAtomic を呼び、Windows が返すエラーで
// 閉じるように知らせること、閉じればやり直しで書けることを確かめる。
// Go の os.Open は FILE_SHARE_DELETE を付けずに開くので、PDF ビューアーが開いているのと同じく、
// 名前の変更で置き換えられない。
func TestCopyAtomicOpenOutput(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.pdf")
	output := filepath.Join(dir, "test.pdf")
	if err := os.WriteFile(src, []byte("%PDF-new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("%PDF-old"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 開いたままなら、やり直しても書けず、閉じるように知らせる
	f, err := os.Open(output)
	if err != nil {
		t.Fatal(err)
	}
	err = copyAtomic(src, output)
	f.Close()
	if err == nil {
		t.Fatal("開いている出力先は置き換えられないはず")
	}
	if got := writePDFError(output, err); !errors.Is(got, ErrOutputInUse) {
		t.Errorf("閉じるように知らせる: %q（元のエラー: %v）", got, err)
	}
	if data, _ := os.ReadFile(output); string(data) != "%PDF-old" {
		t.Errorf("書けなければ、元の PDF のまま: %q", data)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("一時ファイルが残っている: %s", e.Name())
		}
	}

	// やり直している間に閉じれば、書ける（一瞬だけ開いているアプリへの対策）
	f, err = os.Open(output)
	if err != nil {
		t.Fatal(err)
	}
	// 想定に反して最初の名前の変更が成功しても、閉じてから一時ディレクトリを消す（2回閉じても害はない）
	t.Cleanup(func() { f.Close() })
	// 最初の失敗のときに閉じる（次のやり直しで書ける）。本物の os.Rename で、実際に一度失敗してから
	// やり直したことも確かめる
	calls := 0
	oldRename := renameFile
	t.Cleanup(func() { renameFile = oldRename })
	renameFile = func(src, dst string) error {
		calls++
		err := os.Rename(src, dst)
		if err != nil && calls == 1 {
			f.Close()
		}
		return err
	}
	if err := copyAtomic(src, output); err != nil {
		t.Fatalf("閉じたあとのやり直しで書けるはず: %v", err)
	}
	if calls < 2 {
		t.Errorf("開いている間は失敗し、やり直しで書けるはず（名前の変更は %d 回）", calls)
	}
	if data, _ := os.ReadFile(output); string(data) != "%PDF-new" {
		t.Errorf("新しい内容になる: %q", data)
	}
}

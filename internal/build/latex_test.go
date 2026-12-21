package build

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"reportmd/internal/config"
)

func TestLatexErrorExcerpt(t *testing.T) {
	log := strings.Join([]string{
		"(/usr/share/texlive/texmf-dist/tex/latex/base/size10.clo)",
		"! Undefined control sequence.",
		"<argument> \\undefinedcmd ",
		"                          x",
		"l.90 \\undefinedcmd",
		"                   x",
		"Here is how much of TeX's memory you used:",
	}, "\n")
	want := "! Undefined control sequence.\n<argument> \\undefinedcmd \n                          x\nl.90 \\undefinedcmd\n                   x"
	if got := latexErrorExcerpt(log); got != want {
		t.Errorf("エラーの部分:\n%q\nwant\n%q", got, want)
	}
	if got := latexErrorExcerpt("This is XeTeX\nOutput written on report.pdf"); got != "" {
		t.Errorf("エラーがなければ空: %q", got)
	}
	// 取り出した部分から、説明と行番号を推定できる
	hint, line := explainLaTeXError(latexErrorExcerpt(log), "本文\n\n$$\n\\undefinedcmd x\n$$\n")
	if !strings.Contains(hint, "定義されていない命令") || line != 4 {
		t.Errorf("説明と行番号: %q %d", hint, line)
	}
}

func TestCopyAtomic(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.pdf")
	dst := filepath.Join(dir, "out", "report.pdf")
	os.MkdirAll(filepath.Dir(dst), 0o755)
	os.WriteFile(src, []byte("%PDF-new"), 0o644)
	os.WriteFile(dst, []byte("%PDF-old"), 0o644)
	if err := copyAtomic(src, dst); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(dst); string(data) != "%PDF-new" {
		t.Errorf("中身: %q", data)
	}
	// 一時ファイルは残らない
	entries, _ := os.ReadDir(filepath.Dir(dst))
	if len(entries) != 1 {
		t.Errorf("一時ファイルが残っている: %v", entries)
	}
}

func TestWritePDFError(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "test.pdf")
	if err := os.WriteFile(output, []byte("%PDF-old"), 0o644); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, ".test.pdf.123.tmp")
	rename := func(dst string, errno error) error {
		return &os.LinkError{Op: "rename", Old: tmp, New: dst, Err: errno}
	}

	// 権限のエラーだけでは、ほかのアプリが開いているとはしない（それを判定するのは Windows だけ。
	// Windows での判定は inuse_windows_test.go）。出力先がない、権限以外のエラーなども、元のエラーを示す
	missing := filepath.Join(dir, "none.pdf")
	for name, c := range map[string]struct {
		output string
		err    error
	}{
		"EACCES": {output, rename(output, syscall.EACCES)},
		"EPERM":  {output, rename(output, syscall.EPERM)},
		"包んだエラー": {output, fmt.Errorf("copy: %w", rename(output, syscall.EACCES))},
		"出力先がない": {missing, rename(missing, syscall.EACCES)},
		"権限以外":   {output, rename(output, syscall.EXDEV)},
		"一時ファイル": {output, &fs.PathError{Op: "open", Path: tmp, Err: syscall.EACCES}},
	} {
		got := writePDFError(c.output, c.err)
		if !strings.HasPrefix(got.Error(), "PDF を書き込めません（") || !strings.Contains(got.Error(), c.err.Error()) || errors.Is(got, ErrOutputInUse) {
			t.Errorf("%s: %q", name, got)
		}
	}

	// 出力先がディレクトリなら、そう示す（Linux などの os.Rename は EEXIST を返す。Windows のアクセス拒否は
	// inuse_windows_test.go で確かめる）
	sub := filepath.Join(dir, "sub.pdf")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := writePDFError(sub, rename(sub, syscall.EEXIST)); got.Error() != "sub.pdf はディレクトリなので、PDF を書き込めません" || errors.Is(got, ErrOutputInUse) {
		t.Errorf("ディレクトリ: %q", got)
	}
}

// TestWritePDFErrorRealRename は、実際の copyAtomic のエラーで writePDFError を確かめる
// （手で作ったエラーではなく、os.Rename が返す形のエラーでも判定できること）。
func TestWritePDFErrorRealRename(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.pdf")
	if err := os.WriteFile(src, []byte("%PDF-new"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 出力先がディレクトリ（中にファイルがあっても、空でも）
	output := filepath.Join(dir, "out.pdf")
	if err := os.MkdirAll(filepath.Join(output, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := copyAtomic(src, output)
	if err == nil {
		t.Fatal("ディレクトリには書き込めないはず")
	}
	if got := writePDFError(output, err); got.Error() != "out.pdf はディレクトリなので、PDF を書き込めません" || errors.Is(got, ErrOutputInUse) {
		t.Errorf("%q（元のエラー: %v）", got, err)
	}
	// 一時ファイルを残さない
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("一時ファイルが残っている: %s", e.Name())
		}
	}
}

func TestRenameRetry(t *testing.T) {
	errBusy := errors.New("使用中")
	errOther := errors.New("ほかのエラー")
	setup := func(failures int, failErr error) *int {
		t.Helper()
		calls := 0
		oldRename, oldRetryable, oldInterval := renameFile, retryableRename, renameRetryInterval
		t.Cleanup(func() { renameFile, retryableRename, renameRetryInterval = oldRename, oldRetryable, oldInterval })
		renameRetryInterval = time.Millisecond
		retryableRename = func(err error) bool { return errors.Is(err, errBusy) }
		renameFile = func(src, dst string) error {
			calls++
			if calls <= failures {
				return &os.LinkError{Op: "rename", Old: src, New: dst, Err: failErr}
			}
			return nil
		}
		return &calls
	}

	// 一時的に使用中なら、やり直して書ける
	calls := setup(3, errBusy)
	if err := renameRetry("a", "b"); err != nil || *calls != 4 {
		t.Errorf("やり直して書ける: %v（%d 回）", err, *calls)
	}
	// 使用中のままなら、最初の1回とやり直しの renameRetries 回で諦め、最後のエラーを返す
	calls = setup(100, errBusy)
	if err := renameRetry("a", "b"); !errors.Is(err, errBusy) || *calls != 1+renameRetries {
		t.Errorf("諦める: %v（%d 回）", err, *calls)
	}
	// ほかのエラーは、やり直さない
	calls = setup(100, errOther)
	if err := renameRetry("a", "b"); !errors.Is(err, errOther) || *calls != 1 {
		t.Errorf("やり直さない: %v（%d 回）", err, *calls)
	}
}

func TestRemoveTemp(t *testing.T) {
	errBusy := errors.New("使用中")
	errOther := errors.New("ほかのエラー")
	setup := func(failures int, failErr error) *int {
		t.Helper()
		calls := 0
		oldRemove, oldRetryable, oldInterval := removeFile, retryableRename, renameRetryInterval
		t.Cleanup(func() { removeFile, retryableRename, renameRetryInterval = oldRemove, oldRetryable, oldInterval })
		renameRetryInterval = time.Millisecond
		retryableRename = func(err error) bool { return errors.Is(err, errBusy) }
		removeFile = func(name string) error {
			calls++
			if calls <= failures {
				return &os.PathError{Op: "remove", Path: name, Err: failErr}
			}
			return nil
		}
		return &calls
	}

	// 一時的に開かれているなら、やり直して消せる
	calls := setup(3, errBusy)
	if removeTemp("a"); *calls != 4 {
		t.Errorf("やり直して消せる: %d 回", *calls)
	}
	// 開かれたままなら、最初の1回とやり直しの renameRetries 回で諦める
	calls = setup(100, errBusy)
	if removeTemp("a"); *calls != 1+renameRetries {
		t.Errorf("諦める: %d 回", *calls)
	}
	// ほかのエラー（名前を変えたあとで、もうないときなど）は、やり直さない
	calls = setup(100, errOther)
	if removeTemp("a"); *calls != 1 {
		t.Errorf("やり直さない: %d 回", *calls)
	}
}

func latexReady(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"pandoc", "xelatex", "fc-list"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("PDF 生成に必要なツールがありません: " + tool)
		}
	}
	if CheckFonts(config.Default()) != nil {
		t.Skip("既定のフォントがありません")
	}
}

// 作業ディレクトリを使い回すと、2回目からは XeLaTeX が1回で済む（しおりが前回と同じなら）。
// 見出しが変わったときは、しおりを作り直すために、もう一度実行する。
func TestWorkDirReusesAuxiliaryFiles(t *testing.T) {
	latexReady(t)
	dir := t.TempDir()
	input := filepath.Join(dir, "report.reportmd")
	output := filepath.Join(dir, "report.pdf")
	work := filepath.Join(dir, "work")
	build := func(text string) *Result {
		t.Helper()
		os.WriteFile(input, []byte(text), 0o644)
		result, err := Run(Options{Input: input, Output: output, Config: config.Default(), WorkDir: work})
		if err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(output); !strings.HasPrefix(string(data), "%PDF") {
			t.Fatal("PDF が出力されていない")
		}
		return result
	}

	if r := build("#1 はじめに\n\n本文\n"); r.LaTeXRuns != 2 {
		t.Errorf("最初は、しおりを作るために2回: %d", r.LaTeXRuns)
	}
	if r := build("#1 はじめに\n\n本文を書き換えた\n"); r.LaTeXRuns != 1 {
		t.Errorf("見出しが同じなら1回: %d", r.LaTeXRuns)
	}
	if r := build("#1 はじめに\n\n本文\n\n#1 おわりに\n\n本文\n"); r.LaTeXRuns != 2 {
		t.Errorf("見出しが変わったら2回: %d", r.LaTeXRuns)
	}
	if _, err := os.Stat(filepath.Join(work, texName+".aux")); err != nil {
		t.Error("作業ディレクトリが残っていない")
	}

	// 作業ディレクトリを指定しなければ、毎回2回（一時ディレクトリは消す）
	result, err := Run(Options{Input: input, Output: output, Config: config.Default()})
	if err != nil || result.LaTeXRuns != 2 {
		t.Errorf("作業ディレクトリなし: %d %v", result.LaTeXRuns, err)
	}

	// 補助ファイルが壊れていても、消してやり直す
	os.WriteFile(filepath.Join(work, texName+".aux"), []byte("\\relax\n\\broken{"), 0o644)
	if r := build("#1 はじめに\n\n本文\n"); r.LaTeXRuns < 1 {
		t.Errorf("壊れた補助ファイル: %d", r.LaTeXRuns)
	}
}

// XeLaTeX のエラーは、ログから取り出して、説明と推定した行番号を付ける。
func TestLaTeXErrorFromLog(t *testing.T) {
	latexReady(t)
	dir := t.TempDir()
	input := filepath.Join(dir, "report.reportmd")
	os.WriteFile(input, []byte("本文\n\n$$\n\\undefinedcmd x\n$$\n"), 0o644)
	_, err := Run(Options{Input: input, Output: filepath.Join(dir, "report.pdf"), Config: config.Default(), WorkDir: filepath.Join(dir, "work")})
	e, ok := err.(*Error)
	if !ok {
		t.Fatalf("エラーにならない: %v", err)
	}
	for _, want := range []string{"xelatex の終了コード", "定義されていない命令", "Undefined control sequence"} {
		if !strings.Contains(e.Message, want) {
			t.Errorf("メッセージに %q がない:\n%s", want, e.Message)
		}
	}
	if e.Line != 4 {
		t.Errorf("行番号: %d", e.Line)
	}
	if _, err := os.Stat(filepath.Join(dir, "report.pdf")); err == nil {
		t.Error("失敗したのに PDF を書いた")
	}
}

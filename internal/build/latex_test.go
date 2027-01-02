package build

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"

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

// 1ページに収まらない表は、ページをまたいで分割する（行が消えない・白紙のページができない）。
// 続きのページでも、見出し行をくり返す。
func TestLongTableSplitsAcrossPages(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	var text strings.Builder
	text.WriteString("あいうえお。テストの段落です。\n\n#1 テスト\n\n![t:長い表]\n| 番号 | 内容 |\n| --- | --- |\n")
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&text, "| %d | テスト行 %d |\n", i, i)
	}
	text.WriteString("\n表のあとの段落。\n")

	for name, rules := range map[string]map[string]any{"三線表": nil, "行の間の線あり": {"rows": "0.4pt"}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			os.WriteFile(input, []byte(text.String()), 0o644)
			cfg := config.Default()
			for k, v := range rules {
				cfg.Table.Rules[k] = v
			}
			if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", "-layout", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			pages := strings.Split(string(out), "\f")
			if n := strings.Count(string(out), "テスト行"); n != 60 {
				t.Errorf("表の行の数: %d", n)
			}
			// 1ページ目に、本文・キャプション・表の最初の行がある（表の前に白紙のページができない）
			for _, want := range []string{"テストの段落", "長い表", "テスト行 1\n"} {
				if !strings.Contains(pages[0], want) {
					t.Errorf("1ページ目に %q がない", want)
				}
			}
			// 2ページ目は、見出し行から始まり、最後の行と表のあとの段落がある
			if len(pages) < 2 || !strings.HasPrefix(strings.TrimSpace(pages[1]), "番号") || !strings.Contains(pages[1], "テスト行 60") || !strings.Contains(pages[1], "表のあとの段落") {
				t.Errorf("2ページ目:\n%s", pages[min(1, len(pages)-1)])
			}
		})
	}
}

// 長い表の前の見出しと、表の下のキャプションが、表と別のページにならないこと。
// ページの区切りの近くになるように、表の前の段落の数や表の行の数を変えて調べる。
func TestLongTableKeepsHeadingAndCaption(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	build := func(t *testing.T, text string, cfg *config.Config) []string {
		dir := t.TempDir()
		input := filepath.Join(dir, "test.reportmd")
		output := filepath.Join(dir, "test.pdf")
		os.WriteFile(input, []byte(text), 0o644)
		if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("pdftotext", "-layout", output, "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(string(out), "\f")
	}
	rows := func(text *strings.Builder, n int) {
		text.WriteString("| 番号 | 内容 |\n| --- | --- |\n")
		for i := 1; i <= n; i++ {
			fmt.Fprintf(text, "| %d | テスト行 %d |\n", i, i)
		}
		text.WriteString("\n表のあとの段落。\n")
	}

	for paragraphs := 31; paragraphs <= 35; paragraphs++ {
		t.Run(fmt.Sprintf("見出しの前に段落%d個", paragraphs), func(t *testing.T) {
			t.Parallel()
			var text strings.Builder
			for i := 1; i <= paragraphs; i++ {
				fmt.Fprintf(&text, "段落%d。\n\n", i)
			}
			text.WriteString("#1 表の節\n\n")
			rows(&text, 60)
			for _, page := range build(t, text.String(), config.Default()) {
				if strings.Contains(page, "表の節") && !strings.Contains(page, "テスト行 1\n") {
					t.Errorf("見出しと表の最初の行が別のページにある:\n%s", page)
				}
			}
		})
	}
	// 箇条書きのある（ページに縮む空きがある）ページでも、見出しの直後の表が本文の下端からはみ出さない
	for lists := 15; lists <= 19; lists++ {
		t.Run(fmt.Sprintf("箇条書き%d組のあとの見出し", lists), func(t *testing.T) {
			t.Parallel()
			var text strings.Builder
			for i := 0; i < lists; i++ {
				text.WriteString("- 項目\n- 項目 b\n\n本文。\n\n")
			}
			text.WriteString("#1 表の節\n\n![t:長い表]\n")
			rows(&text, 60)
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			os.WriteFile(input, []byte(text.String()), 0o644)
			if _, err := Run(Options{Input: input, Output: output, Config: config.Default()}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", "-bbox", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			word := regexp.MustCompile(`yMin="([\d.]+)" xMax="[\d.]+" yMax="([\d.]+)">([^<]*)<`)
			for i, page := range strings.Split(string(out), "<page ")[1:] {
				// いちばん下の語（ページ番号）と、その上の本文の間が空いていること
				var bottoms []float64
				number := 0.0
				for _, m := range word.FindAllStringSubmatch(page, -1) {
					top, _ := strconv.ParseFloat(m[1], 64)
					bottom, _ := strconv.ParseFloat(m[2], 64)
					if top > number {
						number = top
					}
					bottoms = append(bottoms, bottom)
				}
				lowest := 0.0
				for _, b := range bottoms {
					if b < number && b > lowest {
						lowest = b
					}
				}
				if number-lowest < 12 {
					t.Errorf("%dページ目：本文が下端からはみ出している（本文の下端 %.1f、ページ番号の上端 %.1f）", i+1, lowest, number)
				}
			}
		})
	}
	for n := 38; n <= 41; n++ {
		t.Run(fmt.Sprintf("下のキャプション・%d行", n), func(t *testing.T) {
			t.Parallel()
			var text strings.Builder
			text.WriteString("本文の段落。\n\n![t:下のキャプション]\n")
			rows(&text, n)
			cfg := config.Default()
			cfg.Caption.TablePosition = "bottom"
			for _, page := range build(t, text.String(), cfg) {
				if strings.Contains(page, "下のキャプション") && !strings.Contains(page, fmt.Sprintf("テスト行 %d\n", n)) {
					t.Errorf("キャプションと表の最後の行が別のページにある:\n%s", page)
				}
			}
		})
	}
}

// キャプションのない表が続いても、組版できること
func TestConsecutiveTables(t *testing.T) {
	latexReady(t)
	table := "| a | b |\n|---|---|\n| 1 | 2 |\n"
	for name, text := range map[string]string{
		"キャプションなし":    "本文。\n\n" + table + "\n" + table,
		"上の表だけキャプション": "本文。\n\n![t:表]\n" + table + "\n" + table,
		"箇条書きの中の引用":   "- " + strings.ReplaceAll(table, "\n", "\n  ") + "\n- > 表\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			os.WriteFile(input, []byte(text), 0o644)
			if _, err := Run(Options{Input: input, Output: filepath.Join(dir, "test.pdf"), Config: config.Default()}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// キャプション・見出し行・本文のセルの脚注の文が、番号の順に出て、リンクの行き先（hyperref）があること
func TestTableFootnotes(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	if _, err := exec.LookPath("pdfinfo"); err != nil {
		t.Skip("pdfinfo がありません")
	}
	text := "本文[^a]。\n\n![t:結果[^c]]{#res}\n| 列[^h] | B |\n|---|---|\n| 1 | 2[^d] |\n| 3 | 4 |\n\n" +
		"[^a]: 本文の脚注。\n[^c]: キャプションの脚注は @res を参照する。\n[^h]: 見出しの脚注。\n[^d]: セルの脚注。\n"
	cases := []struct {
		name     string
		width    string
		position string
		want     []string
	}{
		{"上のキャプション", "auto", "top", []string{"本文の脚注", "キャプションの脚注は表 1 を参照する", "見出しの脚注", "セルの脚注"}},
		{"下のキャプション", "auto", "bottom", []string{"本文の脚注", "見出しの脚注", "セルの脚注", "キャプションの脚注は表 1 を参照する"}},
		{"width full", "full", "top", []string{"本文の脚注", "キャプションの脚注は表 1 を参照する", "見出しの脚注", "セルの脚注"}},
		{"width full・下のキャプション", "full", "bottom", []string{"本文の脚注", "見出しの脚注", "セルの脚注", "キャプションの脚注は表 1 を参照する"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			os.WriteFile(input, []byte(text), 0o644)
			cfg := config.Default()
			cfg.Table.Width = c.width
			cfg.Caption.TablePosition = c.position
			if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			// 脚注の文が、番号の順に（ページの下に）並ぶ
			last := -1
			for i, want := range c.want {
				at := strings.Index(string(out), want)
				if at < 0 {
					t.Errorf("脚注 %d の文 %q がない", i+1, want)
				} else if at < last {
					t.Errorf("脚注 %d の文 %q が、前の脚注より前にある", i+1, want)
				} else {
					last = at
				}
			}
			dests, err := exec.Command("pdfinfo", "-dests", output).Output()
			if err != nil {
				t.Fatal(err)
			}
			for n := 1; n <= 4; n++ {
				if !strings.Contains(string(dests), fmt.Sprintf(`"Hfootnote.%d"`, n)) {
					t.Errorf("脚注 %d のリンクの行き先がない:\n%s", n, dests)
				}
			}
		})
	}
}

// 大きな見出しのあとの、最初のまとまりが高い表で、空白のページや見出しだけのページができないこと
func TestLongTableAfterLargeHeading(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	for _, lines := range []int{20, 30, 36, 46} {
		t.Run(fmt.Sprintf("2行目が%d行", lines), func(t *testing.T) {
			t.Parallel()
			var text strings.Builder
			for i := 0; i < 20; i++ {
				fmt.Fprintf(&text, "段落%d。本文の文章です。\n\n", i)
			}
			text.WriteString("#1 " + strings.Repeat("とても長い見出しの文章で、折り返して三行になるように書いてある見出しです", 2) + "\n\n")
			sep := "+" + strings.Repeat("-", 42) + "+\n"
			cell := func(s string) string { return "| " + s + strings.Repeat(" ", 40-len([]rune(s))) + " |\n" }
			text.WriteString(sep + cell("見出し") + "+" + strings.Repeat("=", 42) + "+\n" + cell("短い") + sep)
			for i := 0; i < lines; i++ {
				if i > 0 {
					text.WriteString(cell(""))
				}
				text.WriteString(cell(fmt.Sprintf("二行目 %d", i)))
			}
			text.WriteString(sep + cell("三行目") + sep + "\n後ろ。\n")

			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			os.WriteFile(input, []byte(text.String()), 0o644)
			cfg := config.Default()
			cfg.Heading.Sizes = []string{"24pt", "12pt", "10.5pt"}
			cfg.Heading.Rules = []any{"1pt", false, false}
			if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(out), "二行目"); n != lines {
				t.Errorf("2行目の段落の数: %d", n)
			}
			for i, page := range strings.Split(strings.TrimRight(string(out), "\f"), "\f") {
				body := strings.TrimSpace(page)
				if _, err := strconv.Atoi(body); err == nil || body == "" {
					t.Errorf("%dページ目が空白のページ", i+1)
				}
				if strings.Contains(page, "とても長い") && !strings.Contains(page, "短い") && !strings.Contains(page, "段落") {
					t.Errorf("%dページ目が見出しだけのページ:\n%s", i+1, page)
				}
			}
		})
	}
}

// 見出しのあとの、最初のまとまりが高い表で、見出しと最初のまとまりが次のページに一緒に入るなら、
// 見出しだけを前のページに残さない（見出しの前の空きと、見出しの最初の行の行送りは、ページの先頭では
// 消えるので、見出しの高さに数えない）
func TestLongTableHeadingMovesWithTallFirstChunk(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	// 2行目の高さ（pt）。どちらも、見出しと最初のまとまり（見出し行・1行目・2行目）が次のページに入る
	for _, rule := range []string{"20", "44"} {
		t.Run(rule, func(t *testing.T) {
			t.Parallel()
			var text strings.Builder
			for i := 0; i < 30; i++ {
				fmt.Fprintf(&text, "段落%d。ほんぶんのぶんしょうです。\n\n", i)
			}
			text.WriteString("# 表の節\n\n")
			sep := "+------+" + strings.Repeat("-", 60) + "+\n"
			row := func(a, b string) string { return fmt.Sprintf("|%-6s|%-60s|\n", a, b) }
			text.WriteString(sep + row("A", "B") + strings.ReplaceAll(sep, "-", "="))
			for i := 0; i < 96; i++ {
				text.WriteString(row(fmt.Sprintf("g%d", i), ""))
			}
			text.WriteString(sep + row("second", "`\\rule{0pt}{"+rule+"pt}`{=latex}") + sep)
			// 最後の2行の間では分割しないので、2行目のあとに2行置く
			text.WriteString(row("third", "") + sep + row("fourth", "") + sep + "\n後ろ。\n")
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			os.WriteFile(input, []byte(text.String()), 0o644)
			if _, err := Run(Options{Input: input, Output: output, Config: config.Default()}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			pages := strings.Split(string(out), "\f")
			pageOf := func(s string) int {
				for i, page := range pages {
					if strings.Contains(page, s) {
						return i + 1
					}
				}
				return 0
			}
			if h, g, s := pageOf("表の節"), pageOf("g0"), pageOf("second"); h == 0 || h != g || g != s {
				t.Errorf("見出しが %d ページ目、表の1行目が %d ページ目、2行目が %d ページ目", h, g, s)
			}
		})
	}
}

// 表の文字を小さくしても、キャプションは本文の大きさで組む
func TestTableCaptionUsesBodyFont(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	for _, position := range []string{"top", "bottom"} {
		t.Run(position, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			os.WriteFile(input, []byte("本文の段落。\n\n![t:キャプション]\n| 表の中 | b |\n|---|---|\n| 1 | 2 |\n"), 0o644)
			cfg := config.Default()
			size := "7pt"
			cfg.Table.FontSize = &size
			cfg.Caption.TablePosition = position
			if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", "-bbox", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			height := func(text string) float64 {
				m := regexp.MustCompile(`yMin="([\d.]+)" xMax="[\d.]+" yMax="([\d.]+)">[^<]*` + text).FindStringSubmatch(string(out))
				if m == nil {
					t.Fatalf("%q がない", text)
				}
				top, _ := strconv.ParseFloat(m[1], 64)
				bottom, _ := strconv.ParseFloat(m[2], 64)
				return bottom - top
			}
			body, caption, cell := height("本文の段落"), height("キャプション"), height("表の中")
			if caption < body-0.5 || caption > body+0.5 || cell > body-1 {
				t.Errorf("文字の高さ：本文 %.1f、キャプション %.1f、表の中 %.1f", body, caption, cell)
			}
		})
	}
}

// 2行以上のキャプションの行送りは、本文の行送りと同じ
func TestTableCaptionLineSpacing(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	for _, position := range []string{"top", "bottom"} {
		t.Run(position, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			text := strings.Repeat("ほんぶんの文章です。", 20) + "\n\n![t:" + strings.Repeat("きゃぷしょんの文章です。", 12) + "]\n| a | b |\n|---|---|\n| 1 | 2 |\n"
			os.WriteFile(input, []byte(text), 0o644)
			cfg := config.Default()
			cfg.Caption.TablePosition = position
			if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", "-bbox", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			word := regexp.MustCompile(`yMin="([\d.]+)" xMax="[\d.]+" yMax="[\d.]+">([^<]*)<`)
			pitch := func(text string) float64 {
				var tops []float64
				for _, m := range word.FindAllStringSubmatch(string(out), -1) {
					if strings.Contains(m[2], text) {
						top, _ := strconv.ParseFloat(m[1], 64)
						if len(tops) == 0 || top-tops[len(tops)-1] > 1 {
							tops = append(tops, top)
						}
					}
				}
				if len(tops) < 2 {
					t.Fatalf("%q の行が2行より少ない: %v", text, tops)
				}
				return (tops[len(tops)-1] - tops[0]) / float64(len(tops)-1)
			}
			body, caption := pitch("ほんぶん"), pitch("きゃぷしょん")
			if caption < body-0.5 || caption > body+0.5 {
				t.Errorf("行送り：本文 %.1f、キャプション %.1f", body, caption)
			}
		})
	}
}

// キャプションに \verb・\Verb や、脚注の中のコードブロックがあっても組版できる
func TestTableCaptionVerbatim(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	texts := map[string]string{
		"脚注のコードブロック": "![t:キャプション[^c]]\n| 列 | B |\n|---|---|\n| 1 | 2 |\n\n[^c]: コードの脚注。\n\n    ```\n    a_b#c % x\n    ```\n",
		"verb":       "![t:生の `\\verb|a#b%|`{=latex} を含む]\n| 列 | B |\n|---|---|\n| 1 | 2 |\n",
		"Verb":       "![t:生の `\\Verb|a#b%|`{=latex} を含む]\n| 列 | B |\n|---|---|\n| 1 | 2 |\n",
	}
	for name, text := range texts {
		for _, position := range []string{"top", "bottom"} {
			for _, width := range []string{"auto", "full"} {
				t.Run(name+"・"+position+"・"+width, func(t *testing.T) {
					t.Parallel()
					dir := t.TempDir()
					input := filepath.Join(dir, "test.reportmd")
					output := filepath.Join(dir, "test.pdf")
					os.WriteFile(input, []byte(text), 0o644)
					cfg := config.Default()
					cfg.Caption.TablePosition = position
					cfg.Table.Width = width
					if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
						t.Fatal(err)
					}
					out, err := exec.Command("pdftotext", output, "-").Output()
					if err != nil {
						t.Fatal(err)
					}
					if !strings.Contains(string(out), "a#b") && !strings.Contains(string(out), "a_b#c") {
						t.Errorf("コードが出ていない:\n%s", out)
					}
				})
			}
		}
	}
}

// 見出しが続いても、最初の見出しから高さを測る（見出しだけを次のページに送らない）
func TestLongTableAfterConsecutiveHeadings(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	heading := strings.Repeat("とても長い見出しの文章で、折り返して三行になるように書いてある見出しです", 2)
	for _, paragraphs := range []int{6, 9, 12} {
		for _, lines := range []int{14, 22} {
			t.Run(fmt.Sprintf("段落%d・2行目が%d行", paragraphs, lines), func(t *testing.T) {
				t.Parallel()
				var text strings.Builder
				for i := 0; i < paragraphs; i++ {
					fmt.Fprintf(&text, "段落%d。本文の文章です。\n\n", i)
				}
				text.WriteString("#1 一" + heading + "\n\n#2 二" + heading + "\n\n")
				sep := "+" + strings.Repeat("-", 42) + "+\n"
				cell := func(s string) string { return "| " + s + strings.Repeat(" ", 40-len([]rune(s))) + " |\n" }
				text.WriteString(sep + cell("見出し") + "+" + strings.Repeat("=", 42) + "+\n" + cell("短い") + sep)
				for i := 0; i < lines; i++ {
					if i > 0 {
						text.WriteString(cell(""))
					}
					text.WriteString(cell(fmt.Sprintf("二行目 %d", i)))
				}
				text.WriteString(sep + cell("三行目") + sep + "\n後ろ。\n")

				dir := t.TempDir()
				input := filepath.Join(dir, "test.reportmd")
				output := filepath.Join(dir, "test.pdf")
				os.WriteFile(input, []byte(text.String()), 0o644)
				cfg := config.Default()
				cfg.Heading.Sizes = []string{"24pt", "20pt", "10.5pt"}
				if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
					t.Fatal(err)
				}
				out, err := exec.Command("pdftotext", output, "-").Output()
				if err != nil {
					t.Fatal(err)
				}
				for i, page := range strings.Split(strings.TrimRight(string(out), "\f"), "\f") {
					if strings.Contains(page, "二とても") && !strings.Contains(page, "短い") && !strings.Contains(page, "段落") {
						t.Errorf("%dページ目が見出しだけのページ:\n%s", i+1, page)
					}
				}
			})
		}
	}
}

// longtable・tabularx・見出しの命令への変更（etoolbox）が、すべて当たっていること
// （当たらないと、警告を出して longtable のとおりに組む）
func TestTablePatchesApply(t *testing.T) {
	latexReady(t)
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	input := filepath.Join(dir, "test.reportmd")
	os.WriteFile(input, []byte("#1 見出し\n\n| a | b |\n|---|---|\n| 1 | 2 |\n"), 0o644)
	if _, err := Run(Options{Input: input, Output: filepath.Join(dir, "test.pdf"), Config: config.Default(), WorkDir: work}); err != nil {
		t.Fatal(err)
	}
	logs, _ := filepath.Glob(filepath.Join(work, "*.log"))
	if len(logs) == 0 {
		t.Fatal("LaTeX のログがない")
	}
	for _, name := range logs {
		log, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(log), "reportmd Warning") {
			t.Errorf("変更が当たっていない（%s）", name)
		}
	}
}

// 見出しの直後の表の前には、段落の前と同じく空きを足さない（center 環境で組んでいたときと同じ）。
// 上のキャプションは、見出しの直後の段落と同じ高さに置く
func TestTableAfterHeadingGap(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	cases := map[string]string{"見出し1つ": "# 見出し\n\n", "見出し2つ": "# 見出し\n\n## 小見出し\n\n"}
	for name, headings := range cases {
		for _, width := range []string{"auto", "full"} {
			t.Run(name+"・"+width, func(t *testing.T) {
				t.Parallel()
				top := func(text string) float64 {
					dir := t.TempDir()
					input := filepath.Join(dir, "test.reportmd")
					output := filepath.Join(dir, "test.pdf")
					os.WriteFile(input, []byte(headings+text), 0o644)
					cfg := config.Default()
					cfg.Table.Width = width
					if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
						t.Fatal(err)
					}
					out, err := exec.Command("pdftotext", "-bbox", output, "-").Output()
					if err != nil {
						t.Fatal(err)
					}
					m := regexp.MustCompile(`yMin="([\d.]+)"[^>]*>キャプション<`).FindStringSubmatch(string(out))
					if m == nil {
						t.Fatalf("キャプションがない:\n%s", out)
					}
					y, _ := strconv.ParseFloat(m[1], 64)
					return y
				}
				para, caption := top("キャプション\n"), top("![t:キャプション]\n| 列 | B |\n|---|---|\n| 1 | 2 |\n")
				if caption < para-0.5 || caption > para+0.5 {
					t.Errorf("見出しの後の上端：段落 %.1f、キャプション %.1f", para, caption)
				}
			})
		}
	}
}

// 引用の最初の表は、引用の外の表と同じ位置に組む（center 環境で組んでいたときと同じ。
// 前後の空きを二重に入れず、引用の終わりに空の行を作らない）
func TestTableFirstInQuote(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	for _, width := range []string{"auto", "full"} {
		t.Run(width, func(t *testing.T) {
			t.Parallel()
			positions := func(text string) string {
				dir := t.TempDir()
				input := filepath.Join(dir, "test.reportmd")
				output := filepath.Join(dir, "test.pdf")
				os.WriteFile(input, []byte(text), 0o644)
				cfg := config.Default()
				cfg.Table.Width = width
				if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
					t.Fatal(err)
				}
				out, err := exec.Command("pdftotext", "-bbox", output, "-").Output()
				if err != nil {
					t.Fatal(err)
				}
				var tops []string
				for _, m := range regexp.MustCompile(`yMin="([\d.]+)"[^>]*>(前。|列|2|後。|キャプション)<`).FindAllStringSubmatch(string(out), -1) {
					top, _ := strconv.ParseFloat(m[1], 64)
					tops = append(tops, fmt.Sprintf("%s:%.1f", m[2], top))
				}
				return strings.Join(tops, " ")
			}
			outside := positions("前。\n\n| 列 | B |\n|---|---|\n| 1 | 2 |\n\n後。\n")
			inside := positions("前。\n\n> | 列 | B |\n> |---|---|\n> | 1 | 2 |\n\n後。\n")
			if inside != outside {
				t.Errorf("引用の外：%s\n引用の中：%s", outside, inside)
			}
			// キャプションと表の間は、引用の中では段落の間の空き（\parskip。約 4pt）だけ広い
			gap := func(text string) float64 {
				var caption, row float64
				fmt.Sscanf(regexp.MustCompile(`キャプション:[\d.]+`).FindString(positions(text)), "キャプション:%g", &caption)
				fmt.Sscanf(regexp.MustCompile(`列:[\d.]+`).FindString(positions(text)), "列:%g", &row)
				return row - caption
			}
			table := "| 列 | B |\n|---|---|\n| 1 | 2 |\n\n: キャプション\n"
			if d := gap("> "+strings.ReplaceAll(table, "\n", "\n> ")) - gap(table); d < 3 || d > 5 {
				t.Errorf("引用の中のキャプションと表の間が、外より %.1fpt 広い（約 4pt のはず）", d)
			}
		})
	}
}

// 項目の最初が生の LaTeX のブロックや図で、その次が表でも、項目の記号（定義リストでは用語）が出る
func TestTableAfterRawBlockInItem(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "test.reportmd")
	output := filepath.Join(dir, "test.pdf")
	raw := "```{=latex}\n\\small\n```\n\n| 列 | B |\n|---|---|\n| 1 | 2 |\n"
	indent := func(text, prefix string) string {
		return strings.TrimSuffix(strings.ReplaceAll(text, "\n", "\n"+prefix), prefix)
	}
	figure := "![画像](a.png)\n\n| 列 | B |\n|---|---|\n| 1 | 2 |\n"
	text := "用語の見出し\n:   " + indent(raw, "    ") + "\n- " + indent(raw, "  ") + "\n7. " + indent(raw, "   ") +
		"\n次の用語\n:   " + indent(figure, "    ") + "\n12. " + indent(figure, "    ") +
		// filter.lua の判定が外れて longtable になっても、記号を捨てない（表の前の行に出す）
		"\n```{=latex}\n\\begin{enumerate}\\setcounter{enumi}{20}\\item\n```\n\n| 列 | B |\n|---|---|\n| 1 | 2 |\n\n```{=latex}\n\\end{enumerate}\n```\n"
	os.WriteFile(input, []byte(text), 0o644)
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg==")
	os.WriteFile(filepath.Join(dir, "a.png"), png, 0o644)
	if _, err := Run(Options{Input: input, Output: output, Config: config.Default()}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("pdftotext", output, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"用語の見出し", "•", "7.", "次の用語", "12.", "21."} {
		if !strings.Contains(string(out), want) {
			t.Errorf("%q が出ていない:\n%s", want, out)
		}
	}
}

// 見出しの直後の分割する表は、分割しない表（tabular。center 環境で組む）と同じ位置に組む。
//   - run-in の見出し（#### 以降。\paragraph）の直後（longtable は空きを決めたあとで見出しを組むので、詰まっていた）
//   - 引用・箇条書きの中の見出しの直後（段落の間の空き \parskip が 0 でない）
//
// 分割しない表は、キャプションの脚注にコードブロックを置いて作る
func TestLongTableAfterHeadingMatchesTabular(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	table := "| 列 | B |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |\n\n: キャプション[^n]\n"
	cases := map[string]struct{ before, prefix string }{
		"見出し4":       {"#### 見出し\n\n", ""},
		"見出し5":       {"##### 見出し\n\n", ""},
		"項目の見出し4":    {"- #### 見出し\n\n", "  "},
		"項目の中の見出し":   {"- # 見出し\n\n", "  "},
		"項目の文の後の見出し": {"- 文\n\n  # 見出し\n\n", "  "},
		"引用の中の見出し":   {"> # 見出し\n>\n", "> "},
	}
	for name, c := range cases {
		for _, width := range []string{"auto", "full"} {
			t.Run(name+"・"+width, func(t *testing.T) {
				t.Parallel()
				positions := func(note string) string {
					dir := t.TempDir()
					input := filepath.Join(dir, "test.reportmd")
					output := filepath.Join(dir, "test.pdf")
					body := strings.TrimSuffix(strings.ReplaceAll(table, "\n", "\n"+c.prefix), c.prefix)
					os.WriteFile(input, []byte("前。\n\n"+c.before+c.prefix+body+"\n後。\n\n[^n]: 注\n\n"+note), 0o644)
					cfg := config.Default()
					cfg.Table.Width = width
					if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
						t.Fatal(err)
					}
					out, err := exec.Command("pdftotext", "-bbox", output, "-").Output()
					if err != nil {
						t.Fatal(err)
					}
					var tops []string
					for _, m := range regexp.MustCompile(`yMin="([\d.]+)"[^>]*>(見出し|列|3|後。)<`).FindAllStringSubmatch(string(out), -1) {
						top, _ := strconv.ParseFloat(m[1], 64)
						tops = append(tops, fmt.Sprintf("%s:%.1f", m[2], top))
					}
					return strings.Join(tops, " ")
				}
				split, unsplit := positions(""), positions("    ```\n    x\n    ```\n")
				if split != unsplit {
					t.Errorf("分割する表：%s\n分割しない表：%s", split, unsplit)
				}
			})
		}
	}
}

// 項目の最初が図や生の LaTeX で、次が段落の見出し（####・#####）でも、項目の記号が出て、
// 次の項目で LaTeX のエラーにならない（見出しの後が表でも同じ）
func TestRunInHeadingAfterFigureInItem(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "test.reportmd")
	output := filepath.Join(dir, "test.pdf")
	text := "31. ![図](a.png)\n\n    #### 見出し\n\n    文。\n\n" +
		"32. `\\label{x}`{=latex}\n\n    ##### 見出し\n\n    | 列 | B |\n    |---|---|\n    | 1 | 2 |\n\n" +
		"33. > ![図](a.png)\n    >\n    > #### 見出し\n    >\n    > 文。\n\n34. 次。\n"
	os.WriteFile(input, []byte(text), 0o644)
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg==")
	os.WriteFile(filepath.Join(dir, "a.png"), png, 0o644)
	if _, err := Run(Options{Input: input, Output: output, Config: config.Default()}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("pdftotext", output, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"31.", "32.", "33.", "34."} {
		if !strings.Contains(string(out), want) {
			t.Errorf("%q が出ていない:\n%s", want, out)
		}
	}
}

// ページを少し詰めれば入る短い表は、tabular で組んでいたときと同じく、次のページに送らない
// （examples/table/tables.reportmd の表4は、1ページ目の下に入る）
func TestShortTableUsesPageShrink(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	text, err := os.ReadFile(filepath.Join("..", "..", "examples", "table", "tables.reportmd"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "test.reportmd")
	output := filepath.Join(dir, "test.pdf")
	os.WriteFile(input, text, 0o644)
	if _, err := Run(Options{Input: input, Output: output, Config: config.Default(), WorkDir: filepath.Join(dir, "work")}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("pdftotext", "-f", "1", "-l", "1", output, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "長い文の折り返し") {
		t.Errorf("表4が1ページ目にない:\n%s", out)
	}
	logs, _ := filepath.Glob(filepath.Join(dir, "work", "*.log"))
	for _, log := range logs {
		data, _ := os.ReadFile(log)
		if strings.Contains(string(data), "Overfull \\vbox") {
			t.Errorf("%s に Overfull \\vbox がある", log)
		}
	}
}

// 縦の罫線のある表で、幅を指定した列（グリッド表の p 列）の幅は、罫線の太さの分を引いて割り振る
// （引かないと、表が本文の幅から罫線の分だけはみ出し、Overfull \hbox が出る）。複数の列にまたがるセルも同じ
func TestGridTableFitsLineWidth(t *testing.T) {
	latexReady(t)
	var body strings.Builder
	body.WriteString("+----------------------+----------------------+--------------+\n| 列A                  | 列B                  | 列C          |\n+======================+======================+==============+\n")
	for i := 0; i < 30; i++ {
		body.WriteString("| " + strings.Repeat("ながいぶんしょう", 2) + "     | " + strings.Repeat("ながいぶんしょう", 2) + "     | みじかい     |\n")
		body.WriteString("+----------------------+----------------------+--------------+\n")
	}
	body.WriteString("| 二つの列にまたがるセル。" + strings.Repeat("ながいぶんしょう", 3) + " | みじかい     |\n")
	body.WriteString("+---------------------------------------------+--------------+\n")
	for _, width := range []string{"auto", "full"} {
		t.Run(width, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			work := filepath.Join(dir, "work")
			input := filepath.Join(dir, "test.reportmd")
			os.WriteFile(input, []byte("前。\n\n"+body.String()+"\n後。\n"), 0o644)
			cfg := config.Default()
			cfg.Table.Rules["vertical"] = "0.4pt"
			cfg.Table.Rules["sides"] = "0.8pt"
			cfg.Table.Width = width
			if _, err := Run(Options{Input: input, Output: filepath.Join(dir, "test.pdf"), Config: cfg, WorkDir: work}); err != nil {
				t.Fatal(err)
			}
			logs, _ := filepath.Glob(filepath.Join(work, "*.log"))
			if len(logs) == 0 {
				t.Fatal("LaTeX のログがない")
			}
			for _, name := range logs {
				log, _ := os.ReadFile(name)
				if strings.Contains(string(log), "Overfull \\hbox") {
					t.Errorf("表が本文の幅からはみ出している（%s）", name)
				}
			}
		})
	}
}

// 脚注のある短い表は、脚注の文の高さも含めて、縮みしろを使えば入るかを調べる。入らないのに縮みしろを残すと、
// 表を分割したページで、表の最後の行が脚注の上の空きに食い込む。セルの脚注のほか、p 列（区切り行の長い表）の
// 脚注と、キャプション・見出し行の脚注（\footnotetext[番号] で出す）も数える
func TestShortTableWithFootnotesKeepsFootnoteGap(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	word := regexp.MustCompile(`yMin="([\d.]+)" xMax="[\d.]+" yMax="([\d.]+)">([^<]*)<`)
	// 表の前の空き（spaces）は、判定から脚注の文の高さを外すと、表の最後の行が脚注の上の空きに食い込む値にする
	// （食い込むのは、空きが狭い範囲にあるときだけ。セル・p 列は 180〜182pt と 209〜211pt、キャプションと
	// 見出し行は 215.75〜216.5pt。表や脚注の組み方を変えると範囲がずれるので、判定を外した版で確かめ直す）
	cases := []struct {
		name, caption, head, sep, row string
		notes                         []string
		spaces                        []string
	}{
		{"セル", "上のキャプション", "| 列A | 列B |", "|---|---|", "| 行%[1]d[^n%[1]d] | あ |",
			[]string{"n1", "n2", "n3", "n4", "n5", "n6", "n7", "n8"}, []string{"180.5", "181", "181.5", "182", "209.5", "210", "210.5", "211"}},
		{"p列", "上のキャプション", "| 列A | 列B |", "|" + strings.Repeat("-", 40) + "|" + strings.Repeat("-", 40) + "|", "| 行%[1]d[^n%[1]d] | あ |",
			[]string{"n1", "n2", "n3", "n4", "n5", "n6", "n7", "n8"}, []string{"180.5", "181", "181.5", "182", "209.5", "210", "210.5", "211"}},
		{"キャプションと見出し行", "上のキャプション[^c]", "| 列A[^h1] | 列B[^h2] |", "|---|---|", "| 行%[1]d | あ |",
			[]string{"c", "h1", "h2"}, []string{"215.75", "216", "216.25", "216.5"}},
	}
	for _, c := range cases {
		for _, space := range c.spaces {
			t.Run(c.name+"・"+space, func(t *testing.T) {
				t.Parallel()
				var text strings.Builder
				for i := 0; i < 8; i++ {
					text.WriteString(strings.Repeat("ほんぶんの文章です。", 7) + "\n\n")
				}
				fmt.Fprintf(&text, "```{=latex}\n\\vspace*{%spt}\n```\n\n![t:%s]\n\n%s\n%s\n", space, c.caption, c.head, c.sep)
				for r := 1; r <= 8; r++ {
					fmt.Fprintf(&text, c.row+"\n", r)
				}
				text.WriteString("\nあとのだんらく。\n\n")
				for _, n := range c.notes {
					fmt.Fprintf(&text, "[^%s]: きゃくちゅう%s。\n\n", n, n)
				}
				dir := t.TempDir()
				input := filepath.Join(dir, "test.reportmd")
				output := filepath.Join(dir, "test.pdf")
				os.WriteFile(input, []byte(text.String()), 0o644)
				if _, err := Run(Options{Input: input, Output: output, Config: config.Default()}); err != nil {
					t.Fatal(err)
				}
				out, err := exec.Command("pdftotext", "-f", "1", "-l", "1", "-bbox", output, "-").Output()
				if err != nil {
					t.Fatal(err)
				}
				lastRow, firstNote := 0.0, 0.0
				for _, m := range word.FindAllStringSubmatch(string(out), -1) {
					top, _ := strconv.ParseFloat(m[1], 64)
					bottom, _ := strconv.ParseFloat(m[2], 64)
					if strings.HasPrefix(m[3], "行") && bottom > lastRow {
						lastRow = bottom
					}
					if strings.HasPrefix(m[3], "きゃくちゅう") && (firstNote == 0 || top < firstNote) {
						firstNote = top
					}
				}
				if lastRow == 0 || firstNote == 0 {
					t.Fatalf("1ページ目に表の行か脚注がない")
				}
				// 縮みしろを使わずに組んだときの間は約 10pt。食い込むと約 5pt になる
				if firstNote-lastRow < 9.5 {
					t.Errorf("表の最後の行と脚注の間が狭い（%.1fpt）", firstNote-lastRow)
				}
			})
		}
	}
}

// 表の中の脚注の文も、本文の脚注と同じ行送りで組む（表の文字の行送り \linespread{1} を脚注に持ち込まない）
func TestTableFootnoteLineSpacing(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	// 脚注の文は2行（5つの脚注が1ページめに余裕をもって収まるよう、長くしすぎない）
	long := strings.Repeat("ながいきゃくちゅうのぶんしょうです。", 5)
	for _, width := range []string{"auto", "full"} {
		t.Run(width, func(t *testing.T) {
			t.Parallel()
			// キャプション・見出し行・セル（l 列）・p 列（区切り行が長い表）の脚注を、それぞれ本文の脚注と比べる
			p := strings.Repeat("-", 40)
			text := "本文[^a]。\n\n![t:キャプション[^c]]\n\n| 列A[^h] | 列B |\n|---|---|\n| 行1[^b] | あ |\n\n" +
				"| 列C | 列D |\n|" + p + "|" + p + "|\n| 行2[^p] | い |\n\n[^a]: ほんぶん" + long +
				"\n\n[^c]: きゃぷしょん" + long + "\n\n[^h]: みだし" + long + "\n\n[^b]: せる" + long + "\n\n[^p]: ぴーれつ" + long + "\n"
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			os.WriteFile(input, []byte(text), 0o644)
			cfg := config.Default()
			cfg.Table.Width = width
			if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", "-f", "1", "-l", "1", "-bbox", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			// 脚注の文の各行の上端（脚注の番号の分だけずれた語は、同じ行として数えない）
			word := regexp.MustCompile(`yMin="([\d.]+)" xMax="[\d.]+" yMax="([\d.]+)">([^<]*)<`)
			names := []string{"ほんぶん", "きゃぷしょん", "みだし", "せる", "ぴーれつ"}
			lines := map[string][]float64{}
			heights := map[string]float64{} // 脚注の文の最初の語の高さ（文字の大きさ）
			cur := ""
			for _, m := range word.FindAllStringSubmatch(string(out), -1) {
				y, _ := strconv.ParseFloat(m[1], 64)
				y1, _ := strconv.ParseFloat(m[2], 64)
				found := false
				for _, name := range names {
					if strings.HasPrefix(m[3], name) {
						cur, found = name, true
						if _, ok := heights[name]; !ok {
							heights[name] = y1 - y
						}
					}
				}
				if cur == "" || !found && !strings.Contains(m[3], "きゃくちゅう") {
					continue
				}
				if n := len(lines[cur]); n == 0 || y-lines[cur][n-1] > 3 {
					lines[cur] = append(lines[cur], y)
				}
			}
			if len(lines["ほんぶん"]) < 2 {
				t.Fatalf("本文の脚注の文の行が足りない（%v）", lines["ほんぶん"])
			}
			body := lines["ほんぶん"][1] - lines["ほんぶん"][0]
			for _, name := range names[1:] {
				if _, ok := heights[name]; !ok {
					t.Errorf("表の脚注（%s）の文が1ページめにない", name)
					continue
				}
				if d := heights[name] - heights["ほんぶん"]; d < -0.3 || d > 0.3 {
					t.Errorf("表の脚注（%s）の文字の高さ（%.1fpt）が本文の脚注（%.1fpt）と違う", name, heights[name], heights["ほんぶん"])
				}
				if len(lines[name]) < 2 {
					t.Errorf("表の脚注（%s）の文の行が足りない（%v）", name, lines[name])
					continue
				}
				if d := lines[name][1] - lines[name][0] - body; d < -0.3 || d > 0.3 {
					t.Errorf("表の脚注（%s）の行送り（%.1fpt）が本文の脚注（%.1fpt）と違う", name, lines[name][1]-lines[name][0], body)
				}
			}
		})
	}
}

// width: full の表（xltabular）でも、本文の行の脚注の文は、その行と同じページに出す
func TestFullWidthTableFootnotesOnSamePage(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	for _, space := range []string{"150", "190", "230"} {
		t.Run(space, func(t *testing.T) {
			t.Parallel()
			var text strings.Builder
			for i := 0; i < 8; i++ {
				text.WriteString(strings.Repeat("ほんぶんの文章です。", 7) + "\n\n")
			}
			fmt.Fprintf(&text, "```{=latex}\n\\vspace*{%spt}\n```\n\n![t:上のキャプション]\n\n| 列A | 列B |\n|---|---|\n", space)
			for r := 1; r <= 8; r++ {
				fmt.Fprintf(&text, "| 行%d[^n%d] | あ |\n", r, r)
			}
			text.WriteString("\nあとのだんらく。\n\n")
			for r := 1; r <= 8; r++ {
				fmt.Fprintf(&text, "[^n%d]: きゃくちゅう%d。\n\n", r, r)
			}
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			os.WriteFile(input, []byte(text.String()), 0o644)
			cfg := config.Default()
			cfg.Table.Width = "full"
			if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			// pdftotext は、脚注の番号の前などに空白を入れるので、空白と改行を除いて探す
			pages := strings.Split(strings.NewReplacer(" ", "", "\n", "").Replace(string(out)), "\f")
			pageOf := func(s string) int {
				for i, page := range pages {
					if strings.Contains(page, s) {
						return i + 1
					}
				}
				return 0
			}
			for r := 1; r <= 8; r++ {
				row, note := pageOf(fmt.Sprintf("行%d", r)), pageOf(fmt.Sprintf("きゃくちゅう%d。", r))
				if row == 0 || row != note {
					t.Errorf("行%d（%dページ目）と脚注の文（%dページ目）が別のページにある", r, row, note)
				}
			}
		})
	}
}

// 表の終わりでページを組み直すときは、\maxdepth を表の前の値に戻す（longtable は表の脚があると 0 にするので、
// そのままだと、表のあとの段落の最後の行の深さがページの下端に収まらず、段落が次のページに送られる）
func TestLongTableRestoresMaxDepth(t *testing.T) {
	latexReady(t)
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	input := filepath.Join(dir, "test.reportmd")
	os.WriteFile(input, []byte("前。\n\n```{=latex}\n\\tracingpages=1\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n後。\n"), 0o644)
	if _, err := Run(Options{Input: input, Output: filepath.Join(dir, "test.pdf"), Config: config.Default(), WorkDir: work}); err != nil {
		t.Fatal(err)
	}
	logs, _ := filepath.Glob(filepath.Join(work, "*.log"))
	found := false
	for _, name := range logs {
		log, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(log), "max depth=") {
			found = true
		}
		if strings.Contains(string(log), "max depth=0.0") {
			t.Errorf("\\maxdepth が 0 のままページを組んだ（%s）", name)
		}
	}
	if !found {
		t.Fatal("ログにページの組み立ての記録（\\tracingpages）がない")
	}
}

// 段落の見出し（####）の直後の表も、見出しと表の最初のまとまりが入らなければ、一緒に次のページに送る
func TestLongTableAfterRunInHeading(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	paragraph := strings.Repeat("ほんぶんの文章です。", 30) + "\n\n"
	var rows strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&rows, "| r%d | x |\n", i)
	}
	for n := 9; n <= 11; n++ {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			text := strings.Repeat(paragraph, n) + "#### 小見出し\n\n| 列 | B |\n|---|---|\n" + rows.String() + "\n後。\n"
			os.WriteFile(input, []byte(text), 0o644)
			if _, err := Run(Options{Input: input, Output: output, Config: config.Default()}); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("pdftotext", output, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			firstRow := regexp.MustCompile(`(?m)^r1$`)
			for i, page := range strings.Split(string(out), "\f") {
				if strings.Contains(page, "小見出し") && !firstRow.MatchString(page) {
					t.Errorf("見出しだけが %d ページ目に残った", i+1)
				}
			}
		})
	}
}

// buildPDF は、文書を PDF にして、そのパスを返す（ビルドに失敗したら、テストを終える）
func buildPDF(t *testing.T, text string, cfg *config.Config) string {
	t.Helper()
	dir := t.TempDir()
	input := filepath.Join(dir, "test.reportmd")
	output := filepath.Join(dir, "test.pdf")
	if err := os.WriteFile(input, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
		t.Fatal(err)
	}
	return output
}

// ruleRight は、PDF の1ページ目の横の罫線の右端（pt）を、上から順に返す
func ruleRight(t *testing.T, pdf string) []float64 {
	t.Helper()
	const dpi = 144
	data, err := exec.Command("pdftoppm", "-gray", "-r", strconv.Itoa(dpi), "-f", "1", "-l", "1", pdf).Output()
	if err != nil {
		t.Fatal(err)
	}
	var width, height, max int
	if _, err := fmt.Sscanf(string(data[:min(len(data), 40)]), "P5\n%d %d\n%d\n", &width, &height, &max); err != nil {
		t.Fatal(err)
	}
	pixels := data[len(data)-width*height:]
	var rights []float64
	inRule := false
	for y := 0; y < height; y++ {
		run, best, right := 0, 0, 0
		for x, p := range pixels[y*width : (y+1)*width] {
			if p < 200 {
				run++
				if run > best {
					best, right = run, x+1
				}
			} else {
				run = 0
			}
		}
		if rule := best > 40; rule && !inRule { // 文字の横の線より長い、続いた線
			rights = append(rights, float64(right)*72/dpi)
			inRule = true
		} else if !rule {
			inRule = false
		}
	}
	return rights
}

// 表のセルの中の表は、外側の表と列の数が違っても、内側の表の幅で罫線を引くこと
func TestNestedTableRules(t *testing.T) {
	latexReady(t)
	for _, tool := range []string{"pdftotext", "pdftoppm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " がありません")
		}
	}
	const sep = "+--------------------------+----------+\n"
	word := regexp.MustCompile(`xMax="([\d.]+)"[^>]*>END<`)
	cases := map[string][3]string{
		"1列": {"| END |", "|-----|", "| 1   |"},
		"3列": {"| a | b | END |", "|---|---|-----|", "| 1 | 2 | 3   |"},
	}
	for name, inner := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			text := sep + "| 外                       | B        |\n" + strings.ReplaceAll(sep, "-", "=")
			for _, line := range inner {
				text += fmt.Sprintf("| %-24s |          |\n", line)
			}
			pdf := buildPDF(t, text+sep, config.Default())
			out, err := exec.Command("pdftotext", "-bbox", pdf, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			m := word.FindStringSubmatch(string(out))
			if m == nil {
				t.Fatalf("内側の表の見出しがない:\n%s", out)
			}
			end, _ := strconv.ParseFloat(m[1], 64)
			// 外側の上端・見出しの下、内側の上端・見出しの下・下端、外側の下端
			rights := ruleRight(t, pdf)
			if len(rights) != 6 {
				t.Fatalf("罫線は6本のはず: %v", rights)
			}
			for _, right := range rights[2:5] {
				if right < end || right > end+20 {
					t.Errorf("内側の罫線の右端 %.1f が、最後の列の右端 %.1f と合わない", right, end)
				}
			}
		})
	}
}

// 表のセルの脚注にコードブロックがあっても組版でき、コードの文字がそのまま出ること。長い表は分割すること
func TestTableCellFootnoteCode(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	const note = "\n[^c]: コードの脚注。\n\n    ```%s\n    a_b # c %% \\x {y}\n\n    second   line\n    ```\n\n    あとの段落。\n"
	rows := strings.Repeat("| 行 | x |\n", 60)
	tables := map[string]string{
		"見出し":  "| 列[^c] | B |\n|---|---|\n" + rows,
		"本文":   "| 列 | B |\n|---|---|\n| 1[^c] | 2 |\n" + rows,
		"p列":   "| 列[^c] | B |\n|" + strings.Repeat("-", 60) + "|" + strings.Repeat("-", 60) + "|\n" + strings.Repeat("| 行 | "+strings.Repeat("ながい文", 20)+" |\n", 30),
		"項目の中": "- | 列[^c] | B |\n  |---|---|\n  | 1 | 2 |\n",
		// 本文の脚注にもコードブロックがあると、Pandoc が \VerbatimFootnotes で \footnote を変える
		"本文の脚注にもコード": "本文[^d]。\n\n| 列[^c] | B |\n|---|---|\n" + rows + "\n[^d]: 別の脚注。\n\n    ```\n    other\n    ```\n",
	}
	spaces := regexp.MustCompile(` +`) // コードの空白の幅は、-layout が数える空白の数と合わないことがある
	for name, table := range tables {
		for _, lang := range []string{"", "python"} {
			for _, width := range []string{"auto", "full"} {
				t.Run(name+"・"+lang+"・"+width, func(t *testing.T) {
					t.Parallel()
					cfg := config.Default()
					cfg.Table.Width = width
					pdf := buildPDF(t, table+fmt.Sprintf(note, lang), cfg)
					out, err := exec.Command("pdftotext", "-layout", pdf, "-").Output()
					if err != nil {
						t.Fatal(err)
					}
					for _, want := range []string{"コードの脚注。", `a_b # c % \x {y}`, "second line", "あとの段落。"} {
						if name == "項目の中" && width == "auto" {
							break // 分割しない tabular の脚注の文は、コードがなくても出ない（ビルドできることだけを確かめる）
						}
						if got := strings.Count(spaces.ReplaceAllString(string(out), " "), want); got != 1 {
							t.Errorf("%q は1回のはず: %d 回\n%s", want, got, out)
						}
					}
					if pages := strings.Count(string(out), "\f"); name != "項目の中" && pages < 2 {
						t.Errorf("表が分割されていない: %d ページ", pages)
					}
				})
			}
		}
	}
}

// 見出しのセルの id は、くり返す見出しには付けない（リンクが最後のページに飛ばない）
func TestLongTableHeadAnchorOnFirstPage(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdfinfo"); err != nil {
		t.Skip("pdfinfo がありません")
	}
	head := "| [列]{#hid} | 生の`\\hypertarget{raw}{字}\\label{rawlabel}`{=latex} |\n|---|---|\n"
	text := "[列](#hid)。\n\n" + head + strings.Repeat("| 1 | 2 |\n", 100)
	for _, width := range []string{"auto", "full"} {
		t.Run(width, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			input := filepath.Join(dir, "test.reportmd")
			output := filepath.Join(dir, "test.pdf")
			work := filepath.Join(dir, "work")
			os.WriteFile(input, []byte(text), 0o644)
			cfg := config.Default()
			cfg.Table.Width = width
			if _, err := Run(Options{Input: input, Output: output, Config: cfg, WorkDir: work}); err != nil {
				t.Fatal(err)
			}
			dests, err := exec.Command("pdfinfo", "-dests", output).Output()
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"hid", "raw"} {
				if !regexp.MustCompile(`(?m)^\s*1 \[.*"` + id + `"$`).Match(dests) {
					t.Errorf("%s の行き先が1ページ目にない:\n%s", id, dests)
				}
			}
			log, err := os.ReadFile(filepath.Join(work, texName+".log"))
			if err != nil {
				t.Fatal(err)
			}
			for _, warning := range []string{"multiply defined", "already defined", "duplicate"} {
				if strings.Contains(string(log), warning) {
					t.Errorf("ログに %q の警告がある", warning)
				}
			}
			aux, _ := os.ReadFile(filepath.Join(work, texName+".aux"))
			if got := strings.Count(string(aux), `\newlabel{rawlabel}`); got != 1 {
				t.Errorf("ラベルは1回のはず: %d 回", got)
			}
		})
	}
}

// 表のセルの脚注の中のコードブロックでも、行番号（numberLines・startFrom）が出て、id の行き先がコードの位置になること
func TestTableCellFootnoteCodeAttributes(t *testing.T) {
	latexReady(t)
	for _, tool := range []string{"pdftotext", "pdfinfo"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " がありません")
		}
	}
	for name, lang := range map[string]string{"言語名あり": ".python ", "言語名なし": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			text := "[リンク](#cid)\n\n" + strings.Repeat("段落。\n\n", 80) + "| 列[^c] | B |\n|---|---|\n| 1[^d] | 2 |\n\n" +
				"[^c]: 見出し。\n\n    ```{#cid " + lang + ".numberLines startFrom=\"57\"}\n    a = 1\n    b = 2\n    ```\n\n" +
				"[^d]: セル。\n\n    ```\n    c = 3\n    ```\n"
			pdf := buildPDF(t, text, config.Default())
			out, err := exec.Command("pdftotext", "-layout", pdf, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{`(?m)^\s*57\s+a = 1`, `(?m)^\s*58\s+b = 2`, `(?m)^\s*c = 3`} {
				if !regexp.MustCompile(want).Match(out) {
					t.Errorf("%s が合わない:\n%s", want, out)
				}
			}
			page := 1 + strings.Count(string(out[:max(strings.Index(string(out), "a = 1"), 0)]), "\f")
			dests, err := exec.Command("pdfinfo", "-dests", pdf).Output()
			if err != nil {
				t.Fatal(err)
			}
			if page < 2 || !regexp.MustCompile(fmt.Sprintf(`(?m)^\s*%d \[.*"cid"$`, page)).Match(dests) {
				t.Errorf("cid の行き先が、コードのある %d ページ目にない:\n%s", page, dests)
			}
		})
	}
}

// PDF から取り出したコードが、書いたとおりの文字になる（issue #25）。
// 既定の等幅フォントでは、「-」が「‑」（U+2011）、「|」が「￨」（U+FFE8）として取り出されていた。
func TestPDFCodeTextAsWritten(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext が見つかりません")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "report.reportmd")
	output := filepath.Join(dir, "report.pdf")
	text := "本文の `docker run --rm x | shasum` です。\n\n```\ndocker run --rm image | shasum -a 256\n```\n"
	os.WriteFile(input, []byte(text), 0o644)
	if _, err := Run(Options{Input: input, Output: output, Config: config.Default()}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("pdftotext", "-enc", "UTF-8", output, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"docker run --rm x | shasum", "docker run --rm image | shasum -a 256"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q が取り出せない:\n%s", want, got)
		}
	}
	for _, bad := range []string{"\u2011", "\uFFE8"} {
		if strings.Contains(got, bad) {
			t.Errorf("%U が含まれる:\n%s", []rune(bad)[0], got)
		}
	}
}

// pdfActualTexts は、PDF に書かれた ActualText を、出てきた順に返す
func pdfActualTexts(t *testing.T, pdf string) []string {
	t.Helper()
	data, err := os.ReadFile(pdf)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, stream := range regexp.MustCompile(`(?s)stream\r?\n(.*?)endstream`).FindAllSubmatch(data, -1) {
		r, err := zlib.NewReader(bytes.NewReader(stream[1]))
		if err != nil {
			continue // 圧縮していないもの
		}
		content, _ := io.ReadAll(r)
		for _, m := range regexp.MustCompile(`(?s)/ActualText\s*\(((?:\\.|[^\\)])*)\)`).FindAllSubmatch(content, -1) {
			raw := regexp.MustCompile(`(?s)\\([0-7]{1,3}|.)`).ReplaceAllFunc(m[1], func(b []byte) []byte {
				if n, err := strconv.ParseUint(string(b[1:]), 8, 8); err == nil {
					return []byte{byte(n)}
				}
				return b[1:]
			})
			if rest, ok := bytes.CutPrefix(raw, []byte{0xFE, 0xFF}); ok { // UTF-16BE
				var units []uint16
				for i := 0; i+1 < len(rest); i += 2 {
					units = append(units, uint16(rest[i])<<8|uint16(rest[i+1]))
				}
				raw = []byte(string(utf16.Decode(units)))
			}
			texts = append(texts, string(raw))
		}
	}
	return texts
}

// ActualText は、字形を共有する文字だけに、1文字ずつ付ける（issue #37）。
// 英単語ごとに付くと、PDF ビューアが単語の中の文字の位置を決められず、範囲選択の色が文字とずれる。
func TestPDFActualTextPerCharacter(t *testing.T) {
	latexReady(t)
	pdf := buildPDF(t, "# Settings の `git --version`\n\n本文の Ubuntu と OK と **GitHub-Actions** と `docker run --rm x || y` と日本語です。\n\n"+
		"```\ngit --version | shasum -a 256\n```\n\n```sh\ngit --version | grep -v foo || echo $HOME\n```\n", config.Default())
	count := map[string]int{}
	for _, text := range pdfActualTexts(t, pdf) {
		count[text]++
	}
	// 見出し 2、本文 1、文中のコード 2、コードブロック 3、色付きのコード 3
	if want := map[string]int{"-": 11, "|": 6}; !reflect.DeepEqual(count, want) {
		t.Errorf("ActualText は「-」と「|」に1文字ずつ付ける\n期待: %v\n結果: %v", want, count)
	}
}

// 既定のフォントで別の文字と字形を共有する文字は、本文・見出し・コードのどこからコピーしても、書いたとおりになる。
func TestPDFSharedGlyphTextAsWritten(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext が見つかりません")
	}
	pdf := buildPDF(t, "# 見出し-a\\_b \"foo\"\n\n10〜20\n\nfile\\_name\n\nx\\~y\n\nx‑y\n\n文中の `a①b` です。\n\n```\n①②⑩❶〜…逸脱⓪➡∕\n```\n", config.Default())
	out, err := exec.Command("pdftotext", "-enc", "UTF-8", pdf, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ReplaceAll(string(out), " ", "")
	for _, want := range []string{"見出し-a_b``foo", "10〜20", "file_name", "x~y", "a①b", "①②⑩❶〜…逸脱⓪➡∕", "x‑y"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q が取り出せない:\n%s", want, got)
		}
	}
}

type pdfWord struct {
	text        string
	left, right float64
}

// pdfWords は、PDF の語とその左右の端（pt）を返す
func pdfWords(t *testing.T, pdf string) []pdfWord {
	t.Helper()
	out, err := exec.Command("pdftotext", "-bbox", pdf, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	var words []pdfWord
	for _, m := range regexp.MustCompile(`<word xMin="([0-9.]+)"[^>]* xMax="([0-9.]+)"[^>]*>([^<]*)<`).FindAllStringSubmatch(string(out), -1) {
		left, _ := strconv.ParseFloat(m[1], 64)
		right, _ := strconv.ParseFloat(m[2], 64)
		words = append(words, pdfWord{m[3], left, right})
	}
	return words
}

// checkRightMargin は、文字が右の余白（既定の設定）にはみ出していないことを確かめる
func checkRightMargin(t *testing.T, pdf string) {
	t.Helper()
	const right = 595.28 - 25*72/25.4 // A4 の幅から、既定の右の余白を引いた位置
	for _, w := range pdfWords(t, pdf) {
		if w.right > right+3 { // 行末の「-」は、microtype が余白に少し出す
			t.Errorf("%q が右の余白にはみ出した（%.1f > %.1f）", w.text, w.right, right)
		}
	}
}

// コードブロックでは、空白のない長い行も枠の中で折り返す（本文の英単語を分割しない設定を、折り返しに及ぼさない）。
func TestPDFLongCodeLineWraps(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext が見つかりません")
	}
	code := "https://example.com/" + strings.Repeat("abcdef/", 30) + "\n" + strings.Repeat("日本語", 40) + "\n"
	pdf := buildPDF(t, "```\n"+code+"```\n\n```sh\n"+strings.Repeat(`"$A"`, 50)+"\n```\n", config.Default())
	checkRightMargin(t, pdf)
}

// 分割を許す所でも、ハイフン付きの語の前半（command-line の command）は分割しない（「-」の前の区切りを空の箱にしているため）。
func TestPDFHyphenatedWordKeepsFirstHalf(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext が見つかりません")
	}
	const n = 60
	pdf := buildPDF(t, "```{=latex}\n\\hyphenpenalty=50 \\emergencystretch=3em\n```\n\n"+strings.Repeat("command-line considerable a internationalization-ready of considerable ", n)+"\n", config.Default())
	out, err := exec.Command("pdftotext", "-layout", "-enc", "UTF-8", pdf, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"command-", "internationalization-"} {
		if c := strings.Count(string(out), word); c != n {
			t.Errorf("%q が途中で分割された（%d 個のうち %d 個だけ残る）:\n%s", word, n, c, out)
		}
	}
}

// 表の狭い列では、列に収まらない英単語だけを分割し、隣の列に重ねない。収まる単語は分割しない。
func TestPDFNarrowColumnWords(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext が見つかりません")
	}
	table := "| 左 | 右 |\n|---|------------------|\n| the internationalization of a word | 右列" + strings.Repeat("の長い説明", 20) + " |\n"
	for _, width := range []string{"auto", "full"} {
		t.Run(width, func(t *testing.T) {
			cfg := config.Default()
			cfg.Table.Width = width
			words := pdfWords(t, buildPDF(t, table, cfg))
			column := 0.0
			for _, w := range words {
				if strings.HasPrefix(w.text, "右列") {
					column = w.left
				}
			}
			if column == 0 {
				t.Fatalf("右の列が見つからない: %v", words)
			}
			whole := false
			for _, w := range words {
				if w.left < column && w.right > column {
					t.Errorf("%q が右の列（%.1f）に重なった（右端 %.1f）", w.text, column, w.right)
				}
				whole = whole || w.text == "word"
			}
			if !whole {
				t.Errorf("列に収まる word が分割された: %v", words)
			}
		})
	}
}

// 英単語は行末で分割せず、次の行に送る（行は右の余白にはみ出さない）。ハイフン付きの語は、元の「-」の所でだけ折り返す。
func TestPDFHyphenation(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext が見つかりません")
	}
	const n = 60
	words := strings.TrimSpace(strings.Repeat("command-line considerable a internationalization-ready of considerable ", n))
	for name, text := range map[string]string{
		"本文": words, "リスト": "- " + words, "引用": "> " + words, "脚注": "本文[^1]\n\n[^1]: " + words,
	} {
		t.Run(name, func(t *testing.T) {
			pdf := buildPDF(t, text+"\n", config.Default())
			out, err := exec.Command("pdftotext", "-layout", "-enc", "UTF-8", pdf, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			for word, want := range map[string]int{"command-": n, "internationalization-": n, "considerable": 2 * n} {
				if c := strings.Count(got, word); c != want {
					t.Errorf("%q が途中で分割された（%d 個のうち %d 個だけ残る）:\n%s", word, want, c, got)
				}
			}
			checkRightMargin(t, pdf)
			for _, actual := range pdfActualTexts(t, pdf) {
				if actual != "-" {
					t.Fatalf("ActualText は「-」だけに付ける: %q", actual)
				}
			}
		})
	}
}

// 本文の「…」は、Pandoc が \ldots にする。本文が Noto Serif CJK JP のように「…」と「⋯」で字形を共有するフォントでも、書いたとおりになる。
func TestPDFEllipsisAsWritten(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext が見つかりません")
	}
	cfg := config.Default()
	cfg.Font.Main = "Noto Serif CJK JP"
	if CheckFonts(cfg) != nil {
		t.Skip("フォントがありません: " + cfg.Font.Main)
	}
	pdf := buildPDF(t, "待つ…と wait…more\n", cfg)
	out, err := exec.Command("pdftotext", "-enc", "UTF-8", pdf, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(string(out), " ", ""); !strings.Contains(got, "待つ…とwait…more") {
		t.Errorf("「…」が取り出せない:\n%s", got)
	}
	if got := pdfActualTexts(t, pdf); !reflect.DeepEqual(got, []string{"…", "…"}) {
		t.Errorf("ActualText は「…」に1文字ずつ付ける: %q", got)
	}
}

// ActualText を付ける文字の前後のアキ（和文との間など）は、付けないときと同じにする。
func TestActualTextKeepsSpacing(t *testing.T) {
	latexReady(t)
	var body strings.Builder
	body.WriteString("```{=latex}\n\\makeatletter\n")
	for _, text := range []string{"日本|日本", "日本-日本", "日本①日本", "終|。", "「-」", "a-b|c", "1--2", "日本-", "|日本", "「〜」…。日"} {
		body.WriteString(`\setbox\z@\hbox{` + text + `}\setbox\tw@\hbox{\XeTeXcharclass` + "`" + `\-=\XeTeXcharclass` + "`" + `\/ \XeTeXcharclass` + "`" + `\|=\z@\XeTeXcharclass` + "`①=\\z@" +
			`\let\CJKsymbol\@firstofone\let\CJKpunctsymbol\@firstofone ` + text + `}` +
			`\dimen@\dimexpr\wd\z@-\wd\tw@\relax\ifdim\dimen@<\z@\dimen@-\dimen@\fi\ifdim\dimen@>.01pt \errmessage{` + text + `: \the\wd\z@, \the\wd\tw@}\fi` + "\n")
	}
	body.WriteString("\\makeatother\n```\n\n本文\n")
	buildPDF(t, body.String(), config.Default()) // 幅が違えば、LaTeX のエラーでビルドに失敗する
}

// 脚注のある表がページの境目に来ても、体裁が崩れないこと。
//   - 表の前で改ページされたときに、くり返し用の見出し行と下端の線を出さない
//   - 表の終わりで脚注の文が次のページに続くときに、見出し行のないページができない
//   - 脚注だけのページのあとで、見出し行が二重にならない
//
// 表の前の段落の数を変えて、境目の前後を調べる
func TestTableFootnotesAtPageBoundary(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	long := strings.Repeat("長い文。", 60)
	code := "。\n\n    ```\n    a\n    b\n    ```"
	cases := []struct {
		name, before, width    string
		head, first, last      string // 見出し行・最初の行・最後の行の脚注の文（なければ空）
		rows                   int
		minParagraph, maxCount int
	}{
		{"見出しのあと", "#1 節の題\n\n", "auto", "見出注。", "行注。", "", 10, 30, 3},
		{"段落のあと", "", "auto", "見出注。", "行注。", "", 10, 31, 3},
		{"見出し行の長い脚注", "#1 節の題\n\n", "auto", "見出注。" + long, "", "", 10, 26, 4},
		{"最初の行の長い脚注・full", "", "full", "", "行注。" + long, "", 10, 27, 4},
		{"最後の行・full", "", "full", "", "", "末注。" + strings.Repeat("セル注の文。", 20), 8, 26, 4},
		{"最後の行のコード", "", "auto", "", "", "末注" + code, 8, 26, 4},
		{"最後の行・長い表", "", "auto", "", "", "末注。" + long, 60, 14, 5},
		// 脚注だけのページができ、そのあとに表が続く
		{"1ページを超える脚注", "", "auto", "", "行注。" + strings.Repeat("長い文。", 1300), "末注。", 8, 14, 3},
	}
	row := regexp.MustCompile(`(?m)^\s*r\d+`)
	header := regexp.MustCompile(`欄\d?\s+KEY`)
	for _, c := range cases {
		for paragraphs := c.minParagraph; paragraphs < c.minParagraph+c.maxCount; paragraphs++ {
			t.Run(fmt.Sprintf("%s・段落%d個", c.name, paragraphs), func(t *testing.T) {
				t.Parallel()
				var text, notes strings.Builder
				note := func(id, body string) string {
					if body == "" {
						return ""
					}
					fmt.Fprintf(&notes, "\n[^%s]: %s\n", id, body)
					return "[^" + id + "]"
				}
				for i := 0; i < paragraphs; i++ {
					fmt.Fprintf(&text, "段落%d。\n\n", i)
				}
				fmt.Fprintf(&text, "%s| 欄%s | KEY |\n|---|---|\n", c.before, note("h", c.head))
				for i := 0; i < c.rows; i++ {
					mark := ""
					if i == 0 {
						mark = note("f", c.first)
					} else if i == c.rows-1 {
						mark = note("l", c.last)
					}
					fmt.Fprintf(&text, "| r%d%s | v |\n", i, mark)
				}
				cfg := config.Default()
				cfg.Table.Width = c.width
				pdf := buildPDF(t, text.String()+"\n表のあと。\n"+notes.String(), cfg)
				out, err := exec.Command("pdftotext", "-layout", pdf, "-").Output()
				if err != nil {
					t.Fatal(err)
				}
				rows, lastRow := 0, regexp.MustCompile(fmt.Sprintf(`(?m)^\s*r%d`, c.rows-1))
				for i, page := range strings.Split(string(out), "\f") {
					n := len(row.FindAllString(page, -1))
					rows += n
					want := 0
					if n > 0 {
						want = 1
					}
					if got := len(header.FindAllString(page, -1)); got != want {
						t.Errorf("%d ページ目：表の行が %d 行あり、見出し行は %d 回のはず: %d 回\n%s", i+1, n, want, got, page)
					}
					// 脚注の文は、番号のある行と同じページから始まる
					first := regexp.MustCompile(`(?m)^\s*r0`).MatchString(page)
					for text, here := range map[string]bool{"見出注": first && c.head != "", "行注": first && c.first != "",
						"末注": lastRow.MatchString(page) && c.last != ""} {
						if strings.Contains(page, text) != here {
							t.Errorf("%d ページ目：脚注 %q が、番号と別のページにある\n%s", i+1, text, page)
						}
					}
				}
				if rows != c.rows {
					t.Errorf("表の行の数: %d", rows)
				}
			})
		}
	}
}

// 1ページを超える脚注のすぐあとに別の脚注があっても、表の前に白紙のページができないこと
func TestNoBlankPageBeforeTableWithLongFootnote(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	long := "始。" + strings.Repeat("長い文。", 600)
	cases := map[string]string{
		"最初の行と次の行":  "| 欄 | KEY |\n|---|---|\n| r0[^a] | v |\n| r1[^b] | v |\n| r2 | v |\n",
		"見出し行と最初の行": "| 欄[^a] | KEY |\n|---|---|\n| r0[^b] | v |\n| r1 | v |\n| r2 | v |\n",
	}
	for name, table := range cases {
		for _, width := range []string{"auto", "full"} {
			for _, paragraphs := range []int{3, 20} {
				t.Run(fmt.Sprintf("%s・%s・段落%d個", name, width, paragraphs), func(t *testing.T) {
					t.Parallel()
					cfg := config.Default()
					cfg.Table.Width = width
					text := strings.Repeat("段落。\n\n", paragraphs) + table + "\nあと。\n\n[^a]: " + long + "\n\n[^b]: 短い注。\n"
					out, err := exec.Command("pdftotext", "-layout", buildPDF(t, text, cfg), "-").Output()
					if err != nil {
						t.Fatal(err)
					}
					pages := strings.Split(strings.TrimSuffix(string(out), "\f"), "\f")
					for i, page := range pages {
						if regexp.MustCompile(`^\s*\d*\s*$`).MatchString(page) {
							t.Errorf("%d ページ目が白紙", i+1)
						}
					}
					for want, count := range map[string]int{"KEY": 1, "長": 600, "短い注": 1} {
						// 文は行やページの途中で切れる（間にページ番号が入る）ので、空白を除き、長い文は1文字で数える
						if got := strings.Count(strings.Join(strings.Fields(string(out)), ""), want); got != count {
							t.Errorf("%q は %d 回のはず: %d 回", want, count, got)
						}
					}
				})
			}
		}
	}
}

// 表（下端の線がない・行の間の線より細い、下にキャプションがある）が、ページの下端の近くで終わっても、
// 行のあるページに見出し行が1回ずつ出て、見出し行だけのページができないこと
func TestTableEndNearPageBottom(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	cases := []struct {
		name           string
		rules          map[string]any
		caption        string  // 表の下に置くキャプション（なければ空）
		from, to, step float64 // 表の前の段落から下の、ページの残りの高さ（pt）
	}{
		{"下端の線なし", map[string]any{"bottom": false}, "", 211, 219, 1.5},
		{"下端の線なし・行の間の線あり", map[string]any{"bottom": false, "rows": "0.4pt"}, "", 215, 222, 1.5},
		// 表の脚の高さが負だと、表の全体が入るのに、見出し行だけのページができる
		{"下端の線なし・行の間の線あり・全体が入る", map[string]any{"bottom": false, "rows": "0.4pt"}, "", 222.4, 223.6, 0.3},
		{"下端の線が行の間の線より細い", map[string]any{"bottom": "0.2pt", "rows": "1pt"}, "", 225.6, 227.6, 0.4},
		{"下のキャプション", nil, "キャ gyp", 238.4, 240.4, 0.4},
		{"下のキャプション・下端の線なし", map[string]any{"bottom": false}, "キャ gyp", 236.8, 239.2, 0.4},
		{"下のキャプション・数式", nil, "式 $\\dfrac{a}{b}$", 238, 250, 1},
	}
	row := regexp.MustCompile(`(?m)^\s*r\d`)
	for _, c := range cases {
		for i := 0; c.from+float64(i)*c.step <= c.to; i++ {
			rest := c.from + float64(i)*c.step
			t.Run(fmt.Sprintf("%s・%.1fpt", c.name, rest), func(t *testing.T) {
				t.Parallel()
				cfg := config.Default()
				cfg.Table.Rules = maps.Clone(cfg.Table.Rules)
				maps.Copy(cfg.Table.Rules, c.rules)
				caption := ""
				if c.caption != "" {
					cfg.Caption.TablePosition = "bottom"
					caption = "![t:" + c.caption + "]\n"
				}
				text := fmt.Sprintf("```{=latex}\n\\clearpage\\vspace*{\\dimexpr\\textheight-%.1fpt}\n```\n\n始。\n\n%s| 欄 | KEY |\n|---|---|\n", rest, caption)
				for r := 0; r < 10; r++ {
					text += fmt.Sprintf("| r%d | v |\n", r)
				}
				out, err := exec.Command("pdftotext", "-layout", buildPDF(t, text+"\nあと。\n", cfg), "-").Output()
				if err != nil {
					t.Fatal(err)
				}
				rows := 0
				for i, page := range strings.Split(string(out), "\f") {
					n, heads := len(row.FindAllString(page, -1)), strings.Count(page, "KEY")
					rows += n
					if want := min(n, 1); heads != want {
						t.Errorf("%d ページ目：表の行が %d 行あり、見出し行は %d 回のはず: %d 回", i+1, n, want, heads)
					}
				}
				if rows != 10 {
					t.Errorf("表の行の数: %d", rows)
				}
			})
		}
	}
}

// 表のセル・見出し・キャプションの脚注の中に表があっても、組版でき、脚注の表が1回だけ出ること
func TestTableInTableFootnote(t *testing.T) {
	latexReady(t)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	const pipe = "\n[^%[1]s]: 注%[1]s。\n\n    | IN%[1]s | y |\n    |---|---|\n    | VAL%[1]s | 2 |\n"
	// 列の幅が決まっている表（p 列）
	const grid = "\n[^%[1]s]: 注%[1]s。\n\n    +-------+-----+\n    | IN%[1]s   | y   |\n    +=======+=====+\n    | VAL%[1]s  | 2   |\n    +-------+-----+\n"
	const wide = "------------------------------------------------------------"
	cases := map[string]struct {
		text string
		ids  []string
	}{
		"本文のセル":         {"| 列 | b |\n|---|---|\n| 1[^c] | 2 |\n", []string{"c"}},
		"見出しのセル":        {"| 列[^h] | b |\n|---|---|\n| 1 | 2 |\n", []string{"h"}},
		"見出しと本文とキャプション": {"![t:題[^t]]\n| 列[^h] | b |\n|---|---|\n| 1[^c] | 2[^d] |\n", []string{"t", "h", "c", "d"}},
		"p列":  {"| 列[^h] | b |\n|" + wide + "|" + wide + "|\n| 1[^c] | 2 |\n", []string{"h", "c"}},
		"長い表": {"| 列 | b |\n|---|---|\n" + strings.Repeat("| x | y |\n", 60) + "| 1[^c] | 2 |\n", []string{"c"}},
	}
	for name, c := range cases {
		for _, style := range [][3]string{{"auto", "パイプ表", pipe}, {"auto", "グリッド表", grid}, {"full", "パイプ表", pipe}, {"full", "グリッド表", grid}} {
			width, note := style[0], style[2]
			t.Run(name+"・"+width+"・"+style[1], func(t *testing.T) {
				t.Parallel()
				text := c.text
				for _, id := range c.ids {
					text += fmt.Sprintf(note, id)
				}
				cfg := config.Default()
				cfg.Table.Width = width
				// 脚注に表のある表のあとでも、ふつうの表が組めること
				text += "\nあと。\n\n| 後 | b |\n|---|---|\n| AFTER | 2 |\n"
				out, err := exec.Command("pdftotext", "-layout", buildPDF(t, text, cfg), "-").Output()
				if err != nil {
					t.Fatal(err)
				}
				wants := []string{"AFTER"}
				for _, id := range c.ids {
					wants = append(wants, "IN"+id, "VAL"+id)
				}
				for _, want := range wants {
					if got := strings.Count(string(out), want); got != 1 {
						t.Errorf("%q は1回のはず: %d 回\n%s", want, got, out)
					}
				}
			})
		}
	}
}

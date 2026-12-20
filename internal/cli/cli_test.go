package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"reportmd/internal/build"
)

// syncBuffer は、監視中のゴルーチンからも安全に書き込めるバッファ。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func runCLI(args ...string) (int, string, string) {
	var out, err syncBuffer
	code := (&CLI{Stdout: &out, Stderr: &err}).Run(args)
	return code, out.String(), err.String()
}

func writeFile(t *testing.T, dir, name, text string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func contains(t *testing.T, label, s, want string) {
	t.Helper()
	if !strings.Contains(s, want) {
		t.Errorf("%s に %q が含まれるはず:\n%s", label, want, s)
	}
}

// pdfReady は、PDF まで作れる環境（Pandoc・XeLaTeX・xeCJK・既定のフォント）かどうか。
func pdfReady(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"pandoc", "xelatex", "kpsewhich", "fc-list"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("PDF 生成に必要なツールがありません: " + tool)
		}
	}
	if out, _ := exec.Command("kpsewhich", "xeCJK.sty").Output(); strings.TrimSpace(string(out)) == "" {
		t.Skip("xeCJK がありません")
	}
	out, _ := exec.Command("fc-list", ":", "family").Output()
	fonts := strings.ToLower(string(out))
	for _, font := range []string{"ipaexmincho", "ipaexgothic", "noto sans mono cjk jp"} {
		if !strings.Contains(fonts, font) {
			t.Skip("既定のフォントがありません: " + font)
		}
	}
}

// withoutPandocNote は、Pandoc がない環境で check が出す注意（参照を調べていない）を取り除く。
// Pandoc があれば、そのまま返す（注意が出たら、テストで見つけられるように）。
func withoutPandocNote(errOut string) string {
	if _, err := exec.LookPath("pandoc"); err == nil {
		return errOut
	}
	return strings.Replace(errOut, "（Pandoc が見つからないため、図表・数式の参照は調べていません）\n", "", 1)
}

func pandocReady(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("pandoc"); err != nil {
		t.Skip("Pandoc がありません")
	}
}

func pdfText(t *testing.T, pdf string) string {
	t.Helper()
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext がありません")
	}
	out, err := exec.Command("pdftotext", "-layout", pdf, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// --- コマンドの振り分け -----------------------------------------------------

func TestCommands(t *testing.T) {
	code, out, _ := runCLI("--version")
	if code != 0 || out != "reportmd "+Version+"\n" {
		t.Errorf("--version: %d %q", code, out)
	}
	code, out, _ = runCLI("--help")
	if code != 0 || !strings.Contains(out, "使い方") {
		t.Errorf("--help: %d", code)
	}
	if code, _, err := runCLI(); code != 1 || !strings.Contains(err, "使い方") {
		t.Errorf("引数がなければ使い方を表示し、1 を返す")
	}
	if code, _, err := runCLI("unknown"); code != 1 || !strings.Contains(err, "不明なコマンド") {
		t.Errorf("不明なコマンドは 1 を返す")
	}
}

func TestParseOptions(t *testing.T) {
	opts, err := parseOptions([]string{"a.rmd", "-o", "x.pdf", "--config=s.json", "--keep-temp", "-w"}, "output", "config", "keep-temp", "watch")
	if err != nil || opts.output != "x.pdf" || opts.config != "s.json" || !opts.keepTemp || !opts.watch || len(opts.args) != 1 {
		t.Errorf("オプションと位置引数を分ける: %+v %v", opts, err)
	}
	opts, err = parseOptions([]string{"a.rmd", "--open"}, "open")
	if err != nil || !opts.open {
		t.Errorf("--open: %+v %v", opts, err)
	}
	opts, err = parseOptions([]string{"-ox.pdf", "--", "-a.rmd"}, "output")
	if err != nil || opts.output != "x.pdf" || opts.args[0] != "-a.rmd" {
		t.Errorf("-oFILE と -- のあとの引数: %+v %v", opts, err)
	}
	for _, args := range [][]string{{"--nope"}, {"-z"}, {"-o"}, {"--keep-temp=1"}, {"--force"}} {
		if _, err := parseOptions(args, "output", "keep-temp"); err == nil {
			t.Errorf("%v はエラーになるはず", args)
		}
	}
}

// --- build の入力チェック ---------------------------------------------------

func TestBuildInputErrors(t *testing.T) {
	dir := t.TempDir()

	if code, _, err := runCLI("build"); code != 1 || !strings.Contains(err, "入力ファイルを1つ指定") {
		t.Errorf("入力ファイルがなければ 1: %s", err)
	}
	missing := filepath.Join(dir, "none.rmd")
	if code, _, err := runCLI("build", missing); code != 1 || !strings.HasPrefix(err, missing+": error: 入力ファイルが見つかりません") {
		t.Errorf("存在しない入力ファイルは、そのファイル名つきで 1: %s", err)
	}
	input := writeFile(t, dir, "report.reportmd", "本文\n")
	if code, _, err := runCLI("build", input, "--nope"); code != 1 || !strings.Contains(err, "--nope") {
		t.Errorf("不明なオプションは 1: %s", err)
	}
	if code, _, err := runCLI("build", input, "-o", filepath.Join(dir, "a.txt")); code != 1 || !strings.Contains(err, "拡張子") {
		t.Errorf("対応していない出力形式は 1: %s", err)
	}

	setting := writeFile(t, dir, "bad.json", `{ "text": { "font_size": "100pt" } }`)
	if code, _, err := runCLI("build", input, "-c", setting); code != 1 || !strings.HasPrefix(err, setting+": error: 設定 text.font_size の値が不正です") {
		t.Errorf("不正な設定は、項目名つきのエラー: %s", err)
	}
	broken := writeFile(t, dir, "broken.json", "{\n  \"text\": {\n    \"font_size\": \"11pt\",\n  }\n}\n")
	if code, _, err := runCLI("build", input, "-c", broken); code != 1 || !strings.HasPrefix(err, broken+":4: error: 設定ファイルがJSONとして不正です") {
		t.Errorf("JSON の構文エラーは、ファイル名と行番号つき: %s", err)
	}
	none := filepath.Join(dir, "none.json")
	if code, _, err := runCLI("build", input, "-c", none); code != 1 || !strings.HasPrefix(err, none+": error: 設定ファイルが見つかりません") {
		t.Errorf("-c のファイルがなければ、そのファイル名つき: %s", err)
	}

	syntax := writeFile(t, dir, "syntax.rmd", "本文\n\n$$\nx\n")
	if code, _, err := runCLI("build", syntax); code != 1 || !strings.HasPrefix(err, syntax+":3: error: 数式ブロックが閉じられていません") {
		t.Errorf("独自構文のエラーは、ファイル名と行番号つき: %s", err)
	}
	table := writeFile(t, dir, "table.rmd", "本文\n\n![t:なし]\n\n本文\n")
	if code, _, err := runCLI("build", table); code != 1 || !strings.HasPrefix(err, table+":3: error: ![t:...] の直後に表がありません") {
		t.Errorf("直後に表がない ![t:...] はエラー: %s", err)
	}
	figure := writeFile(t, dir, "figure.rmd", "![f:パスなし]\n")
	if code, _, err := runCLI("build", figure); code != 1 || !strings.HasPrefix(err, figure+":1: error: 図には画像のパスが必要です") {
		t.Errorf("画像のパスがない ![f:...] はエラー: %s", err)
	}
}

// --- PDF の生成 -----------------------------------------------------------

const twoPages = "# テスト\n\n1ページ目の本文です。\n\n^\n\n2ページ目の本文です。\n"

func TestBuildPDF(t *testing.T) {
	pdfReady(t)
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", twoPages)

	code, out, errOut := runCLI("build", input)
	if code != 0 || errOut != "" {
		t.Fatalf("PDF を生成できるはず: %d %s", code, errOut)
	}
	pdf := filepath.Join(dir, "report.pdf")
	contains(t, "標準出力", out, pdf)
	data, _ := os.ReadFile(pdf)
	if !bytes.HasPrefix(data, []byte("%PDF")) {
		t.Fatalf("PDF ではない")
	}
	if info, err := exec.Command("pdfinfo", pdf).Output(); err == nil {
		if !regexp.MustCompile(`Pages:\s+2`).Match(info) {
			t.Errorf("改ページで2ページになる:\n%s", info)
		}
	}

	output := filepath.Join(dir, "out.pdf")
	if code, _, _ := runCLI("build", input, "-o", output); code != 0 {
		t.Errorf("-o で出力先を指定できる")
	}
	if _, err := os.Stat(output); err != nil {
		t.Errorf("-o の場所に出力される")
	}
	if code, _, err := runCLI("build", input, "-o", filepath.Join(dir, "nothing", "out.pdf")); code != 1 || !strings.Contains(err, "出力先のディレクトリがありません") {
		t.Errorf("出力先のディレクトリがなければ 1: %s", err)
	}
}

func TestBuildConfigProblems(t *testing.T) {
	pdfReady(t)
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", twoPages)

	setting := writeFile(t, dir, "setting.json", `{ "font": { "main": "NoSuchFontXYZ" } }`)
	code, _, errOut := runCLI("build", input)
	if code != 1 || !strings.HasPrefix(errOut, setting+": error: フォント「NoSuchFontXYZ」が見つかりません") {
		t.Errorf("存在しないフォントは、設定ファイル名とフォント名つきで 1: %s", errOut)
	}

	writeFile(t, dir, "setting.json", `{ "unknown_key": 1 }`)
	code, _, errOut = runCLI("build", input)
	if code != 0 {
		t.Fatalf("未知の設定キーがあっても PDF は出力する: %s", errOut)
	}
	contains(t, "警告", errOut, setting+": warning: 未知の設定キーを無視します: unknown_key")
}

// コードブロック：構文の色を付けたもの・言語名のないもの・知らない言語名・リストと引用の中・長い行・
// ページをまたぐもの（リストの中も）が、背景と枠の有無のどの設定でも PDF になる。
// 文中のコード（空白を含むもの・折り返す長いもの・見出し・太字・表・脚注の中・言語名付き）も入れる。
func TestBuildPDFCodeBlocks(t *testing.T) {
	pdfReady(t)
	var long, longInList strings.Builder
	for i := 1; i <= 70; i++ {
		fmt.Fprintf(&long, "line %d\n", i)
		fmt.Fprintf(&longInList, "  item line %d\n", i)
	}
	doc := "#1 コード\n\n```python\ndef hello(name):\n    print(f\"こんにちは、{name}さん。\" + \"" + strings.Repeat("とても長い行", 20) + "\")\n```\n\n" +
		"```\nplain block\n```\n\n~~~ unknownlang\nunknown language\n~~~\n\n- 項目\n\n  ```sh\n  echo 'in list'\n  ```\n\n" +
		"> 引用\n>\n> ```\n> in quote " + strings.Repeat("とても長い行", 20) + "\n> ```\n\n" +
		"```\n" + long.String() + "```\n\n- 長いコード\n\n  ```c\n" + longInList.String() + "  ```\n\n" +
		"#2 人々`inline  head` の見出し\n\n長い文中のコード：`" + strings.Repeat("word ", 40) + "end` と **`bold code`** と `def f(x)`{.python}。脚注[^1]。\n\n" +
		"| `cell code` | b |\n|---|---|\n| c | d |\n\n[^1]: 脚注の `foot note`。\n"
	settings := map[string]string{
		"既定":      `{}`,
		"背景だけ":    `{"code": {"border": false}}`,
		"枠だけ":     `{"code": {"background": false}}`,
		"背景も枠もなし": `{"code": {"background": false, "border": false, "font_size": "9pt", "line_spacing": 1}}`,
		"色を付けない":  `{"code": {"highlight": false}}`,
	}
	for name, setting := range settings {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			input := writeFile(t, dir, "report.reportmd", doc)
			writeFile(t, dir, "setting.json", setting)
			if code, _, errOut := runCLI("build", input); code != 0 || errOut != "" {
				t.Fatalf("PDF を生成できるはず: %d %s", code, errOut)
			}
			text := pdfText(t, filepath.Join(dir, "report.pdf"))
			for _, want := range []string{"def hello(name):", "plain block", "unknown language", "echo 'in list'", "in quote", "line 1", "line 70", "item line 1", "item line 70",
				"inline head", "word word", "end", "bold code", "def f(x)", "cell code", "foot note"} {
				contains(t, "PDF の文字", text, want)
			}
		})
	}
}

func TestBuildKeepTemp(t *testing.T) {
	pdfReady(t)
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", twoPages)
	code, _, errOut := runCLI("build", input, "--keep-temp")
	if code != 0 {
		t.Fatal(errOut)
	}
	m := regexp.MustCompile(`一時ファイルを残しました: (.+)`).FindStringSubmatch(errOut)
	if m == nil {
		t.Fatalf("一時ディレクトリを表示する: %s", errOut)
	}
	defer os.RemoveAll(m[1])
	for _, name := range []string{"body.md", "preamble.tex", "meta.json", "filter.lua"} {
		if _, err := os.Stat(filepath.Join(m[1], name)); err != nil {
			t.Errorf("%s が残る", name)
		}
	}
}

func TestBuildFrontMatter(t *testing.T) {
	pdfReady(t)
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", "---\ntitle: 実験レポート\ngeometry: margin=1mm\n---\n\n本文\n")
	code, _, errOut := runCLI("build", input)
	if code != 0 {
		t.Fatal(errOut)
	}
	contains(t, "警告", errOut, input+":3: warning: 対応外のフロントマターのキーを無視します: geometry")
	if info, err := exec.Command("pdfinfo", filepath.Join(dir, "report.pdf")).Output(); err == nil {
		contains(t, "PDF のメタデータ", string(info), "実験レポート")
	}
}

func TestBuildNumbersAndReferences(t *testing.T) {
	pdfReady(t)
	dir := t.TempDir()
	source := "#1 はじめに\n\n#2 背景\n\n# 参考文献\n\n![t:結果]{#res}\n| a | b |\n|---|---|\n| 1 | 2 |\n\n" +
		"$$\nE = mc^2\n$$ {#energy}\n\n@res と @energy を見よ。@none も。\n"
	input := writeFile(t, dir, "report.reportmd", source)
	code, _, errOut := runCLI("build", input)
	if code != 0 {
		t.Fatal(errOut)
	}
	contains(t, "警告", errOut, "参照先の図表・数式が見つかりません: @none")
	text := pdfText(t, filepath.Join(dir, "report.pdf"))
	// pdftotext の空白の入り方は一定でないので、空白を除いて比べる
	compact := strings.Join(strings.Fields(text), "")
	for _, want := range []string{"1はじめに", "1.1背景", "表1結果", "(1)", "表1と式(1)を見よ"} {
		contains(t, "PDF の本文", compact, want)
	}
	if regexp.MustCompile(`\d\s*参考文献`).MatchString(text) {
		t.Errorf("標準の # 見出しには番号が付かない:\n%s", text)
	}
}

func TestBuildOtherFormats(t *testing.T) {
	pandocReady(t)
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", "#1 はじめに\n\n--> 右\n\n![t:表]\n| a | b |\n|---|---|\n| 1 | 2 |\n")

	html := filepath.Join(dir, "report.html")
	if code, _, errOut := runCLI("build", input, "-o", html); code != 0 {
		t.Fatal(errOut)
	}
	data, _ := os.ReadFile(html)
	contains(t, "HTML", string(data), "text-align: right")
	contains(t, "HTML", string(data), "表1 表")

	tex := filepath.Join(dir, "report.tex")
	if code, _, errOut := runCLI("build", input, "-o", tex); code != 0 {
		t.Fatal(errOut)
	}
	data, _ = os.ReadFile(tex)
	contains(t, "LaTeX", string(data), `\begin{flushright}`)
	contains(t, "LaTeX", string(data), `\usepackage{xeCJK}`)

	pptx := filepath.Join(dir, "report.pptx")
	if code, _, errOut := runCLI("build", input, "-o", pptx); code != 0 {
		t.Fatal(errOut)
	}
	if data, _ = os.ReadFile(pptx); !bytes.HasPrefix(data, []byte("PK")) {
		t.Errorf("PowerPoint のファイル（zip）ができるはず")
	}
}

// --- check ----------------------------------------------------------------

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	good := writeFile(t, dir, "good.rmd", "#1 はじめに\n\n本文\n")
	code, out, errOut := runCLI("check", good)
	if code != 0 || !strings.Contains(out, "問題は見つかりませんでした") || withoutPandocNote(errOut) != "" {
		t.Errorf("問題のない文書: %d %s %s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "good.pdf")); err == nil {
		t.Errorf("check は PDF を作らない")
	}

	bad := writeFile(t, dir, "bad.rmd", "本文\n\n![t:なし]\n")
	if code, _, errOut := runCLI("check", bad); code != 1 || !strings.HasPrefix(errOut, bad+":3: error:") {
		t.Errorf("構文のエラーは 1: %s", errOut)
	}

	pandocReady(t)
	ref := writeFile(t, dir, "ref.rmd", "#3 飛び\n\n@missing を参照。\n")
	code, out, errOut = runCLI("check", ref)
	if code != 0 {
		t.Fatalf("警告だけなら 0: %s", errOut)
	}
	contains(t, "警告", errOut, ref+":1: warning: 見出しレベルが飛んでいます")
	contains(t, "警告", errOut, "参照先の図表・数式が見つかりません: @missing")
	contains(t, "標準出力", out, "警告を確認してください")
}

// --- 入力の省略 -----------------------------------------------------------

func chdir(t *testing.T, dir string) {
	t.Helper()
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
}

func TestInputShortcuts(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)
	writeFile(t, dir, "only.reportmd", "本文\n")

	// build を省略して、入力ファイルだけを書ける（0.1.0 の拡張子 .rmd も同じ）
	if code, _, errOut := runCLI("check", "only.reportmd"); code != 0 {
		t.Fatalf("check: %s", errOut)
	}
	for _, name := range []string{"nothing.reportmd", "nothing.rmd", "NOTHING.REPORTMD"} {
		if code, _, errOut := runCLI(name); code != 1 || !strings.Contains(errOut, name+": error: 入力ファイルが見つかりません") {
			t.Errorf("「reportmd %s」は build として扱う: %s", name, errOut)
		}
	}
	if code, _, errOut := runCLI("nothing.md"); code != 1 || !strings.Contains(errOut, "不明なコマンドです") {
		t.Errorf("入力ファイルの拡張子でなければ、不明なコマンド: %s", errOut)
	}

	// 入力ファイルを省略したら、1つだけある .reportmd を使う
	if code, out, errOut := runCLI("check"); code != 0 || !strings.Contains(out, "only.reportmd") {
		t.Errorf(".reportmd が1つなら、それを使う: %s %s", out, errOut)
	}
	// .reportmd と .rmd は合わせて数える
	writeFile(t, dir, "second.rmd", "本文\n")
	if code, _, errOut := runCLI("check"); code != 1 || !strings.Contains(errOut, "入力ファイルを1つ指定") {
		t.Errorf("入力ファイルが2つ以上なら、指定を求める: %s", errOut)
	}
	os.Remove(filepath.Join(dir, "only.reportmd"))
	if code, out, errOut := runCLI("check"); code != 0 || !strings.Contains(out, "second.rmd") {
		t.Errorf(".rmd が1つだけなら、それを使う: %s %s", out, errOut)
	}
}

// --- 引数なしの reportmd -------------------------------------------------

// runStart は、引数なしの reportmd を実行する。監視は最初の生成のあとすぐ止める。
// 開こうとしたファイルを opened に記録する（実際には開かない）。
func runStart(t *testing.T, interactive bool, input string) (code int, out, errOut string, opened []string) {
	t.Helper()
	var o, e syncBuffer
	stop := make(chan struct{})
	close(stop)
	c := &CLI{
		Stdout: &o, Stderr: &e, Stdin: strings.NewReader(input), Interactive: interactive,
		watchStop: stop,
		opener:    func(path string) error { opened = append(opened, path); return nil },
	}
	code = c.Run(nil)
	return code, o.String(), e.String(), opened
}

func TestStartWithOneReport(t *testing.T) {
	pdfReady(t)
	dir := t.TempDir()
	chdir(t, dir)
	writeFile(t, dir, "my.reportmd", "本文\n")

	code, out, errOut, opened := runStart(t, true, "")
	if code != 0 {
		t.Fatalf("1つだけの .reportmd を生成する: %s", errOut)
	}
	contains(t, "標準出力", out, "my.pdf を出力しました")
	contains(t, "標準エラー出力", errOut, "変更を監視しています")
	if len(opened) != 1 || opened[0] != "my.pdf" {
		t.Errorf("生成した PDF を開く: %v", opened)
	}
}

func TestStartWithManyReports(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)
	writeFile(t, dir, "a.reportmd", "本文\n")
	writeFile(t, dir, "b.rmd", "本文\n")
	code, _, errOut, opened := runStart(t, true, "")
	if code != 1 || !strings.Contains(errOut, "reportmd watch a.reportmd --open") || !strings.Contains(errOut, "reportmd watch b.rmd --open") || len(opened) != 0 {
		t.Errorf("入力ファイルが複数なら、ファイルの一覧を表示して 1: %s", errOut)
	}
}

func TestStartWithoutReport(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	// 端末でなければ尋ねずに、使い方を表示する
	code, out, errOut, _ := runStart(t, false, "")
	if code != 1 || !strings.Contains(errOut, "使い方") || strings.Contains(out, "雛形") {
		t.Errorf("端末でなければ使い方を表示する: %d %s", code, out)
	}
	// n と答えたら、何も作らない
	code, out, _, _ = runStart(t, true, "n\n")
	if code != 0 || !strings.Contains(out, "雛形を作りますか") {
		t.Errorf("n なら作らずに 0: %d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "report.reportmd")); err == nil {
		t.Errorf("n なら雛形を作らない")
	}
}

func TestStartCreatesTemplate(t *testing.T) {
	pdfReady(t)
	dir := t.TempDir()
	chdir(t, dir)
	// 既にある setting.json は残す
	writeFile(t, dir, "setting.json", `{ "text": { "font_size": "11pt" } }`)

	code, out, errOut, opened := runStart(t, true, "\n") // Enter だけ（既定の Y）
	if code != 0 {
		t.Fatalf("雛形を作って生成する: %s", errOut)
	}
	contains(t, "標準出力", out, "report.reportmd を作成しました")
	contains(t, "標準出力", out, "report.pdf を出力しました")
	if strings.Contains(out, "setting.json を作成しました") {
		t.Errorf("既にある setting.json は上書きしない")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "setting.json"))
	contains(t, "setting.json", string(data), "11pt")
	if len(opened) != 1 || opened[0] != "report.pdf" {
		t.Errorf("生成した PDF を開く: %v", opened)
	}
}

// --- init -----------------------------------------------------------------

func TestInit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	code, out, errOut := runCLI("init", dir)
	if code != 0 {
		t.Fatal(errOut)
	}
	contains(t, "標準出力", out, "report.reportmd")
	for _, name := range []string{"report.reportmd", "setting.json", "references.bib", "images"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s を作る", name)
		}
	}
	if code, _, errOut := runCLI("init", dir); code != 1 || !strings.Contains(errOut, "--force") {
		t.Errorf("既にあるファイルは上書きしない: %s", errOut)
	}
	if code, _, _ := runCLI("init", dir, "--force"); code != 0 {
		t.Errorf("--force で上書きする")
	}

	// 雛形は、そのまま警告なしで通る
	code, _, errOut = runCLI("check", filepath.Join(dir, "report.reportmd"))
	if code != 0 || withoutPandocNote(errOut) != "" {
		t.Errorf("雛形は警告なしで通る: %s", errOut)
	}
}

// --- watch ----------------------------------------------------------------

func TestWatchRebuildsOnChange(t *testing.T) {
	pandocReady(t)
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", "本文\n")
	output := filepath.Join(dir, "report.html")

	var out, errOut syncBuffer
	stop := make(chan struct{})
	done := make(chan int)
	c := &CLI{Stdout: &out, Stderr: &errOut, watchStop: stop}
	go func() { done <- c.Run([]string{"watch", input, "-o", output}) }()

	waitFor := func(cond func() bool) bool {
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if cond() {
				return true
			}
		}
		return false
	}
	if !waitFor(func() bool { return strings.Contains(errOut.String(), "変更を監視しています") }) {
		t.Fatalf("監視を始める: %s", errOut.String())
	}
	// 構文のエラーがあっても、監視は続ける
	time.Sleep(20 * time.Millisecond)
	writeFile(t, dir, "report.reportmd", "![f:パスなし]\n")
	if !waitFor(func() bool { return strings.Contains(errOut.String(), "画像のパスが必要です") }) {
		t.Fatalf("変更を検出してエラーを表示する: %s", errOut.String())
	}
	writeFile(t, dir, "report.reportmd", "直した本文\n")
	if !waitFor(func() bool { return strings.Count(out.String(), "を出力しました") >= 2 }) {
		t.Fatalf("直したら生成し直す: %s", out.String())
	}
	close(stop)
	if code := <-done; code != 0 {
		t.Errorf("止めたら 0 を返す")
	}
	data, _ := os.ReadFile(output)
	contains(t, "HTML", string(data), "直した本文")
}

// outputInUse は、1回目だけ、出力先をほかのアプリが開いていて置き換えられない（build.ErrOutputInUse）
// として失敗し、2回目からは生成できたとする生成の処理（Windows でなくても、CLI の分岐を確かめられるように）。
func outputInUse() (func(build.Options) (*build.Result, error), *atomic.Int32) {
	var calls atomic.Int32
	return func(o build.Options) (*build.Result, error) {
		if calls.Add(1) == 1 {
			return nil, &build.Error{Message: "PDF を書き込めません（rename: Access is denied.）", Err: build.ErrOutputInUse}
		}
		return &build.Result{Output: o.Output}, nil
	}, &calls
}

func TestBuildOutputInUse(t *testing.T) {
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", "本文\n")
	var out, errOut syncBuffer
	runBuild, _ := outputInUse()
	c := &CLI{Stdout: &out, Stderr: &errOut, runBuild: runBuild}
	if code := c.Run([]string{"build", input}); code != 1 {
		t.Fatalf("1 を返す: %s", errOut.String())
	}
	want := "report.reportmd: error: report.pdf を上書きできません。PDF をほかのアプリ（PDF ビューアーなど）で開いている場合は、閉じてからもう一度実行してください"
	contains(t, "エラー", errOut.String(), want)
}

// TestOutputInUseMessage は、上書きできないときのメッセージの形式名とアプリの例が、出力の形式に合うことを確かめる。
func TestOutputInUseMessage(t *testing.T) {
	for _, c := range []struct {
		format   build.Format
		watching bool
		want     string
	}{
		{build.PDF, false, "out.pdf を上書きできません。PDF をほかのアプリ（PDF ビューアーなど）で開いている場合は、閉じてからもう一度実行してください"},
		{build.Docx, true, "out.docx を上書きできません。Word の文書をほかのアプリ（Word など）で開いている場合は、閉じてから入力ファイルをもう一度保存してください"},
		{build.Pptx, false, "out.pptx を上書きできません。PowerPoint の資料をほかのアプリ（PowerPoint など）で開いている場合は、閉じてからもう一度実行してください"},
		{build.HTML, false, "out.html を上書きできません。HTML をほかのアプリ（ブラウザーなど）で開いている場合は、閉じてからもう一度実行してください"},
		{build.LaTeX, false, "out.tex を上書きできません。LaTeX のソースをほかのアプリ（エディターなど）で開いている場合は、閉じてからもう一度実行してください"},
	} {
		output := filepath.Join("dir", "out."+map[build.Format]string{build.PDF: "pdf", build.Docx: "docx", build.Pptx: "pptx", build.HTML: "html", build.LaTeX: "tex"}[c.format])
		if got := outputInUseMessage(output, c.format, c.watching); got != c.want {
			t.Errorf("%s:\n%q\nwant\n%q", c.format, got, c.want)
		}
	}
}

// TestBuildOutputInUseKeepTemp は、--keep-temp で一時ファイルを残したときは、閉じるように知らせるときも、
// 残した場所を示すことを確かめる。
func TestBuildOutputInUseKeepTemp(t *testing.T) {
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", "本文\n")
	kept := filepath.Join(dir, "kept")
	var out, errOut syncBuffer
	c := &CLI{Stdout: &out, Stderr: &errOut, runBuild: func(o build.Options) (*build.Result, error) {
		if !o.KeepTemp {
			t.Error("--keep-temp を渡す")
		}
		return &build.Result{TempDir: kept}, &build.Error{Message: "PDF を書き込めません（rename: Access is denied.）", Err: build.ErrOutputInUse}
	}}
	if code := c.Run([]string{"build", input, "--keep-temp"}); code != 1 {
		t.Fatalf("1 を返す: %s", errOut.String())
	}
	contains(t, "エラー", errOut.String(), "閉じてからもう一度実行してください")
	contains(t, "一時ファイル", errOut.String(), "一時ファイルを残しました: "+kept)
}

func TestWatchOutputInUse(t *testing.T) {
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", "本文\n")
	var out, errOut syncBuffer
	stop := make(chan struct{})
	done := make(chan int)
	runBuild, calls := outputInUse()
	c := &CLI{Stdout: &out, Stderr: &errOut, watchStop: stop, runBuild: runBuild}
	go func() { done <- c.Run([]string{"watch", input}) }()

	waitFor := func(cond func() bool) bool {
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if cond() {
				return true
			}
		}
		return false
	}
	// 閉じてから入力ファイルを保存し直すように知らせて、監視を続ける
	if !waitFor(func() bool { return strings.Contains(errOut.String(), "変更を監視しています") }) {
		t.Fatalf("監視を始める: %s", errOut.String())
	}
	want := "report.reportmd: error: report.pdf を上書きできません。PDF をほかのアプリ（PDF ビューアーなど）で開いている場合は、閉じてから入力ファイルをもう一度保存してください"
	contains(t, "エラー", errOut.String(), want)

	// 保存し直したら、生成し直す（大きさが変わるので、すぐに保存しても変更を検出できる）
	writeFile(t, dir, "report.reportmd", "保存し直した本文\n")
	if !waitFor(func() bool { return strings.Contains(out.String(), "を出力しました") }) {
		t.Fatalf("保存し直したら生成し直す: %s %s", out.String(), errOut.String())
	}
	close(stop)
	if code := <-done; code != 0 {
		t.Errorf("止めたら 0 を返す")
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("生成は2回: %d", n)
	}
}

// --stdin でも、出力先を置き換えられなかったあとは、内容が同じままでも、入力ファイルを保存し直したら生成し直す
// （VS Code の拡張機能は watch --stdin を使うので、エラーで知らせたとおりに保存し直せば作り直せるように）。
func TestWatchFromStdinOutputInUse(t *testing.T) {
	const text = "本文\n"
	at := time.Now()
	// touch は、内容も大きさも同じまま、更新時刻だけを進める（書き込みの途中の空のファイルを読まないように）
	touch := func(input string) error {
		at = at.Add(time.Hour)
		return os.Chtimes(input, at, at)
	}
	resave := func(t *testing.T, input string, w io.Writer) {
		t.Helper()
		if err := touch(input); err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(w, "-\n") // 保存したら、拡張機能は「-」を送る
	}
	tests := []struct {
		name   string
		first  string                                        // 最初に送るメッセージ
		during func(input string) error                      // 1回目の生成（失敗する）の途中で行うこと（生成の goroutine で動く）
		resave func(t *testing.T, input string, w io.Writer) // 知らせを見て、保存し直す
	}{
		{
			name:   "ファイルの内容",
			first:  "-\n",
			resave: resave,
		},
		{
			// 「-」を送らないエディタで保存したときも、更新時刻で分かる
			name:  "「-」が届かない",
			first: "-\n",
			resave: func(t *testing.T, input string, w io.Writer) {
				if err := touch(input); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			// 編集中の内容で失敗して、その内容を保存する（拡張機能でのふつうの流れ）
			name:  "編集中の内容",
			first: fmt.Sprintf("%d\n%s", len("編集中の本文\n"), "編集中の本文\n"),
			resave: func(t *testing.T, input string, w io.Writer) {
				tmp := filepath.Join(filepath.Dir(input), ".report.tmp") // 監視しない名前に書いてから置き換える
				if err := os.WriteFile(tmp, []byte("編集中の本文\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(tmp, input); err != nil {
					t.Fatal(err)
				}
				resave(t, input, w)
			},
		},
		{
			// 更新時刻の分解能が粗く、保存し直しても更新時刻が変わらないときも、「-」で分かる
			name:  "更新時刻が変わらない",
			first: "-\n",
			resave: func(t *testing.T, input string, w io.Writer) {
				fmt.Fprint(w, "-\n")
			},
		},
		{
			// 知らせを出す前の保存（自動保存など）では、生成し直さない
			// （生成し直しても、PDF を開いているアプリをまだ閉じていないので、同じエラーを繰り返すだけになる）
			name:   "生成の途中の保存",
			first:  "-\n",
			during: touch,
			resave: resave,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			input := writeFile(t, dir, "report.reportmd", text)
			r, w := io.Pipe()
			var out, errOut syncBuffer
			stop := make(chan struct{})
			done := make(chan int)
			inUse, calls := outputInUse()
			duringErr := make(chan error, 1) // during の結果は、テストの goroutine で確かめる
			runBuild := func(o build.Options) (*build.Result, error) {
				if tt.during != nil && calls.Load() == 0 {
					duringErr <- tt.during(input)
				}
				return inUse(o)
			}
			c := &CLI{Stdout: &out, Stderr: &errOut, Stdin: r, watchStop: stop, runBuild: runBuild}
			go func() { done <- c.Run([]string{"watch", input, "--stdin"}) }()
			// finish は、監視を止めて、終わるのを待つ。途中で失敗しても、監視（と during）を次のサブテストまで
			// 残さないように、後始末でも呼ぶ（標準入力も閉じて、最初のメッセージを待っていても終わるようにする）。
			var finishOnce sync.Once
			var code int
			finish := func() int {
				finishOnce.Do(func() {
					close(stop)
					w.Close()
					code = <-done
				})
				return code
			}
			t.Cleanup(func() { finish() })

			waitFor := func(cond func() bool) bool {
				for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
					if cond() {
						return true
					}
				}
				return false
			}

			fmt.Fprint(w, tt.first)
			if !waitFor(func() bool { return strings.Contains(errOut.String(), "変更を監視しています") }) {
				t.Fatalf("監視を始める: %s", errOut.String())
			}
			contains(t, "エラー", errOut.String(), "閉じてから入力ファイルをもう一度保存してください")
			if tt.during != nil {
				if err := <-duringErr; err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(500 * time.Millisecond) // 監視の間隔（0.2秒）の2回分より長く待つ
			if n := calls.Load(); n != 1 {
				t.Fatalf("保存し直すまでは生成し直さない（%d 回）", n)
			}

			tt.resave(t, input, w)
			if !waitFor(func() bool { return strings.Contains(out.String(), "を出力しました") }) {
				t.Fatalf("保存し直したら生成し直す: %s %s", out.String(), errOut.String())
			}
			// 生成できたあとは、これまでどおり、内容が同じなら保存しただけでは生成し直さない
			tt.resave(t, input, w)
			time.Sleep(500 * time.Millisecond) // 監視の間隔（0.2秒）の2回分より長く待つ
			if finish() != 0 {
				t.Errorf("止めたら 0 を返す")
			}
			if n := calls.Load(); n != 2 {
				t.Errorf("生成は2回: %d", n)
			}
		})
	}
}

// --- --stdin --------------------------------------------------------------

func TestLiveSourceMessages(t *testing.T) {
	r, w := io.Pipe()
	live := newLiveSource(r)
	go func() {
		w.Write([]byte("6\n本文")) // 「本文」は6バイト
		w.Write([]byte("-\n"))
		w.Write([]byte("0\n"))
		w.Close()
	}()
	live.waitFirst()
	// 最後まで読ませてから確かめる（空の内容は、nil ではなく空）
	time.Sleep(50 * time.Millisecond)
	if got := live.get(); got == nil || len(got) != 0 {
		t.Errorf("最後のメッセージ（空の内容）になるはず: %q", got)
	}
}

func TestLiveSourceClosedStdin(t *testing.T) {
	live := newLiveSource(strings.NewReader(""))
	done := make(chan struct{})
	go func() { live.waitFirst(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("標準入力が閉じられたら、最初のメッセージを待たない")
	}
	if live.get() != nil {
		t.Error("メッセージがなければ、ファイルの内容を使う")
	}
}

func TestBuildAndCheckFromStdin(t *testing.T) {
	pandocReady(t)
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", "ファイルの本文\n")
	output := filepath.Join(dir, "report.html")

	var out, errOut syncBuffer
	c := &CLI{Stdout: &out, Stderr: &errOut, Stdin: strings.NewReader("保存前の本文\n")}
	if code := c.Run([]string{"build", input, "-o", output, "--stdin"}); code != 0 {
		t.Fatalf("build --stdin: %s", errOut.String())
	}
	data, _ := os.ReadFile(output)
	contains(t, "HTML", string(data), "保存前の本文")

	// check も、標準入力の内容を調べる（行番号は標準入力の行）
	c = &CLI{Stdout: &out, Stderr: &errOut, Stdin: strings.NewReader("本文\n\n![f:パスなし]\n")}
	if code := c.Run([]string{"check", input, "--stdin"}); code != 1 {
		t.Fatalf("check --stdin はエラーを見つける: %s", errOut.String())
	}
	contains(t, "エラー", errOut.String(), "report.reportmd:3: error:")
}

func TestWatchFromStdin(t *testing.T) {
	pandocReady(t)
	dir := t.TempDir()
	input := writeFile(t, dir, "report.reportmd", "ファイルの本文\n")
	output := filepath.Join(dir, "report.html")

	r, w := io.Pipe()
	send := func(text string) { fmt.Fprintf(w, "%d\n%s", len(text), text) }
	var out, errOut syncBuffer
	stop := make(chan struct{})
	done := make(chan int)
	c := &CLI{Stdout: &out, Stderr: &errOut, Stdin: r, watchStop: stop}
	go func() { done <- c.Run([]string{"watch", input, "-o", output, "--stdin"}) }()

	waitFor := func(cond func() bool) bool {
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if cond() {
				return true
			}
		}
		return false
	}
	html := func() string { data, _ := os.ReadFile(output); return string(data) }

	// 最初のメッセージを受け取ってから、その内容で生成する
	send("編集中の本文\n")
	if !waitFor(func() bool { return strings.Contains(html(), "編集中の本文") }) {
		t.Fatalf("最初の生成から、受け取った内容を使う: %s", errOut.String())
	}
	send("書き足した本文\n")
	if !waitFor(func() bool { return strings.Contains(html(), "書き足した本文") }) {
		t.Fatalf("受け取るたびに生成し直す: %s", errOut.String())
	}
	// 保存して、ファイルが受け取った内容と同じになっただけなら、生成し直さない
	writeFile(t, dir, "report.reportmd", "書き足した本文\n")
	fmt.Fprint(w, "-\n")
	time.Sleep(time.Second)
	if n := strings.Count(out.String(), "を出力しました"); n != 2 {
		t.Errorf("保存しただけでは生成し直さない（%d 回）", n)
	}
	// 置き換えをやめたあとは、ファイルの変更で生成し直す
	writeFile(t, dir, "report.reportmd", "保存した本文\n")
	if !waitFor(func() bool { return strings.Contains(html(), "保存した本文") }) {
		t.Fatalf("ファイルの変更で生成し直す: %s", errOut.String())
	}
	close(stop)
	w.Close()
	if code := <-done; code != 0 {
		t.Errorf("止めたら 0 を返す")
	}
}

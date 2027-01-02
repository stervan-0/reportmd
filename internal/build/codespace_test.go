package build

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"reportmd/internal/config"
)

// buildCodeSpacePDF は、文中のコードの背景の有無を選んで text を PDF にし、そのパスを返す
func buildCodeSpacePDF(t *testing.T, text string, background bool) string {
	t.Helper()
	dir := t.TempDir()
	input, output := filepath.Join(dir, "test.reportmd"), filepath.Join(dir, "test.pdf")
	if err := os.WriteFile(input, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	if !background {
		cfg.Code.Background = false
	}
	if _, err := Run(Options{Input: input, Output: output, Config: cfg}); err != nil {
		t.Fatal(err)
	}
	return output
}

// checkMarkedContent は、ページの中身（ストリーム）ごとに、範囲の始まり（BDC）と終わり（EMC）が対応することを確かめ、
// 空白だけの ActualText の数を返す
func checkMarkedContent(t *testing.T, pdf string) int {
	t.Helper()
	data, err := os.ReadFile(pdf)
	if err != nil {
		t.Fatal(err)
	}
	marks := regexp.MustCompile(`\b(BDC|EMC)\b`)
	spaces, pages := 0, 0
	for _, stream := range regexp.MustCompile(`(?s)stream\r?\n(.*?)endstream`).FindAllSubmatch(data, -1) {
		r, err := zlib.NewReader(bytes.NewReader(stream[1]))
		if err != nil {
			continue // 圧縮していないもの
		}
		content, _ := io.ReadAll(r)
		if !bytes.Contains(content, []byte(" Tf ")) {
			continue // ページの中身ではないもの（フォントなど）
		}
		pages++
		depth := 0
		for _, m := range marks.FindAll(content, -1) {
			if string(m) == "BDC" {
				depth++
			} else {
				depth--
			}
			if depth < 0 || depth > 1 {
				t.Errorf("ページ %d: 範囲の始まりと終わりが対応しない（深さ %d）", pages, depth)
				break
			}
		}
		if depth != 0 {
			t.Errorf("ページ %d: 範囲が閉じていない（深さ %d）", pages, depth)
		}
		spaces += len(regexp.MustCompile(`/ActualText \((\\040){2,}\)`).FindAll(content, -1))
	}
	if pages == 0 {
		t.Fatal("ページの中身が見つからない")
	}
	return spaces
}

// 続く空白に付ける範囲（ActualText）は、折り返し・改ページ・表・脚注・見出しなどのどこでも、始まりと終わりがそろう。
// 片方だけ残ると、その後の文字までコピーできなくなることがある
func TestCodeSpaceMarksAreBalanced(t *testing.T) {
	latexReady(t)
	var text strings.Builder
	text.WriteString("#1 見出しの `a   b`\n\n")
	// 書き出しの長さを変えて、続く空白のところで行とページが分かれるようにする
	for i := range 60 {
		fmt.Fprintf(&text, "%s `aa  bb   cc    dd` and `ee     ff`、**`g  h`** の後の文です `ii   jj  kk` word `ll    mm`。\n\n", strings.Repeat("x", i))
	}
	text.WriteString("| `a   b` | c |\n|---|---|\n| `d    e` | f[^1] |\n\n: 表の `x   y`\n\n[^1]: 注 `p   q`\n\n    ```\n    r    s\n    ```\n\n")
	text.WriteString("```python\n" + strings.Repeat("    x  =   "+strings.Repeat("long    word ", 12)+"\n", 60) + "```\n\n")
	// 生の LaTeX：空白で終わる \texttt の後で、直前のグルーを取り除く命令が続く
	text.WriteString("```{=latex}\n\\begin{itemize}\\item \\texttt{f\\ \\ }\\item \\texttt{\\ \\ }\\item x\\end{itemize}\n" +
		"\\texttt{f\\ \\ }\\unskip\\unskip z \\texttt{a\\ \\ \\textbf{b}}\n" +
		"\\texttt{f\\ \\ \\relax}\\unskip\\unskip z \\texttt{f\\ \\ \\nocorr}\\unskip\\unskip z \\texttt{f\\ \\ {}}\\unskip\\unskip z \\texttt{{f\\ \\ }}\\unskip\\unskip z " +
		"\\texttt{a\\ \\ \\textbf{f\\ \\ }}\\unskip\\unskip z\n\n\\begin{tabular}{|p{3cm}|r|}\\texttt{\\ \\ f\\ \\ }&\\texttt{\\ \\ f\\ \\ }\\\\\\end{tabular}\n```\n")
	for _, background := range []bool{true, false} {
		t.Run(fmt.Sprintf("背景 %v", background), func(t *testing.T) {
			t.Parallel()
			if n := checkMarkedContent(t, buildCodeSpacePDF(t, text.String(), background)); n < 300 {
				t.Errorf("続く空白の範囲が少ない: %d", n)
			}
		})
	}
}

// 続く空白に範囲を付けても、空白の幅・伸び縮み・行の終わりの空白の消え方は変わらない
// （等幅の書体なので、空白 n 個の幅は x が n 個の幅と同じ）。違えば、LaTeX のエラーでビルドに失敗する
func TestCodeSpacesKeepLayout(t *testing.T) {
	latexReady(t)
	check := func(name, got, want string) string {
		return `\setbox\z@\hbox{` + got + `}\setbox\tw@\hbox{` + want + `}` +
			`\dimen@\dimexpr\wd\z@-\wd\tw@\relax\ifdim\dimen@<\z@\dimen@-\dimen@\fi\ifdim\dimen@>.01pt \errmessage{` + name + `: \the\wd\z@, \the\wd\tw@}\fi` + "\n"
	}
	plain := func(n int) string { return strings.Repeat(`\reportmd@ctrlspace `, n) }
	for _, background := range []bool{true, false} {
		t.Run(fmt.Sprintf("背景 %v", background), func(t *testing.T) {
			t.Parallel()
			var body strings.Builder
			body.WriteString("```{=latex}\n\\makeatletter\n")
			for n := 1; n <= 5; n++ {
				spaces, x := strings.Repeat(" ", n), strings.Repeat("x", n)
				body.WriteString(check(fmt.Sprintf("Verb %d", n), `\Verb|a`+spaces+`b|`, `\Verb|a`+x+`b|`))
				if background {
					inline := func(middle string) string {
						return `\reportmdinlinecodestart{}\texttt{a}` + middle + `\texttt{b}\reportmdinlinecodeend{}`
					}
					body.WriteString(check(fmt.Sprintf("inline %d", n), inline(strings.Repeat(`\reportmdinlinecodespace{}`, n)), inline(`\texttt{`+x+`}`)))
				} else {
					tt := func(s string) string { return `\texttt{a` + s + `b}` }
					body.WriteString(check(fmt.Sprintf("texttt %d", n), tt(strings.Repeat(`\ `, n)), tt(x)))
					// 空白で終わる \texttt の後の \unskip は、元の空白と同じように働く
					// （後に何も出さない命令が続いても、入れ子の終わりでも同じ）
					for i, form := range []string{`%s`, `%s\relax`, `%s\nocorr`, `%s{}`, `%s\@empty`, `{%s}`, `\textbf{%s}`, `\ \ \textbf{b%s}`} {
						end := func(s string) string { return `\texttt{f` + fmt.Sprintf(form, s) + `}\unskip\unskip z` }
						body.WriteString(check(fmt.Sprintf("texttt end %d-%d", n, i), end(strings.Repeat(`\ `, n)), end(plain(n))))
					}
					// 行の終わりの空白も、元の空白と同じように消える
					line := func(s string) string {
						return `\vbox{\hsize5cm\parindent\z@ c \texttt{f` + s + `}\linebreak c\par\setbox\z@\lastbox\unskip\unpenalty\global\setbox\@ne\lastbox}\unhbox\@ne`
					}
					body.WriteString(check(fmt.Sprintf("texttt line %d", n), line(strings.Repeat(`\ `, n)), line(plain(n))))
				}
			}
			if !background {
				// 続く空白のない \texttt は、元の \texttt のまま
				body.WriteString(check("texttt blank", `b\texttt{ }c`, `b\reportmd@texttt{ }c`))
				body.WriteString(`\setbox\z@\hbox{\texttt{\@tempswatrue a\ \ b\if@tempswa\else\errmessage{tempswa}\fi}}` + "\n")
			}
			body.WriteString("\\makeatother\n```\n\n本文\n")
			buildCodeSpacePDF(t, body.String(), background)
		})
	}
}

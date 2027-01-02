package build

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"reportmd/internal/config"
	"reportmd/internal/preprocess"
)

// 前処理 → Pandoc（filter.lua）を通した結果を確認するテスト。
// Pandoc が入っていない環境では飛ばす。

func pandoc(t *testing.T, rmd, format string, settings map[string]any, extra ...string) (string, string) {
	t.Helper()
	return pandocWithConfig(t, rmd, format, settings, config.Default(), extra...)
}

// pandocWithConfig は、表紙のレイアウト（設定の cover_json）を cfg から作る。
func pandocWithConfig(t *testing.T, rmd, format string, settings map[string]any, cfg *config.Config, extra ...string) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("pandoc"); err != nil {
		t.Skip("pandoc が見つかりません")
	}
	pre, err := preprocess.Run(rmd)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	filter := filepath.Join(dir, "filter.lua")
	os.WriteFile(filter, filterLua, 0o644)
	given := map[string]any{}
	meta := map[string]any{"reportmd": given}
	if err := FilterData(meta, cfg, Format(format)); err != nil {
		t.Fatal(err)
	}
	// settings に書いた値（cover_json なども）は、FilterData の値より優先する
	for key, value := range settings {
		given[key] = value
	}
	encoded, _ := json.Marshal(meta)
	path := filepath.Join(dir, "meta.json")
	os.WriteFile(path, encoded, 0o644)
	args := []string{"-f", pandocReader, "--lua-filter=" + filter, "-t", format, "--wrap=none", "--metadata-file=" + path}
	cmd := exec.Command("pandoc", append(args, extra...)...)
	cmd.Stdin = strings.NewReader(pre.Text)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("pandoc が失敗しました: %s", stderr.String())
	}
	return out.String(), stderr.String()
}

type filterCase struct {
	name     string
	rmd      string
	format   string
	settings map[string]any
	has      []string
	hasNot   []string
	// order は、この順に出てくるべき文字列
	order []string
	// count は、文字列が出てくる回数
	count map[string]int
	// extra は、Pandoc に足す引数
	extra []string
}

const smallTable = "| 条件 | 結果 |\n|---|---|\n| A | 10 |\n"
const threeRows = "| 条件 | 結果 |\n|:---|---:|\n| A | 10 |\n| B | 20 |\n| C | 30 |\n"
const refDoc = "![f:構成](a.png){#sys}\n\n![f:二つ目](b.png)\n\n![t:結果]{#result}\n" + smallTable + "\n![f:三つ目](c.png){#third width=50%}\n\n"
const coverDoc = "---\ntitle: 実験レポート\nauthor: 山田 太郎\ncover:\n  副題: \"**副題**\"\n  科目: 情報工学実験\n  学籍番号: 1234567\n---\n\n本文\n"
const eqDoc = "次の式\n$$\nK = \\frac{1}{2} m v^2 % 運動エネルギー\n$$ {#kinetic}\nとなる。\n\n$$ a + b $$ {-}\n\n$$ E = mc^2 $$ {#energy}\n\n"

var filterCases = []filterCase{
	// 改ページ・揃え
	{name: "改ページは LaTeX で \\newpage", rmd: "a\n\n^\n\nb\n", format: "latex", has: []string{`\newpage`}},
	{name: "コードの ^ は改ページにならない", rmd: "```\n^\n```\n\n$$\n^\n$$\n", format: "latex", hasNot: []string{`\newpage`}},
	{name: "LaTeX 以外では改ページを取り除く", rmd: "a\n\n^\n\nb\n", format: "html", hasNot: []string{"reportmd-pagebreak"}},
	{name: "右揃えは flushright", rmd: "--> a\n", format: "latex", has: []string{`\begin{flushright}`, `\end{flushright}`}},
	{name: "中央揃えは center", rmd: "<-> a\n", format: "latex", has: []string{`\begin{center}`}},
	{name: "複数行は行ごとに改行", rmd: "--> a\n--> b\n", format: "latex", has: []string{"a\\\\\nb"}},
	{name: "HTML では text-align", rmd: "--> a\n", format: "html", has: []string{"text-align: right;"}},

	// 見出し
	{name: "#1〜#3 は番号つき", rmd: "#1 a\n\n#2 b\n\n#3 c\n", format: "latex", has: []string{`\section{a}`, `\subsection{b}`, `\subsubsection{c}`}, hasNot: []string{"section*", "reportmd-num"}},
	{name: "標準の # は番号なし", rmd: "# a\n\n## b\n\n### c\n", format: "latex", has: []string{`\section*{a}`, `\subsection*{b}`, `\subsubsection*{c}`}},
	{name: "見出しのインライン書式", rmd: "#1 **太字**と$x^2$\n", format: "latex", has: []string{`\textbf{太字}`, `\(x^2\)`}},

	{name: "番号なしの見出しの数式は、しおり用の文字を付ける", rmd: "# 大きさ $1 \\times 2$ の*$\\alpha$*\n", format: "latex",
		has: []string{`\addcontentsline{toc}{section}{大きさ \texorpdfstring{\(1 \times 2\)}{1 × 2} の\emph{\texorpdfstring{\(\alpha\)}{α}}}`}},
	{name: "しおり用の文字：書体・空き・関数の命令は外し、ほかは TeX のまま", rmd: "## $\\mathrm{H_2O}$、$\\text{最大}\\,x$、$\\sin\\theta$、$\\left(\\mathbf{\\mathit{A}}\\right)$、$\\frac{1}{2}$、$50\\%$、$\\foo\\in\\mathbb{R}$\n", format: "latex",
		has: []string{`{H\_2O}`, `{最大 x}`, `{sinθ}`, `{(A)}`, `{\textbackslash frac\{1\}\{2\}}`, `{50\%}`, `{\textbackslash foo∈R}`}},
	{name: "しおり用の文字：波括弧・見えない括弧・引用符", rmd: "# $\\{a\\}$、$\\left\\{x\\mid x>0\\right\\}$、$\\left.y\\right|$、$\\text{“日本”と’}$\n", format: "latex",
		has: []string{`{\{a\}}`, `{\{x\textbar{} x\textgreater0\}}`, `{y\textbar{}}`, `{“日本”と’}}`}},
	{name: "番号つきの見出しの数式は変えない（Pandoc がしおり用の文字を付ける）", rmd: "#1 $1 \\times 2$\n", format: "latex", has: []string{`\section{\texorpdfstring{\(1 \times 2\)}{1 \textbackslash times 2}}`}},
	{name: "HTML の番号なしの見出しの数式は変えない", rmd: "# $1 \\times 2$\n", format: "html", hasNot: []string{"texorpdfstring"}},

	// タイトルと著者
	{name: "タイトルは本文に出さない", rmd: "---\ntitle: 題名\nauthor: 著者\n---\n\n本文\n", format: "latex", hasNot: []string{`\maketitle`}},
	{name: "対応外のメタデータは反映しない", rmd: "---\ntitle: a\nheader-includes: XYZHEADER\n---\n\n本文\n", format: "latex", hasNot: []string{"XYZHEADER"}},

	// 表紙
	{name: "cover がなければ表紙を付けない", rmd: "---\ntitle: 題名\n---\n\n本文\n", format: "latex", hasNot: []string{"titlepage", "題名"}},
	{name: "cover: false なら表紙を付けない", rmd: "---\ntitle: 題名\ncover: false\n---\n\n本文\n", format: "latex", hasNot: []string{"titlepage"}},
	{name: "表紙は本文の前の titlepage", rmd: coverDoc, format: "latex", order: []string{
		`\hypersetup{pageanchor=false}`, `\begin{titlepage}`, `\vspace*{40mm}`,
		`{\noindent\centering\fontsize{24pt}{28.8pt}\selectfont\addfontfeatures{FakeBold=5.714}\addCJKfontfeatures{FakeBold=5.714} 実験レポート\par}`,
		`{\noindent\centering\fontsize{14pt}{16.8pt}\selectfont \textbf{副題}\par}`, `\vspace*{\fill}`,
		`\begin{tabular}{@{}l@{\hspace{2em}}l@{}}`, "科目 & 情報工学実験 \\\\", "学籍番号 & 1234567 \\\\", "氏名 & 山田 太郎 \\\\", `\end{tabular}`,
		`\end{titlepage}`, `\hypersetup{pageanchor=true}`, "本文"}},
	{name: "値のない行は表紙に出さない", rmd: coverDoc, format: "latex", hasNot: []string{"担当教員", "提出日", "所属"}},
	{name: "cover: true なら title と author だけ", rmd: "---\ntitle: 題名\nauthor: [山田, 佐藤]\ncover: true\n---\n\n本文\n", format: "latex", has: []string{`{FakeBold=5.714} 題名\par}`, "氏名 & 山田、佐藤 \\\\"}},
	{name: "HTML の表紙", rmd: coverDoc, format: "html", has: []string{`class="reportmd-cover"`, "font-size: 24pt; font-weight: bold;", "学籍番号　1234567"}, hasNot: []string{"titlepage"}},
	{name: "表紙の値は本文の変換を受けない", rmd: "---\ntitle: \"![f:図](a.png)\"\ncover: true\n---\n", format: "latex", hasNot: []string{"図1"}},

	// 図表の番号（HTML）
	{name: "図は出現順に採番", rmd: "![f:一つ目](a.png)\n\n![f:二つ目](b.png)\n", format: "html", has: []string{">図1 一つ目</figcaption>", ">図2 二つ目</figcaption>"}},
	{name: "表は図と別の連番", rmd: "![f:図](a.png)\n\n![t:一つ目]\n" + smallTable + "\n![f:図](b.png)\n\n![t:二つ目]\n" + smallTable, format: "html", has: []string{"<caption>表1 一つ目</caption>", "<caption>表2 二つ目</caption>", ">図2 図</figcaption>"}},
	{name: "タイトルが空なら番号だけ", rmd: "![f](a.png)\n\n![t]\n" + smallTable, format: "html", has: []string{">図1</figcaption>", "<caption>表1</caption>"}},
	{name: "設定でラベルを変えられる", rmd: "![f:A](a.png)\n\n![t:B]\n" + smallTable, format: "html", settings: map[string]any{"figure_label": "Fig.", "table_label": "Table"}, has: []string{">Fig.1 A</figcaption>", "<caption>Table1 B</caption>"}},
	{name: "通常の画像は図にしない", rmd: "![図](a.png)\n", format: "html", hasNot: []string{"図1"}},

	// 図表（LaTeX）
	{name: "図は浮動体にしない", rmd: "![f:システム構成図](a.png)\n", format: "latex", has: []string{`\begin{samepage}\begin{center}`, "図1 システム構成図"}, hasNot: []string{`\begin{figure}`, `\caption`}},
	{name: "図のキャプションは既定で下", rmd: "![f:図](a.png)\n", format: "latex", order: []string{`\includegraphics`, "図1 図"}},
	{name: "figure_position top", rmd: "![f:図](a.png)\n", format: "latex", settings: map[string]any{"figure_position": "top"}, order: []string{"図1 図", `\includegraphics`}},
	{name: "表のキャプションは既定で上", rmd: "![t:実験結果]\n" + smallTable, format: "latex", has: []string{`\reportmdcaptionbegin{t}表1 実験結果\reportmdcaptionend`, `\reportmdcaptiontop{2}`}, hasNot: []string{`\caption`, `\reportmdcaptionbottom`}, order: []string{"表1 実験結果", `\begin{longtable}`, `\reportmdcaptiontop{2}`, `\reportmdruletop`, `\endfirsthead`}},
	{name: "table_position bottom", rmd: "![t:実験結果]\n" + smallTable, format: "latex", settings: map[string]any{"table_position": "bottom"}, hasNot: []string{`\reportmdcaptiontop`, `\reportmdcaptionbegin`}, order: []string{`\endfoot`, `\endlastfoot`, `A & 10 \\*`, `\reportmdrulebottom`, `\noalign{\nobreak}\reportmdcaptionbottom{2}`, "表1", "実験結果", `\reportmdcaptionbottomend`, `\end{longtable}`}},
	{name: "画像の width", rmd: "![f:図](a.png){width=50%}\n", format: "latex", has: []string{`width=0.5\textwidth`}},

	// 表の組版
	{name: "longtable に組む", rmd: "![t:結果]\n" + threeRows, format: "latex", has: []string{`{\reportmdtablestyle`, `\begin{longtable}{!{\reportmdvside}l!{\reportmdvrule}r!{\reportmdvside}}`, `\end{longtable}\reportmdtableend}`}, hasNot: []string{"reportmdtablebox", `\begin{tabular}`}},
	{name: "見出しをくり返す", rmd: "![t:結果]\n" + threeRows, format: "latex", count: map[string]int{`\reportmdtablehead{条件}`: 2, `\reportmdruletop`: 2},
		order: []string{`\reportmdruletop`, `\reportmdtablehead{条件}`, `\reportmdruleheader`, `\endfirsthead`, `\reportmdruletop`, `\reportmdtablehead{条件}`, `\reportmdruleheader`, `\endhead`, `\reportmdtablebreakfoot\reportmdrulebottom`, `\endfoot`, `\endlastfoot`, "A &", `\reportmdrulebottom`, `\end{longtable}`}},
	{name: "罫線の順序", rmd: "![t:結果]\n" + threeRows, format: "latex", order: []string{`\endlastfoot`, "A &", `\reportmdrulerows`, "B &", `\reportmdrulerows`, "C &", `\end{longtable}`}},
	{name: "最初と最後の2行は分けない", rmd: "| a | b |\n|---|---|\n| 1 | x |\n| 2 | x |\n| 3 | x |\n| 4 | x |\n| 5 | x |\n", format: "latex",
		has: []string{"1 & x \\\\*\n\\reportmdrulerows\\noalign{\\nobreak}\n2 & x \\\\\n\\reportmdrulerows\n3 & x \\\\\n\\reportmdrulerows\n4 & x \\\\*\n\\reportmdrulerows\\noalign{\\nobreak}\n5 & x \\\\*\n\\reportmdrulebottom\n\\end{longtable}"}},
	{name: "くり返す見出し行には行き先を付けない", rmd: "| [a]{#x} | b |\n|---|---|\n| 1 | 2 |\n", format: "latex",
		count: map[string]int{`\reportmdrepeatedcell`: 1},
		order: []string{`\hypertarget{x}`, `\endfirsthead`, `{\reportmdrepeatedcell\reportmdtablehead{`, `\endhead`}},
	{name: "セルの脚注のコードブロックは先に保存する", rmd: "| a[^c] | b[^c] |\n|---|---|\n| 1[^d] | 2 |\n\n[^c]: 脚注\n\n    ```\n    x # y\n    ```\n\n[^d]: 脚注\n\n    ```python\n    z = 1\n    ```\n", format: "latex",
		order: []string{`\begin{reportmdsavecode}{1}`, "x # y", `\end{reportmdsavecode}`, `\begin{Highlighting}`, `\begin{longtable}`, `\reportmdusecode{1}`}, count: map[string]int{`\begin{reportmdsavecode}`: 3, `\reportmdusecode{`: 3}},
	{name: "表の脚は改ページさせない", rmd: "+---+---+\n| a | b |\n+===+===+\n| 1 | 2 |\n+---+---+\n| 3 | 4 |\n+===+===+\n| 5 | 6 |\n+---+---+\n| 7 | 8 |\n+===+===+\n", format: "latex",
		order: []string{"1 &", `\reportmdrulerows`, `3 & 4 \\*`, `\reportmdruleheader\noalign{\nobreak}`, `5 & 6 \\*`, `7 & 8 \\*`, `\reportmdrulebottom`, `\end{longtable}`}},
	{name: "脚注の中の表は tabular", rmd: "本文[^1]\n\n[^1]: 脚注\n\n    | a | b |\n    |---|---|\n    | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{reportmdtablebox}`, `{\reportmdtablefont`, `\begin{tabular}`, `\end{tabular}\par}`}, hasNot: []string{"longtable", "reportmd-unsplit"}},
	{name: "箇条書きの最初の表は tabular", rmd: "- | a | b |\n  |---|---|\n  | 1 | 2 |\n\n  続き\n\n  | c | d |\n  |---|---|\n  | 3 | 4 |\n", format: "latex",
		count: map[string]int{`\begin{tabular}`: 1, `\begin{longtable}`: 1}, order: []string{`\begin{tabular}`, "続き", `\begin{longtable}`}, hasNot: []string{"reportmd-unsplit"}},
	{name: "番号つき箇条書きの最初の表（キャプションつき）は tabular", rmd: "1. ::: {.reportmd-table-caption}\n   結果\n   :::\n\n   | a | b |\n   |---|---|\n   | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{reportmdtablebox}`, `\begin{tabular}`, "表1 結果"}, hasNot: []string{"longtable"}},
	{name: "入れ子の表は内側だけ tabular", rmd: "+-----+---------------+\n| a   | b             |\n+=====+===============+\n| x   | | c | d |     |\n|     | |---|---|     |\n|     | | 1 | 2 |     |\n+-----+---------------+\n", format: "latex",
		count: map[string]int{`\begin{longtable}`: 1, `\begin{tabular}`: 1}, order: []string{`\begin{longtable}`, `\begin{tabular}`, `\end{tabular}`, `\end{longtable}`}},
	{name: "見出し行の脚注は集めて本文の最初に出す", rmd: "| a[^1] | b |\n|---|---|\n| 1 | 2[^2] |\n\n[^1]: 見出しの脚注\n[^2]: セルの脚注\n", format: "latex",
		count: map[string]int{`\reportmdcollectnotes`: 1, `見出しの脚注`: 1},
		order: []string{`{\reportmdcollectnotes\reportmdtablehead{a\footnote{見出しの脚注}}}`, `\endfirsthead`, `\endhead`, `\endlastfoot`, `\reportmdtablenotes`, `2\footnote{セルの脚注}`}},
	{name: "キャプションの脚注はそのまま", rmd: "![t:結果[^1]]\n| a | b |\n|---|---|\n| 1 | 2 |\n\n[^1]: キャプションの脚注\n", format: "latex",
		has: []string{`\reportmdcaptionbegin{t}表1 結果\footnote{キャプションの脚注}\reportmdcaptionend`}, hasNot: []string{`\reportmdcollectnotes`, `\footnotemark`}},
	{name: "キャプションの脚注にコードブロックがあれば分割しない", rmd: "![t:結果[^1]]\n| a | b |\n|---|---|\n| 1 | 2 |\n\n[^1]: 脚注\n\n    ```\n    a#b\n    ```\n", format: "latex",
		has: []string{`\begin{reportmdtablebox}`, `\begin{tabular}`}, hasNot: []string{"longtable", `\reportmdcaptionbegin`}},
	{name: "上のキャプションの verb は分割する表のまま", rmd: "![t:a `\\verb|#|`{=latex} b]\n| a | b |\n|---|---|\n| 1 | 2 |\n", format: "latex",
		has: []string{`\begin{longtable}`, `\reportmdcaptionbegin{t}`}},
	{name: "下のキャプションの verb は分割しない", rmd: "![t:a `\\verb|#|`{=latex} b]\n| a | b |\n|---|---|\n| 1 | 2 |\n", format: "latex", settings: map[string]any{"table_position": "bottom"},
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "下のキャプションの Verb も分割しない", rmd: "![t:a `\\Verb|#|`{=latex} b]\n| a | b |\n|---|---|\n| 1 | 2 |\n", format: "latex", settings: map[string]any{"table_position": "bottom"},
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "下のキャプションの文中のコードは分割する表のまま", rmd: "![t:a `x#y` b]\n| a | b |\n|---|---|\n| 1 | 2 |\n", format: "latex", settings: map[string]any{"table_position": "bottom"},
		has: []string{`\begin{longtable}`, `\reportmdcaptionbottom{2}`}},
	{name: "full の下のキャプションの言語名付きのコードは分割しない", rmd: "![t:a `x  y`{.python} b]\n| a | b |\n|---|---|\n| 1 | 2 |\n", format: "latex", settings: map[string]any{"table_position": "bottom", "table_width": "full"},
		has: []string{`\begin{tabularx}`}, hasNot: []string{"xltabular"}},
	{name: "auto の下のキャプションの言語名付きのコードは分割する", rmd: "![t:a `x  y`{.python} b]\n| a | b |\n|---|---|\n| 1 | 2 |\n", format: "latex", settings: map[string]any{"table_position": "bottom"},
		has: []string{`\begin{longtable}`}},
	{name: "引用の最初の表は分割する表", rmd: "> | a | b |\n> |---|---|\n> | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{longtable}`}},
	{name: "width full は xltabular", rmd: "| a | b |\n|---|---|\n| 1 | 2 |\n", format: "latex", settings: map[string]any{"table_width": "full"},
		has: []string{`\begin{xltabular}{\linewidth}`}},
	{name: "箇条書きの最初の引用の中の表は tabular", rmd: "- > | a | b |\n  > |---|---|\n  > | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "項目の最初の生の LaTeX の後の表は tabular", rmd: "- ```{=latex}\n  \\small\n  ```\n\n  | a | b |\n  |---|---|\n  | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "定義の最初の生の LaTeX の後の表は tabular", rmd: "用語\n:   ```{=latex}\n    \\small\n    ```\n\n    | a | b |\n    |---|---|\n    | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "項目の最初の引用の生の LaTeX の後の表は tabular", rmd: "- > ```{=latex}\n  > \\small\n  > ```\n  >\n  > | a | b |\n  > |---|---|\n  > | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "項目の最初の生の LaTeX だけの Div の後の表は tabular", rmd: "- ::: {}\n  ```{=latex}\n  \\small\n  ```\n  :::\n\n  | a | b |\n  |---|---|\n  | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "項目の最初の図の後の表は tabular", rmd: "1. ![画像](a.png)\n\n   | a | b |\n   |---|---|\n   | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "項目の最初の名前だけの Span の後の表は tabular", rmd: "- []{#aa}\n\n  | a | b |\n  |---|---|\n  | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "項目の最初の文中の生の LaTeX だけの段落の後の表は tabular", rmd: "- `\\label{bb}`{=latex}\n\n  | a | b |\n  |---|---|\n  | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{tabular}`}, hasNot: []string{"longtable"}},
	{name: "項目の文中のコードの段落の後の表は分割する表", rmd: "- `code`\n\n  | a | b |\n  |---|---|\n  | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{longtable}`}},
	{name: "項目の図の後の段落の見出しの前で記号を出す", rmd: "- ![図](a.png)\n\n  #### 見出し\n\n  文。\n", format: "latex",
		has: []string{"\\reportmdflushlabel\n"}},
	{name: "項目の最初の段落の見出しは Pandoc のまま", rmd: "- #### 見出し\n\n  文。\n", format: "latex",
		has: []string{`\item ~`}, hasNot: []string{`\reportmdflushlabel`}},
	{name: "項目の段落の後の段落の見出しはそのまま", rmd: "- 文。\n\n  #### 見出し\n\n  文。\n", format: "latex",
		hasNot: []string{`\reportmdflushlabel`}},
	{name: "項目の最初の引用の段落の見出しは Pandoc のまま", rmd: "- > #### 見出し\n  >\n  > 文。\n", format: "latex",
		hasNot: []string{`\reportmdflushlabel`}},
	{name: "項目の引用の図の後の段落の見出しは Pandoc のまま", rmd: "- > ![図](a.png)\n  >\n  > #### 見出し\n  >\n  > 文。\n", format: "latex",
		hasNot: []string{`\reportmdflushlabel`}},
	{name: "引用の中の項目の図の後の段落の見出しは Pandoc のまま", rmd: "> - ![図](a.png)\n>\n>   #### 見出し\n>\n>   文。\n", format: "latex",
		hasNot: []string{`\reportmdflushlabel`}},
	{name: "項目の Div の図の後の段落の見出しの前で記号を出す", rmd: "- ::: {}\n  ![図](a.png)\n\n  #### 見出し\n\n  文。\n  :::\n", format: "latex",
		has: []string{"\\reportmdflushlabel\n"}},
	{name: "項目の段落の後の表は分割する表", rmd: "- ```{=latex}\n  \\small\n  ```\n\n  段落\n\n  | a | b |\n  |---|---|\n  | 1 | 2 |\n", format: "latex",
		has: []string{`\begin{longtable}`}},
	{name: "縦に結合したセルの行は分けない", rmd: "+---+---+\n| a | b |\n+===+===+\n| 1 | p |\n+---+---+\n| 2 | q |\n+---+---+\n| 3 | r |\n+   +---+\n|   | s |\n+---+---+\n| 4 | t |\n+---+---+\n| 5 | u |\n+---+---+\n| 6 | v |\n+---+---+\n", format: "latex",
		has: []string{"2 & q \\\\\n\\reportmdrulerows\n", "r \\\\*\n\\reportmdrulerows\\noalign{\\nobreak}\n", "s \\\\\n\\reportmdrulerows\n4 & t"}},
	{name: "表の印は HTML に残さない", rmd: "- | a | b |\n  |---|---|\n  | 1 | 2 |\n", format: "html", hasNot: []string{"reportmd-unsplit"}},
	{name: "見出しは既定で中央揃え", rmd: "![t:結果]\n" + threeRows, format: "latex", has: []string{`\multicolumn{1}{!{\reportmdvside}c!{\reportmdvrule}}{\reportmdtablehead{条件}}`, `\multicolumn{1}{c!{\reportmdvside}}{\reportmdtablehead{結果}}`}},
	{name: "header.align column", rmd: "![t:結果]\n" + threeRows, format: "latex", settings: map[string]any{"table_header_align": "column"}, has: []string{`\reportmdtablehead{条件} & \reportmdtablehead{結果} \\`}},
	{name: "セルのインライン書式", rmd: "![t]\n| a | b |\n|---|---|\n| **太字** | $x^2$ |\n", format: "latex", has: []string{`\textbf{太字} & \(x^2\) \\`}},
	{name: "width full は xltabular", rmd: "![t:結果]\n" + threeRows, format: "latex", settings: map[string]any{"table_width": "full"}, has: []string{`\begin{xltabular}{\linewidth}{!{\reportmdvside}>{\raggedright\arraybackslash}X!{\reportmdvrule}>{\raggedleft\arraybackslash}X!{\reportmdvside}}`, `\end{xltabular}`}},
	{name: "脚注の中の width full は tabularx", rmd: "本文[^1]\n\n[^1]: 脚注\n\n    | a | b |\n    |---|---|\n    | 1 | 2 |\n", format: "latex", settings: map[string]any{"table_width": "full"}, has: []string{`\begin{tabularx}{\linewidth}`}},
	{name: "![t] のない表も同じ形・番号なし", rmd: threeRows, format: "latex", has: []string{`\begin{longtable}`}, hasNot: []string{"表1", "reportmdcaption"}},
	{name: "標準のキャプションはそのまま", rmd: threeRows + "\n: 標準のキャプション\n", format: "latex", hasNot: []string{"表1"}, order: []string{`\reportmdcaptionbegin{t}標準のキャプション\reportmdcaptionend`, `\begin{longtable}`, `\reportmdcaptiontop{2}`}},

	// 参照
	{name: "@名前 を図表の番号に", rmd: refDoc + "@sys と @result と @third を参照。\n", format: "plain", has: []string{"図1 と 表1 と 図3 を参照。"}},
	{name: "後ろの図表も参照できる", rmd: "@third を見よ。\n\n" + refDoc, format: "plain", has: []string{"図3 を見よ。"}},
	{name: "直後の日本語", rmd: refDoc + "@sysに示すように、@resultの値は\n", format: "plain", has: []string{"図1に示すように、表1の値は"}},
	{name: "@{名前}", rmd: refDoc + "@{result}に示す。\n", format: "plain", has: []string{"表1に示す。"}},
	{name: "[@a; @b]", rmd: refDoc + "[@sys; @result] を参照。\n", format: "plain", has: []string{"図1、表1 を参照。"}},
	{name: "直前が日本語の @名前・@{名前}", rmd: refDoc + "結果を@{result}に示す。結果を@resultに示す。構成は@sys、@thirdと@{sys}。\n", format: "plain",
		has: []string{"結果を表1に示す。結果を表1に示す。構成は図1、図3と図1。"}},
	{name: "直前が日本語で、名前のあとが半角の記号", rmd: refDoc + "構成は@sys. 結果は@result, 次は@third)\n", format: "plain", has: []string{"構成は図1. 結果は表1, 次は図3)"}},
	{name: "直前が日本語の、日本語の名前", rmd: "![f:構成](a.png){#全体図}\n\n構成を@全体図に示す。構成を@{全体図}に示す。\n", format: "plain", has: []string{"構成を図1に示す。構成を図1に示す。"}},
	{name: "直前が太字などの日本語の @名前", rmd: refDoc + "**結果**@resultと*構成*@{sys}に示す。**構成は@sys**\n", format: "html",
		has: []string{`<strong>結果</strong><a href="#result">表1</a>と<em>構成</em><a href="#sys">図1</a>に示す。<strong>構成は<a href="#sys">図1</a></strong>`}},
	{name: "直前が日本語の参照もリンク", rmd: refDoc + "結果を@sysに示す\n", format: "latex", has: []string{`結果を\protect\hyperlink{sys}{図1}に示す`}},
	{name: "見出し・表・キャプションの中の、直前が日本語の @名前", rmd: refDoc + "# 構成は@sys\n\n![t:値は@sysと同じ]\n| 図は@third | b |\n|---|---|\n| 表は@{result} | 2 |\n", format: "plain",
		has: []string{"構成は図1", "値は図1と同じ", "図は図3", "表は表1"}},
	{name: "直前が日本語でも、コード・メールアドレス・URL は置き換えない", rmd: refDoc + "`値@sys` と、連絡先はa@sys.com、<https://example.com/図@sys>、$値@sys$\n", format: "html",
		has: []string{"値@sys</code>", "連絡先はa@sys.com", ">https://example.com/図@sys</a>"}, count: map[string]int{`href="#sys"`: 0}},
	{name: "直前がギリシャ文字・ローマ数字・丸数字などの @名前", rmd: refDoc + "係数α@resultと第Ⅱ@{result}と①@resultとＡ@result\n", format: "plain", has: []string{"係数α表1と第Ⅱ表1と①表1とＡ表1"}},
	{name: "直前が句読点・括弧・絵文字の @名前", rmd: refDoc + "結果、@resultと（@{result}）と😀@result\n", format: "plain", has: []string{"結果、表1と（表1）と😀表1"}},
	{name: "直前が欧文の文字なら、メールアドレスとして置き換えない", rmd: refDoc + "josé@sys.com と é@sys\n", format: "plain", has: []string{"josé@sys.com と é@sys"}},
	{name: "直前が日本語の @{名前} の、-- や ... のある名前", rmd: "![f:甲](a.png){#fig--a}\n\n![f:乙](a.png){#b---c}\n\n![f:丙](a.png){#d...e}\n\n甲は@{fig--a}、乙は@{b---c}、丙は@{d...e}に。\n", format: "plain", has: []string{"甲は図1、乙は図2、丙は図3に。"}},
	{name: "続けて書いた、直前が日本語の @名前", rmd: refDoc + "図は@{sys}@{third}と@sys@result\n", format: "plain", has: []string{"図は図1図3と図1表1"}},
	{name: "エスケープした @ は、記号のあとなら置き換えない", rmd: refDoc + "（\\@sys）と \\@sys\n", format: "plain", has: []string{"（@sys）と @sys"}},
	{name: "コードとメールアドレスは置き換えない", rmd: refDoc + "`@sys` と a@sys.com\n", format: "plain", has: []string{"@sys", "a@sys.com"}, hasNot: []string{"図1 と"}},

	// 参照のリンク（PDF 内で、クリックすると参照先へ移動する）
	{name: "参照は参照先へのリンク", rmd: refDoc + "$$ E $$ {#eq}\n\n@sys と @result と @eq\n", format: "latex", has: []string{
		`\begin{samepage}\begin{center}\hypertarget{sys}{}`, `\protect\hypertarget{result}{}{}表1 結果`, `\protect\hypertarget{eq}{}{}\[ E`,
		`\protect\hyperlink{sys}{図1} と \protect\hyperlink{result}{表1} と \protect\hyperlink{eq}{式(1)}`}},
	{name: "名前のない図表には目印を置かない", rmd: "![f:図](a.png)\n\n![t:表]\n" + smallTable, format: "latex", hasNot: []string{"hypertarget"}},
	{name: "直後の日本語はリンクの外", rmd: refDoc + "@sysに示す\n", format: "latex", has: []string{`\protect\hyperlink{sys}{図1}に示す`}},
	{name: "同じ名前の2つ目には目印を置かない", rmd: "![f:a](a.png){#x}\n\n![f:b](b.png){#x}\n\n@x\n", format: "latex", has: []string{`\protect\hyperlink{x}{図1}`}, order: []string{`\hypertarget{x}`, "図1 a", "図2 b"}, hasNot: []string{"hypertarget{x}{}\\includegraphics"}},
	{name: "HTML でもリンク", rmd: refDoc + "@sys\n", format: "html", has: []string{`id="sys"`, `href="#sys"`}},

	// 数式
	{name: "数式の通し番号", rmd: eqDoc, format: "latex", has: []string{"\\[\nK = \\frac{1}{2} m v^2 % 運動エネルギー\n\\tag{1}\\]", `\[ a + b \]`, "\\[ E = mc^2\n\\tag{2}\\]"}, hasNot: []string{"reportmd-equation"}},
	{name: "式の参照", rmd: eqDoc + "@kineticと @energy\n", format: "plain", has: []string{"式(1)と 式(2)"}},
	{name: "equation_label", rmd: eqDoc + "@energy\n", format: "plain", settings: map[string]any{"equation_label": "Eq."}, has: []string{"Eq.(2)"}},
	{name: "equation_numbering false", rmd: eqDoc, format: "latex", settings: map[string]any{"equation_numbering": false}, hasNot: []string{`\tag`}},
	{name: "インライン数式は番号なし", rmd: "本文 $x^2$ の式\n", format: "latex", has: []string{`\(x^2\)`}, hasNot: []string{`\tag`}},

	// 段落の途中の改行
	{name: "日本語どうしの改行は詰める", rmd: "日本語の\n文章。\n\n日本語\nEnglish\n", format: "html", has: []string{"日本語の文章。", "日本語 English"}},

	// 字下げ
	{name: "2スペースの字下げ", rmd: "  段落です\n", format: "latex", has: []string{`\noindent\hspace*{\reportmdchar}段落です`}, hasNot: []string{"reportmd-indent"}},

	// コードブロック
	{name: "コードブロックは reportmdcode で囲む", rmd: codeDoc, format: "latex",
		order: []string{`\begin{reportmdcode}`, `\begin{Highlighting}`, `\KeywordTok{def}`, `\end{Highlighting}`, `\end{reportmdcode}`,
			`\begin{reportmdcode}`, `\begin{verbatim}`, "plain block", `\end{verbatim}`, `\end{reportmdcode}`}},
	{name: "リストの中のコードブロック", rmd: "- 項目\n\n  ```\n  x = 1\n  ```\n", format: "latex",
		order: []string{`\item`, `\begin{reportmdcode}`, "x = 1", `\end{reportmdcode}`, `\end{itemize}`}},
	// HTML：囲みの書式は、header-includes の CSS で1回だけ出す（-s で文書全体にして確かめる）
	{name: "HTML は .reportmd-code の div で囲む", rmd: codeDoc, format: "html", extra: []string{"-s", "--metadata=pagetitle:t"},
		order: []string{"<style>", `.reportmd-code { margin: 1em 0; padding: 5.25pt; font-size: 10.5pt; line-height: 15.12pt; background: #F5F5F5; border: 0.4pt solid #BFBFBF; }`,
			// 言語名付きのコードにも効くよう、Pandoc の pre > code.sourceCode より強い指定にする
			`.reportmd-code pre > code.sourceCode { white-space: pre-wrap;`, `.reportmd-code pre > code.sourceCode > span { line-height: inherit; }`, "</style>",
			`<div class="reportmd-code">`, `class="sourceCode python"`, `<div class="reportmd-code">`, "plain block"}},
	{name: "HTML の CSS は1回だけ", rmd: codeDoc + "\n```\nthird\n```\n", format: "html", extra: []string{"-s", "--metadata=pagetitle:t"},
		count: map[string]int{".reportmd-code {": 1, `<div class="reportmd-code">`: 3}},
	{name: "HTML の背景と枠を付けない", rmd: codeDoc, format: "html", extra: []string{"-s", "--metadata=pagetitle:t"}, settings: map[string]any{"code_background": "", "code_border": ""},
		has: []string{`.reportmd-code { margin: 1em 0; padding: 5.25pt; font-size: 10.5pt; line-height: 15.12pt; }`}, hasNot: []string{"background: #", "border: 0.4pt"}},
	{name: "コードブロックがなければ CSS を出さない", rmd: "本文\n", format: "html", extra: []string{"-s", "--metadata=pagetitle:t"}, hasNot: []string{"reportmd-code"}},
	{name: "PDF・HTML 以外ではコードブロックを囲まない", rmd: codeDoc, format: "native", has: []string{`CodeBlock`, `[ "python" ]`}, hasNot: []string{"reportmdcode", "Div"}},

	// 文中のコード
	{name: "文中のコードは背景の箱で囲む", rmd: "a `x` b\n", format: "latex",
		has: []string{`a \reportmdinlinecodestart{}\texttt{x}\reportmdinlinecodeend{} b`}},
	// 空白は箱に入れず、1文字ごとに \reportmdinlinecodespace{} にする
	{name: "文中のコードは空白で分ける", rmd: "`paste  -l 10` と\n", format: "latex",
		has: []string{`\reportmdinlinecodestart{}\texttt{paste}\reportmdinlinecodespace{}\reportmdinlinecodespace{}\texttt{-l}\reportmdinlinecodespace{}\texttt{10}\reportmdinlinecodeend{}`}},
	{name: "言語名付きの文中のコードは分けない", rmd: "`def f(x)`{.python}\n", format: "latex",
		has: []string{`\reportmdinlinecodestart{}\VERB|\KeywordTok{def}\NormalTok{ f(x)}|\reportmdinlinecodeend{}`}, hasNot: []string{"reportmdinlinecodespace"}},
	// 和文の文字（句読点・括弧は除く）と接する側にだけ、和文と欧文の間のアキを入れる
	{name: "和文と接する文中のコードにはアキを入れる", rmd: "本文の`x`と、`y`。「`z`」 `w` 英\n", format: "latex",
		has: []string{`本文の{}\CJKecglue{}\reportmdinlinecodestart{}\texttt{x}\reportmdinlinecodeend{}\CJKecglue{}と、`,
			`と、\reportmdinlinecodestart{}\texttt{y}\reportmdinlinecodeend{}。`, `「\reportmdinlinecodestart{}\texttt{z}\reportmdinlinecodeend{}」`,
			`」 \reportmdinlinecodestart{}\texttt{w}\reportmdinlinecodeend{} 英`},
		count: map[string]int{`\CJKecglue`: 2}},
	// 々・〆・〇・〻と拡張漢字（𠮷）も和文の文字
	{name: "々や拡張漢字と接する文中のコードにもアキを入れる", rmd: "人々`a`〆 〇`b`〻 𠮷`c`\n", format: "latex",
		has: []string{`人々{}\CJKecglue{}\reportmdinlinecodestart{}\texttt{a}\reportmdinlinecodeend{}\CJKecglue{}〆`,
			`〇{}\CJKecglue{}\reportmdinlinecodestart{}\texttt{b}\reportmdinlinecodeend{}\CJKecglue{}〻`, `𠮷{}\CJKecglue{}\reportmdinlinecodestart{}`},
		count: map[string]int{`\CJKecglue`: 5}},
	{name: "見出し・表・脚注の文中のコード", rmd: "#1 見出しの `a`\n\n" + "| `b` | c |\n|---|---|\n| `d` | e |\n\n本文[^1]\n\n[^1]: 脚注の `f`\n", format: "latex",
		// 表の見出し行は、続きのページのためにもう一度書くので、b は2回
		count: map[string]int{`\reportmdinlinecodestart{}`: 5, `\reportmdinlinecodeend{}`: 5}},
	{name: "背景がなければ文中のコードを囲まない", rmd: "本文の`x`と\n", format: "latex", settings: map[string]any{"code_inline_background": ""},
		has: []string{`本文の\texttt{x}と`}, hasNot: []string{"reportmdinlinecode", "CJKecglue"}},
	{name: "HTML の文中のコードの背景", rmd: "a `x` b\n", format: "html", extra: []string{"-s", "--metadata=pagetitle:t"},
		has: []string{`:not(pre) > code { background: #E6E6E6; padding: 0.1em 0.25em; border-radius: 0.2em; }`, "<code>x</code>"}, hasNot: []string{".reportmd-code {"}},
	{name: "HTML はコードブロックと文中のコードの CSS を1回ずつ", rmd: codeDoc + "\na `x` b `y`\n", format: "html", extra: []string{"-s", "--metadata=pagetitle:t"},
		count: map[string]int{".reportmd-code {": 1, ":not(pre) > code {": 1}},
	{name: "HTML で背景がなければ文中のコードの CSS を出さない", rmd: "a `x` b\n", format: "html", extra: []string{"-s", "--metadata=pagetitle:t"}, settings: map[string]any{"code_inline_background": ""},
		hasNot: []string{":not(pre) > code"}},
	{name: "PDF・HTML・Word 以外では文中のコードを変えない", rmd: "a `x` b\n", format: "native", has: []string{`Code ( "" , [] , [] ) "x"`}, hasNot: []string{"RawInline"}},
}

const codeDoc = "```python\ndef hello():\n    print(\"こんにちは\")\n```\n\n~~~\nplain block\n~~~\n"

func TestFilter(t *testing.T) {
	for _, c := range filterCases {
		t.Run(c.name, func(t *testing.T) {
			out, _ := pandoc(t, c.rmd, c.format, c.settings, c.extra...)
			for s, want := range c.count {
				if got := strings.Count(out, s); got != want {
					t.Errorf("%q は %d 回のはず: %d 回", s, want, got)
				}
			}
			for _, want := range c.has {
				if !strings.Contains(out, want) {
					t.Errorf("%q が含まれるはず:\n%s", want, out)
				}
			}
			for _, unwanted := range c.hasNot {
				if strings.Contains(out, unwanted) {
					t.Errorf("%q は含まれないはず:\n%s", unwanted, out)
				}
			}
			pos := 0
			for _, want := range c.order {
				i := strings.Index(out[pos:], want)
				if i < 0 {
					t.Errorf("%q が順に出てくるはず:\n%s", want, out)
					break
				}
				pos += i + len(want)
			}
		})
	}
}

// 構文の色を付けない引数（入っている Pandoc の版に合わせたもの）でも囲み、Pandoc の警告は出ない。
func TestFilterNoHighlight(t *testing.T) {
	out, stderr := pandoc(t, codeDoc, "latex", nil, NoHighlightArg())
	if stderr != "" {
		t.Errorf("%s で Pandoc の警告が出ないはず: %s", NoHighlightArg(), stderr)
	}
	pos := 0
	for _, want := range []string{`\begin{reportmdcode}`, "\\begin{verbatim}\ndef hello():", `\end{reportmdcode}`} {
		i := strings.Index(out[pos:], want)
		if i < 0 {
			t.Fatalf("%q が順に出てくるはず:\n%s", want, out)
		}
		pos += i + len(want)
	}
	if strings.Contains(out, "Highlighting") {
		t.Errorf("構文の色を付けない:\n%s", out)
	}
}

func TestFilterWarnings(t *testing.T) {
	out, stderr := pandoc(t, "本文\n\n![f:図](a.png) 説明\n", "html", map[string]any{"source": "a.rmd"})
	if !strings.Contains(stderr, "a.rmd:3: warning: 図の行には、画像だけを書いてください") || !strings.Contains(out, "説明") || strings.Contains(out, "図1") {
		t.Errorf("図の行に画像以外の文字があれば警告して番号を付けない: %s", stderr)
	}

	out, stderr = pandoc(t, refDoc+"@nothing を参照。\n", "plain", map[string]any{"source": "a.rmd"})
	if !strings.Contains(stderr, "a.rmd: warning: 参照先の図表・数式が見つかりません: @nothing") || !strings.Contains(out, "@nothing を参照。") {
		t.Errorf("見つからない名前は警告して残す: %s", stderr)
	}

	out, stderr = pandoc(t, refDoc+"結果を@nothingに示す。値を@{none}に示す。\n", "plain", map[string]any{"source": "a.rmd"})
	for _, name := range []string{"@nothing", "@none"} {
		if !strings.Contains(stderr, "a.rmd: warning: 参照先の図表・数式が見つかりません: "+name) {
			t.Errorf("直前が日本語でも、見つからない名前 %s は警告する: %s", name, stderr)
		}
	}
	if !strings.Contains(out, "結果を@nothingに示す。値を@noneに示す。") {
		t.Errorf("直前が日本語でも、見つからない名前は残す: %s", out)
	}

	// 著者は参照の対象にしない（書いたとおりに出す。タイトルは TestCitationKeyInTitle）
	out, stderr = pandoc(t, "---\nauthor: 山田@東京大学\n---\n\n"+refDoc, "html", map[string]any{"source": "a.rmd"}, "-s")
	if strings.Contains(stderr, "参照先") || !strings.Contains(out, `content="山田@東京大学"`) {
		t.Errorf("著者の、直前が日本語の @ は変えず、警告もしない: %s\n%s", stderr, out)
	}

	_, stderr = pandoc(t, eqDoc, "latex", map[string]any{"source": "a.rmd", "equation_numbering": false})
	if !strings.Contains(stderr, "a.rmd:4: warning: 数式に番号を付けない設定") {
		t.Errorf("番号なしの設定で名前を付けた数式は警告する: %s", stderr)
	}
}

func TestFilterCoverLayout(t *testing.T) {
	cfg, err := config.New(map[string]any{"cover": map[string]any{"layout": []any{
		map[string]any{"text": "{{第 {回} 回}} {title}", "align": "right", "size": "10pt"},
		map[string]any{"space": "1cm"},
		map[string]any{"fields": []any{[]any{"{ラベル}", "{author}"}}, "align": "left", "bold": true},
	}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	rmd := "---\ntitle: 題名\nauthor: 山田\ncover:\n  回: 3\n  ラベル: 氏名\n---\n"
	out, _ := pandocWithConfig(t, rmd, "latex", nil, cfg)
	for _, want := range []string{
		`{\noindent\raggedleft\fontsize{10pt}{12pt}\selectfont \{第 3 回\} 題名\par}`,
		`\vspace*{1cm}`,
		// 文字サイズの指定がなければ、本文の文字サイズ（10.5pt）の強さ
		"{\\noindent\\raggedright\\addfontfeatures{FakeBold=2.5}\\addCJKfontfeatures{FakeBold=2.5} \\begin{tabular}{@{}l@{\\hspace{2em}}l@{}}\n氏名 & 山田 \\\\",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("%q が含まれるはず:\n%s", want, out)
		}
	}
	if strings.Contains(out, `\vspace*{40mm}`) {
		t.Errorf("既定のレイアウトは使わない")
	}
}

// 一時ディレクトリのパスに日本語があり、ロケールが UTF-8 でなくても、表紙を付ける。
// （以前は filter.lua が、一時ディレクトリの cover.json・docx.json を Lua の io.open で読んでいて、
// 開けないと黙って表紙を落としていた。いまはメタデータで渡すので、ファイルを開かない）
func TestCoverWithNonASCIITempDir(t *testing.T) {
	if _, err := exec.LookPath("pandoc"); err != nil {
		t.Skip("pandoc が見つかりません")
	}
	tmp := filepath.Join(t.TempDir(), "一時")
	if err := os.Mkdir(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, tmp)
	}
	rmd := "---\ntitle: 表紙の題名\ncover: {}\n---\n\n本文\n"

	// Word は、ロケールが UTF-8 でないと、Pandoc 自身が雛形（reference.docx）を開けずにエラーになる
	// （黙って表紙を落とすのではないので、ここでは UTF-8 のロケールで確かめる。Windows では io.open が開けなかった）
	if runtime.GOOS == "linux" {
		t.Setenv("LC_ALL", "C.UTF-8")
	}
	if doc := docxDocument(t, rmd, config.Default()); !strings.Contains(doc, "表紙の題名") {
		t.Errorf("Word に表紙を付ける:\n%s", doc)
	}

	t.Setenv("LC_ALL", "C")
	t.Setenv("LANG", "C")
	output := filepath.Join(t.TempDir(), "out.html")
	if _, err := Run(Options{Input: "a.reportmd", Output: output, Format: HTML, Config: config.Default(), Source: []byte(rmd)}); err != nil {
		t.Fatal(err)
	}
	if html, _ := os.ReadFile(output); !strings.Contains(string(html), "表紙の題名") {
		t.Errorf("HTML に表紙を付ける:\n%s", html)
	}
}

func TestFilterCoverWarnings(t *testing.T) {
	_, stderr := pandoc(t, "---\ntitle: a\ncover:\n  学生番号: 1\n  科目: b\n---\n", "latex", map[string]any{"source": "a.rmd"})
	if !strings.Contains(stderr, "a.rmd: warning: フロントマターの cover の「学生番号」は、表紙のレイアウト（設定の cover.layout）で使われていません") ||
		strings.Contains(stderr, "科目") {
		t.Errorf("レイアウトで使わない cover の値は警告する: %s", stderr)
	}

	// 渡した JSON を読めなければ、黙って落とさずに警告する
	doc := "---\ntitle: 表紙の題名\ncover: {}\n---\n\n本文\n"
	out, stderr := pandoc(t, doc, "html", map[string]any{"source": "a.rmd", "cover_json": "zz"})
	if !strings.Contains(stderr, "a.rmd: warning: 表紙のレイアウトを読めませんでした（表紙を付けずに出力します）") || strings.Contains(out, "表紙の題名") {
		t.Errorf("表紙のレイアウトを読めなければ、警告して表紙を付けない: %s", stderr)
	}
	out, stderr = pandoc(t, doc, "docx", map[string]any{"source": "a.rmd", "docx_json": "zz"})
	if !strings.Contains(stderr, "a.rmd: warning: Word の寸法を読めませんでした（表紙は、Word の表紙の書式を使わずに付けます）") {
		t.Errorf("Word の寸法を読めなければ、警告する: %s", stderr)
	}
	zipped, err := zip.NewReader(strings.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zipped.File {
		if f.Name == "word/document.xml" {
			rc, _ := f.Open()
			data, _ := io.ReadAll(rc)
			rc.Close()
			if !strings.Contains(string(data), "表紙の題名") {
				t.Errorf("Word の寸法を読めなくても、汎用の表紙は付ける")
			}
		}
	}
}

func TestFilterEquationOrder(t *testing.T) {
	out, _ := pandoc(t, "*強調 $$a$$* と $$b$$ 注[^1]\n$$c$$ {#c}\n\n[^1]: $$n$$\n\n@c\n", "latex", nil)
	got := regexp.MustCompile(`\\\[(\w)\n\s*\\tag\{(\d)\}`).FindAllStringSubmatch(out, -1)
	var pairs []string
	for _, m := range got {
		pairs = append(pairs, m[1]+m[2])
	}
	if strings.Join(pairs, " ") != "a1 b2 n3 c4" {
		t.Errorf("番号は文書の順（強調の中や脚注も数える）: %v", pairs)
	}
}

// pptxSlides は、前処理 → Pandoc（filter.lua）で PowerPoint を作り、スライドごとの文字を返す。
// 文字は「|」で区切り、画像は [画像]、表は [表]、題名の下の線は [線] と書く。
func pptxSlides(t *testing.T, rmd string) []string {
	t.Helper()
	if _, err := exec.LookPath("pandoc"); err != nil {
		t.Skip("pandoc が見つかりません")
	}
	dir := t.TempDir()
	// 画像は、中身が壊れていても Pandoc が読めるように、本物の PNG を使う
	png, err := os.ReadFile(filepath.Join("..", "..", "examples", "images", "pipeline.png"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "a.png"), png, 0o644)
	output := filepath.Join(dir, "out.pptx")
	if _, err := Run(Options{Input: filepath.Join(dir, "a.reportmd"), Output: output, Format: Pptx, Config: config.Default(), Source: []byte(rmd)}); err != nil {
		t.Fatal(err)
	}

	r, err := zip.OpenReader(output)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	files := map[string]*zip.File{}
	for _, f := range r.File {
		files[f.Name] = f
	}
	token := regexp.MustCompile(`<a:t>([^<]*)</a:t>|<p:pic>|<a:tbl>|name="` + ruleShapeName + `"`)
	var slides []string
	for i := 1; files[fmt.Sprintf("ppt/slides/slide%d.xml", i)] != nil; i++ {
		rc, err := files[fmt.Sprintf("ppt/slides/slide%d.xml", i)].Open()
		if err != nil {
			t.Fatal(err)
		}
		xml, _ := io.ReadAll(rc)
		rc.Close()
		var parts []string
		for _, m := range token.FindAllStringSubmatch(string(xml), -1) {
			switch m[0] {
			case "<p:pic>":
				parts = append(parts, "[画像]")
			case "<a:tbl>":
				parts = append(parts, "[表]")
			case `name="` + ruleShapeName + `"`:
				parts = append(parts, "[線]")
			default:
				parts = append(parts, m[1])
			}
		}
		slides = append(slides, strings.Join(parts, "|"))
	}
	return slides
}

func TestFilterPptx(t *testing.T) {
	cases := []struct {
		name string
		rmd  string
		want []string
	}{
		{"見出しごとに1枚。番号は文字で付ける", "#1 目的\n\n本文\n\n#1 原理\n\n#2 前提\n\n説明\n\n#3 細目\n\n# 番号なし\n\n#2 次\n",
			[]string{"1 目的|本文|[線]", "2 原理|[線]", "2.1 前提|説明|[線]", "2.1.1 細目|[線]", "番号なし|[線]", "2.2 次|[線]"}},
		{"改ページは新しいスライド", "#1 a\n\n前\n\n^\n\n後\n", []string{"1 a|前|[線]", "後"}},
		{"図は画像とキャプション", "#1 a\n\n![f:構成](a.png){#sys}\n\n@sysに示す\n", []string{"1 a|[画像]|図1 構成|図1に示す|[線]"}},
		{"表は番号つき", "![t:結果]{#r}\n| a | b |\n|---|---|\n| 1 | 2 |\n\n@r\n", []string{"[表]|a|b|1|2|表1 結果", "表1"}}, // 表のあとは、Pandoc が次のスライドにする
		{"脚注は最後の「注」のスライド", "#1 a\n\n本文[^1]と[^2]\n\n[^1]: 一つ目\n[^2]: 二つ目\n", []string{"1 a|本文|1|と|2|[線]", "注|一つ目|二つ目|[線]"}},
		{"日本語どうしの改行は詰める", "生成する\nレポート\n", []string{"生成するレポート"}},
		{"表紙だけで1枚", "---\ntitle: 題名\ncover: true\n---\n\n本文\n", []string{"題名", "本文"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := strings.Join(pptxSlides(t, c.rmd), "\n")
			if want := strings.Join(c.want, "\n"); got != want {
				t.Errorf("スライド:\n%s\nのはず:\n%s", got, want)
			}
		})
	}
}

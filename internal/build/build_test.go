package build

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"reportmd/internal/config"
)

// testdata の preamble_*.tex と meta_*.json は、Ruby 版 reportmd が同じ設定から
// 生成したもの。Go 版でも、同じプリアンブルとメタデータになることを確かめる。
// Go 版で加えた行（コードの中の欧文と和文のアキをなくす設定、コードブロック・文中のコードの書式、
// 長い表をページをまたいで分割する longtable の命令、PDF からコピーした文字を書いたとおりにする設定）は preamble_*.tex に、
// Go 版で加えた項目（code_*）は meta_*.json にも足してある。
var goldenCases = []string{"default", "grid", "custom", "misc"}

func loadCase(t *testing.T, name string) *config.Config {
	t.Helper()
	path := ""
	if name != "default" {
		path = filepath.Join("testdata", name+".json")
	}
	cfg, err := config.Load(path, "", "pdf")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestPreambleMatchesRubyVersion(t *testing.T) {
	for _, name := range goldenCases {
		t.Run(name, func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join("testdata", "preamble_"+name+".tex"))
			if err != nil {
				t.Fatal(err)
			}
			got := Preamble(loadCase(t, name))
			if got != string(want) {
				gotLines, wantLines := strings.Split(got, "\n"), strings.Split(string(want), "\n")
				for i := 0; i < len(gotLines) || i < len(wantLines); i++ {
					var g, w string
					if i < len(gotLines) {
						g = gotLines[i]
					}
					if i < len(wantLines) {
						w = wantLines[i]
					}
					if g != w {
						t.Errorf("%d 行目が違う\n期待: %q\n結果: %q", i+1, w, g)
						break
					}
				}
			}
		})
	}
}

func TestMetadataMatchesRubyVersion(t *testing.T) {
	for _, name := range goldenCases {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "meta_"+name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var want, got any
			if err := json.Unmarshal(data, &want); err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(Metadata(loadCase(t, name), "x.rmd"))
			json.Unmarshal(encoded, &got)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("\n期待: %v\n結果: %v", want, got)
			}
		})
	}
}

func TestMetadataTitleAndAuthor(t *testing.T) {
	cfg, err := config.New(map[string]any{"document": map[string]any{"title": "題名", "author": " "}}, "")
	if err != nil {
		t.Fatal(err)
	}
	meta := Metadata(cfg, "a.rmd")
	if meta["title"] != "題名" {
		t.Errorf("title を渡す")
	}
	if _, ok := meta["author"]; ok {
		t.Errorf("空の author は渡さない")
	}
}

func TestFormatFromPath(t *testing.T) {
	cases := map[string]Format{"a.pdf": PDF, "a.PDF": PDF, "b.tex": LaTeX, "c.html": HTML, "d.docx": Docx, "e.pptx": Pptx}
	for path, want := range cases {
		if got, ok := FormatFromPath(path); !ok || got != want {
			t.Errorf("%s -> %s（期待 %s）", path, got, want)
		}
	}
	if _, ok := FormatFromPath("a.txt"); ok {
		t.Errorf("対応していない拡張子")
	}
}

// code.highlight が false なら、構文の色を付けない引数を渡す（言語名などのクラスは残す）。
func TestPandocArgsHighlight(t *testing.T) {
	paths := map[string]string{"body.md": "b.md", "filter.lua": "f.lua", "meta.json": "m.json"}
	for _, format := range []Format{LaTeX, HTML, Docx, Pptx} {
		if args := strings.Join(PandocArgs(paths, "out", format, ""), " "); strings.Contains(args, "highlight") {
			t.Errorf("%s: 既定では構文の色を付ける: %s", format, args)
		}
		if args := strings.Join(PandocArgs(paths, "out", format, "--syntax-highlighting=none"), " "); !strings.Contains(args, " --syntax-highlighting=none ") {
			t.Errorf("%s: 色を付けない引数を渡す: %s", format, args)
		}
	}
}

// HTML のページの題名（<title>）は、設定の document.title、なければ入力ファイル名にする。
// 実際の引数で Pandoc を動かし、filter.lua が pagetitle を入れることも確かめる。
// 日本語の題名は、UTF-8 でないロケール（LANG が空など）でも文字化けしない。
func TestHTMLPageTitle(t *testing.T) {
	if _, err := exec.LookPath("pandoc"); err != nil {
		t.Skip("pandoc が見つかりません")
	}
	cases := []struct{ name, input, title, frontMatter, want string }{
		{"入力ファイル名", "report", "", "", "<title>report</title>"},
		{"日本語の入力ファイル名", "報告書", "", "", "<title>報告書</title>"},
		{"フロントマターの title があっても入力ファイル名", "report", "", "---\ntitle: 表題\n---\n\n", "<title>report</title>"},
		{"フロントマターの pagetitle より入力ファイル名", "report", "", "---\npagetitle: 別の題名\n---\n\n", "<title>report</title>"},
		{"document.title", "report", "設定の題名", "", "<title>設定の題名</title>"},
		{"document.title は Markdown として読まない", "report", "a *b* & c", "", "<title>a *b* &amp; c</title>"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := config.Default()
			cfg.Document.Title = c.title
			opts := Options{Input: filepath.Join(dir, c.input+".reportmd"), Config: cfg}
			output := filepath.Join(dir, "out.html")
			warnings, err := runPandoc(dir, c.frontMatter+"本文\n", output, HTML, opts, "")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(warnings, "title") {
				t.Errorf("題名についての Pandoc の警告を出さない: %s", warnings)
			}
			html, _ := os.ReadFile(output)
			if !strings.Contains(string(html), c.want) {
				t.Errorf("%s を含むはず:\n%s", c.want, html)
			}
		})
	}
}

// Pandoc 3.8 からは --syntax-highlighting=none（--no-highlight は非推奨の警告が出る）。
func TestNoHighlightArgByVersion(t *testing.T) {
	cases := []struct {
		out  string
		want string
	}{
		{"pandoc 3.1.3\nFeatures: +server +lua\n", "--no-highlight"},
		{"pandoc 3.7.0.2\n", "--no-highlight"},
		{"pandoc 3.8\n", "--syntax-highlighting=none"},
		{"pandoc.exe 3.8.2\r\n", "--syntax-highlighting=none"},
		{"pandoc 3.10\n", "--syntax-highlighting=none"},
		{"pandoc 4.0\n", "--syntax-highlighting=none"},
		{"pandoc 2.19.2\n", "--no-highlight"},
		{"something else\n", "--no-highlight"}, // 版がわからなければ、どの版でも動くもの
	}
	for _, c := range cases {
		major, minor, ok := parsePandocVersion(c.out)
		if got := noHighlightArgFor(major, minor, ok); got != c.want {
			t.Errorf("%q -> %s（期待 %s）", c.out, got, c.want)
		}
	}
}

func TestNumber(t *testing.T) {
	cases := map[float64]string{10.5: "10.5", 14: "14", 12.6: "12.6", 18.900000000000002: "18.9", 0: "0", 1.0 / 3: "0.333"}
	for in, want := range cases {
		if got := number(in); got != want {
			t.Errorf("number(%v) = %s（期待 %s）", in, got, want)
		}
	}
}

// コードブロックの書式。背景と枠の有無で、reportmdcode 環境の囲み方を変える。
func TestPreambleCode(t *testing.T) {
	cases := []struct {
		name   string
		code   map[string]any
		has    []string
		hasNot []string
	}{
		{"既定は背景と枠", nil,
			[]string{`\fontsize{10.5pt}{15.12pt}`, `\fboxsep=5.25pt\fboxrule=0.4pt`, `\fcolorbox{reportmdcodeborder}{reportmdcodebg}`, `{HTML}{F5F5F5}`,
				// リスト・引用の中では、枠をその字下げの幅に収める
				`\def\FrameCommand##1{\hskip\@totalleftmargin`, `\hskip-\linewidth\hskip-\@totalleftmargin\hskip\columnwidth}`,
				`\MakeFramed{\advance\hsize-\width\@totalleftmargin\z@\linewidth\hsize\@setminipage}`,
				// 折り返しは、コードブロックの環境だけ（文中のコードには付けない）
				`\RecustomVerbatimEnvironment{verbatim}{Verbatim}{breaklines,breakanywhere,`,
				// 文中のコードの背景（語ごとの箱に色の線を敷き、空白は色の線の leaders にして、そこで折り返せるようにする）
				`\DeclareRobustCommand{\reportmdinlinecodestart}`, `\DeclareRobustCommand{\reportmdinlinecodespace}{\egroup`,
				// 色を戻す \special が leaders と空白の間に入らないよう、色は箱の中の {} に入れる
				`\cleaders\hbox to.4pt{{\color{reportmdinlinecodebg}\reportmdinline@rule{.4pt}}}\hskip\reportmdinline@n\reportmdinline@sp plus\reportmdinline@n\fontdimen3\font minus\reportmdinline@n\fontdimen4\font`,
				// 続く空白は1つの leaders にまとめる
				`\reportmdinline@put\reportmdinline@n\z@\else\unskip\fi\advance\reportmdinline@n\@ne`,
				`\DeclareRobustCommand{\reportmdinlinecodeend}`, `{\color{reportmdinlinecodebg}\reportmdinline@rule{`,
				`\let\reportmdinlinecodespace\space`,
				// 文中のコードの背景は、コードブロックの背景を少し濃くした色
				`\definecolor{reportmdinlinecodebg}{HTML}{E6E6E6}`,
				`\pdfstringdefDisableCommands{\let\reportmdinlinecodestart\relax`},
			[]string{`\fvset`}},
		{"背景だけ", map[string]any{"border": false, "background": "#ffeeee"},
			[]string{`\fboxrule=\z@`, `\colorbox{reportmdcodebg}`, `{HTML}{FFEEEE}`, `\definecolor{reportmdinlinecodebg}{HTML}{F0E0E0}`},
			[]string{"reportmdcodeborder"}},
		{"太さ 0 の枠は付けない", map[string]any{"border": "0pt"},
			[]string{`\fboxrule=\z@`, `\colorbox{reportmdcodebg}`},
			[]string{"reportmdcodeborder"}},
		// 背景がなければ、filter.lua は文中のコードを囲まないので、命令も定義しない
		{"枠だけ", map[string]any{"background": false, "border": "1pt"},
			[]string{`\fboxrule=1pt`, `\fbox{\normalcolor #1}`},
			[]string{"reportmdcodebg", "reportmdinlinecode"}},
		{"背景も枠もなし", map[string]any{"background": false, "border": false},
			[]string{`\newenvironment{reportmdcode}{\par\vskip\medskipamount\reportmdcodestyle}`},
			[]string{"MakeFramed", "reportmdcodebg", "reportmdcodeborder", "reportmdinlinecode"}},
		{"文字サイズと行間", map[string]any{"font_size": "9pt", "line_spacing": 1.0},
			[]string{`\fontsize{9pt}{10.8pt}`, `\fboxsep=4.5pt`},
			nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			user := map[string]any{}
			if c.code != nil {
				user["code"] = c.code
			}
			cfg, err := config.New(user, "")
			if err != nil {
				t.Fatal(err)
			}
			got := Preamble(cfg)
			for _, want := range c.has {
				if !strings.Contains(got, want) {
					t.Errorf("%s がない:\n%s", want, got)
				}
			}
			for _, unwanted := range c.hasNot {
				if strings.Contains(got, unwanted) {
					t.Errorf("%s はないはず", unwanted)
				}
			}
		})
	}
}

// 見出しの下の線。線を引く見出しの書式の最後に \reportmdheadingrule{文字との間}{太さ} を置く。
func TestPreambleHeadingRules(t *testing.T) {
	if strings.Contains(Preamble(config.Default()), "reportmdheadingrule") {
		t.Errorf("既定では見出しの下に線を引かない")
	}
	cfg, err := config.New(map[string]any{"heading": map[string]any{"rules": []any{"0.8pt", "0.2mm", false}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	got := Preamble(cfg)
	for _, want := range []string{
		`\newcommand{\reportmdheadingrule}[3]{#3\nobreak\vskip#1\hrule height#2\relax\prevdepth\z@}`,
		`{\reportmdheading{14pt}{16.8pt}\reportmdheadingrule{2.8pt}{0.8pt}}}`,   // 文字との間は文字サイズの 0.2 倍
		`{\reportmdheading{12pt}{14.4pt}\reportmdheadingrule{2.4pt}{0.567pt}}}`, // 0.2mm
		`{\reportmdheading{10.5pt}{12.6pt}}}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s がない:\n%s", want, got)
		}
	}
}

// PDF からコピーした文字が書いたとおりになるよう、別の文字と字形を共有する文字に、元の文字（ActualText）を付ける（issue #25）。
// 文書全体で有効にすると、英単語ごとの ActualText になって範囲選択の色がずれるので、その文字だけにする（issue #37）。
func TestPreambleActualText(t *testing.T) {
	for _, name := range goldenCases {
		t.Run(name, func(t *testing.T) {
			got := Preamble(loadCase(t, name))
			if strings.Contains(got, `\XeTeXgenerateactualtext=1`) {
				t.Errorf("文書全体で ActualText を有効にしない:\n%s", got)
			}
			for _, want := range []string{`\reportmd@actualtext{\hbox{}}{\-}`, `\reportmd@actualtext{\kern\z@}{\|}`} {
				if !strings.Contains(got, want) {
					t.Errorf("%s がない:\n%s", want, got)
				}
			}
		})
	}
}

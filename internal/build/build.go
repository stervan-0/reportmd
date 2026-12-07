// Package build は、入力ファイルを読み、前処理 → Pandoc（filter.lua）→ XeLaTeX の順に実行して
// PDF（または LaTeX・HTML・Word・PowerPoint の文書）を作る。
package build

import (
	"bytes"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"reportmd/internal/config"
	"reportmd/internal/preprocess"
)

//go:embed filter.lua
var filterLua []byte

// cslName は、文献のスタイル（内蔵の reportmd.csl、または設定の bibliography.style）を書き出す
// 作業用ファイルの名前。作業ディレクトリを Pandoc のデータディレクトリ（--data-dir）にして、
// その csl/ に置き、--csl には名前だけを渡す。--csl の値は、Pandoc がファイル名ではなく文字列
// として扱うので、UTF-8 でないロケールでは、日本語を含むパス（Windows のユーザー名の一時
// フォルダなど）を開けないため。Pandoc は、文書のある場所に同じ名前のファイルがあると、
// そちらを先に使うので、ありそうにない名前にする。
const cslName = "reportmd-internal-style.csl"

// dataDirKey は、WorkFiles が返すパスのうち、作業ディレクトリ（Pandoc のデータディレクトリ）。
const dataDirKey = "data-dir"

//go:embed reportmd.csl
var defaultCSL []byte

// Error は PDF 生成の途中で起きたエラー（外部ツールがない、PDF 生成に失敗した、など）。
// File にはエラーの原因のファイル（フォントなら設定ファイル）が入る。
// 空なら、入力ファイルの問題として表示する。
type Error struct {
	File    string
	Line    int // 入力ファイルの行番号（推定。わからなければ 0）
	Message string
	Err     error // 原因（errors.Is で ErrOutputInUse などを調べるため。なければ nil）
}

func (e *Error) Error() string { return e.Message }

func (e *Error) Unwrap() error { return e.Err }

// ErrOutputInUse は、出力先をほかのアプリ（PDF ビューアーなど）が開いていて置き換えられないことを表す。
var ErrOutputInUse = errors.New("出力先をほかのアプリが開いている")

// OutputInUseMessage は、ErrOutputInUse のときのメッセージ。
// watch なら、閉じたあとは入力を保存し直せばよい（出力先は監視していないので、閉じただけでは生成し直さない）。
func OutputInUseMessage(output string, watching bool) string {
	retry := "閉じてからもう一度実行してください"
	if watching {
		retry = "閉じてから入力ファイルをもう一度保存してください"
	}
	return fmt.Sprintf("%s を上書きできません。PDF をほかのアプリ（PDF ビューアーなど）で開いている場合は、%s", filepath.Base(output), retry)
}

// Format は出力形式。
type Format string

const (
	PDF   Format = "pdf"
	LaTeX Format = "latex"
	HTML  Format = "html"
	Docx  Format = "docx"
	Pptx  Format = "pptx"
)

// SettingName は、形式ごとの設定ファイル（setting.<形式>.json）の形式の名前。
// LaTeX のソースは PDF の元なので、PDF の設定を使う。
func (f Format) SettingName() string {
	if f == LaTeX {
		return string(PDF)
	}
	return string(f)
}

// FormatFromPath は、出力ファイルの拡張子から形式を決める。
func FormatFromPath(path string) (Format, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".pdf":
		return PDF, true
	case ".tex":
		return LaTeX, true
	case ".html", ".htm":
		return HTML, true
	case ".docx":
		return Docx, true
	case ".pptx":
		return Pptx, true
	}
	return "", false
}

// Options は1回の生成の指定。
type Options struct {
	Input    string // 入力ファイル（指定されたとおりのパス。警告の表示に使う）
	Output   string // 出力ファイル
	Format   Format // 空なら PDF
	Config   *config.Config
	KeepTemp bool
	// WorkDir は作業ディレクトリ。指定すると、そのまま残し、次の生成で LaTeX の補助ファイル
	// （.aux など）を使い回す。しおり・相互参照が前回と同じなら、XeLaTeX が1回で済む（watch 用）。
	// 空なら、一時ディレクトリを作り、終わったら消す。
	WorkDir string
	// Source は、入力ファイルの代わりに使う文書の内容（エディタの保存されていない内容など）。
	// nil なら入力ファイルを読む。画像などの相対パスと、エラーの表示には Input を使う。
	Source []byte
}

// Result は生成の結果。
type Result struct {
	Output   string
	Warnings []preprocess.Warning
	// ToolOutput は Pandoc の標準エラー出力（filter.lua の警告を含む）。
	ToolOutput string
	// TempDir は、--keep-temp で残した一時ディレクトリ。
	TempDir string
	// LaTeXRuns は、XeLaTeX を実行した回数（PDF のとき）。
	LaTeXRuns int
}

// pandocReader は、生 HTML・生 TeX を解釈しない Markdown（仕様 5.1）。
// 段落の途中の改行は、前後がどちらも日本語の文字なら詰める（仕様 5.3。HTML・Word などで空白にしない）。
const pandocReader = "markdown-raw_html-raw_tex+east_asian_line_breaks"

// pandocErrorLines は、失敗時に表示する Pandoc の出力の行数。
const pandocErrorLines = 25

// Run は文書を生成する。
func Run(opts Options) (*Result, error) {
	if opts.Format == "" {
		opts.Format = PDF
	}
	source := opts.Source
	if source == nil {
		var err error
		if source, err = os.ReadFile(opts.Input); err != nil {
			return nil, &Error{File: opts.Input, Message: "入力ファイルを読み込めません"}
		}
	}
	// 構文のエラーは外部ツールがなくても見つけられるので、先に前処理を行う
	pre, err := preprocess.Run(string(source))
	if err != nil {
		return nil, err
	}

	if err := CheckTools(opts.Format == PDF); err != nil {
		return nil, err
	}
	outDir := filepath.Dir(opts.Output)
	if st, err := os.Stat(outDir); err != nil || !st.IsDir() {
		return nil, &Error{Message: "出力先のディレクトリがありません: " + outDir}
	}
	if opts.Format == PDF {
		if err := CheckFonts(opts.Config); err != nil {
			return nil, err
		}
	}

	result := &Result{Output: opts.Output, Warnings: pre.Warnings}
	dir := opts.WorkDir
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, &Error{Message: fmt.Sprintf("作業ディレクトリを作れません（%v）", err)}
		}
		if opts.KeepTemp {
			result.TempDir = dir
		}
	} else {
		dir, err = os.MkdirTemp("", "reportmd-")
		if err != nil {
			return nil, &Error{Message: fmt.Sprintf("一時ディレクトリを作れません（%v）", err)}
		}
		if opts.KeepTemp {
			result.TempDir = dir
		} else {
			defer os.RemoveAll(dir)
		}
	}

	output, err := filepath.Abs(opts.Output)
	if err != nil {
		return nil, err
	}
	if opts.Format != PDF {
		result.ToolOutput, err = runPandoc(dir, pre.Text, output, opts.Format, opts, string(source))
		return result, err
	}

	// PDF は、Pandoc で LaTeX にしてから、XeLaTeX を必要な回数だけ実行する（Pandoc に PDF まで任せると、
	// 毎回2回実行するため）。作業ディレクトリを使い回す場合は、前回の補助ファイルで1回で済むことが多い
	tex := filepath.Join(dir, texName+".tex")
	result.ToolOutput, err = runPandoc(dir, pre.Text, tex, LaTeX, opts, string(source))
	if err != nil {
		return result, err
	}
	result.LaTeXRuns, err = runLaTeX(dir, opts.Input, output, string(source), opts.WorkDir != "")
	return result, err
}

// CheckTools は、Pandoc（PDF なら XeLaTeX も）が使えるか確認する。
func CheckTools(needLaTeX bool) error {
	tools := [][2]string{{"pandoc", "Pandoc"}}
	if needLaTeX {
		tools = append(tools, [2]string{"xelatex", "XeLaTeX"})
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool[0]); err != nil {
			return &Error{Message: fmt.Sprintf("%s（%s）が見つかりません。インストールされているか確認してください", tool[1], tool[0])}
		}
	}
	return nil
}

// FontSettings は、フォントを指定する設定の項目名と値。
func FontSettings(cfg *config.Config) [][2]string {
	return [][2]string{
		{"font.main", cfg.Font.Main},
		{"font.mono", cfg.Font.Mono},
		{"heading.font", cfg.Heading.Font},
	}
}

// CheckFonts は、設定されたフォントがインストールされているか確認する。
// fc-list が使えない環境では、確認を飛ばす（XeLaTeX がエラーを出す）。
func CheckFonts(cfg *config.Config) error {
	families, ok := InstalledFonts()
	if !ok {
		return nil
	}
	for _, item := range FontSettings(cfg) {
		if families[strings.ToLower(item[1])] {
			continue
		}
		return &Error{
			File: cfg.SourceOf(item[0]),
			Message: fmt.Sprintf("フォント「%s」が見つかりません（設定: %s）。`reportmd fonts` で使えるフォント名を確認してください",
				item[1], item[0]),
		}
	}
	return nil
}

// InstalledFonts は、fc-list で調べたフォントのファミリー名（小文字）の集合を返す。
func InstalledFonts() (map[string]bool, bool) {
	out, err := exec.Command("fc-list", ":", "family").Output()
	if err != nil {
		return nil, false
	}
	families := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		for _, name := range strings.Split(line, ",") {
			if name = strings.TrimSpace(name); name != "" {
				families[strings.ToLower(name)] = true
			}
		}
	}
	return families, true
}

// Metadata は、Pandoc に渡す文書のメタデータ。title と author は、空の項目を渡さない
// （本文中の YAML フロントマターの値が、これより優先される）。
// reportmd は、filter.lua が図表のキャプションなどの組版に使う設定。
func Metadata(cfg *config.Config, source string) map[string]any {
	meta := map[string]any{}
	if strings.TrimSpace(cfg.Document.Title) != "" {
		meta["title"] = cfg.Document.Title
	}
	if strings.TrimSpace(cfg.Document.Author) != "" {
		meta["author"] = cfg.Document.Author
	}
	size := codeSize(cfg)
	meta["reportmd"] = map[string]any{
		"figure_label":    cfg.Caption.FigureLabel,
		"table_label":     cfg.Caption.TableLabel,
		"figure_position": cfg.Caption.FigurePosition,
		"table_position":  cfg.Caption.TablePosition,
		"source":          source, // filter.lua の警告に表示するファイル名
		// 表の組み方（tabular の形）に関わる設定。線の太さなどはプリアンブルで決める
		"table_width":        cfg.Table.Width,
		"table_header_align": cfg.Table.Header.Align,
		"equation_numbering": cfg.Equation.Numbering,
		"equation_label":     cfg.Equation.Label,
		// コードブロック。HTML の書式は filter.lua が決める（PDF はプリアンブル、Word は雛形）
		"code_font_size":    number(size),
		"code_line_height":  number(size * baselineRatio * cfg.Code.LineSpacing),
		"code_background":   cfg.CodeBackground(),
		"code_border":       cfg.CodeBorder(),
		"code_border_color": codeBorderColor,
		"code_padding":      number(size * codePadding),
		// 文中のコードの背景（code.background を少し濃くした色。空なら付けない）
		"code_inline_background": cfg.CodeInlineBackground(),
		"bibliography_title":     cfg.Bibliography.Title,
	}
	return meta
}

// FilterData は、filter.lua に JSON で渡すもの（表紙のレイアウトと、Word なら Word の寸法）を、
// メタデータの reportmd に加える。JSON は16進数の文字列にして入れる。
//   - 文字列のままメタデータに入れると、Pandoc が Markdown として読んでしまう。
//   - 別のファイルに書いて渡すと、filter.lua（Lua の io.open）が、日本語を含むパスを開けないことがある
//     （Windows や、UTF-8 でないロケール）。メタデータのファイルは Pandoc 本体が読むので、この問題がない。
func FilterData(meta map[string]any, cfg *config.Config, format Format) error {
	settings := meta["reportmd"].(map[string]any)
	cover, err := CoverJSON(cfg)
	if err != nil {
		return err
	}
	settings["cover_json"] = hex.EncodeToString(cover)
	if format == Docx {
		sizes, err := DocxJSON(cfg)
		if err != nil {
			return err
		}
		settings["docx_json"] = hex.EncodeToString(sizes)
	}
	return nil
}

// WorkFiles は、Pandoc に渡す作業用ファイルを dir に書き出し、そのパスを返す。
func WorkFiles(dir, markdown string, cfg *config.Config, source string, format Format) (map[string]string, error) {
	metadata := Metadata(cfg, source)
	if err := FilterData(metadata, cfg, format); err != nil {
		return nil, err
	}
	if format == HTML {
		// HTML のページの題名。コマンドライン（--metadata）で渡すと、UTF-8 でないロケール
		// （LANG が空など）では、Pandoc が日本語の引数を読めず、題名が文字化けする。
		// メタデータのファイルは Pandoc が UTF-8 で読むので、filter.lua に16進数の文字列で渡す
		// （文字列のままでは Markdown として読まれる）。
		metadata["reportmd"].(map[string]any)["page_title"] = hex.EncodeToString([]byte(PageTitle(cfg, source)))
	}
	meta, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{
		"body.md":      []byte(markdown),
		"meta.json":    meta,
		"preamble.tex": []byte(Preamble(cfg)),
		"filter.lua":   filterLua,
	}
	paths := map[string]string{}
	for name, data := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return nil, &Error{Message: fmt.Sprintf("一時ファイルを書き込めません（%v）", err)}
		}
		paths[name] = path
	}
	csl := defaultCSL
	if style := cfg.StylePath(); style != "" {
		if csl, err = os.ReadFile(style); err != nil {
			return nil, &Error{File: cfg.SourceOf("bibliography.style"),
				Message: "文献のスタイルのファイルが見つかりません（設定: bibliography.style）: " + style}
		}
	}
	cslDir := filepath.Join(dir, "csl")
	if err := os.MkdirAll(cslDir, 0o755); err != nil {
		return nil, &Error{Message: fmt.Sprintf("一時ファイルを書き込めません（%v）", err)}
	}
	if err := os.WriteFile(filepath.Join(cslDir, cslName), csl, 0o644); err != nil {
		return nil, &Error{Message: fmt.Sprintf("一時ファイルを書き込めません（%v）", err)}
	}
	paths[dataDirKey] = dir
	return paths, nil
}

// PageTitle は、HTML のページの題名（<title>）。設定の document.title、なければ入力ファイル名
// （拡張子を除く）。
func PageTitle(cfg *config.Config, input string) string {
	if title := cfg.Document.Title; strings.TrimSpace(title) != "" {
		return title
	}
	base := filepath.Base(input)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// PandocArgs は、Pandoc の引数を作る。
// noHighlight は、コードブロックに構文の色を付けないとき（code.highlight が false）に渡す引数
// （NoHighlightArg）。空なら色を付ける。
func PandocArgs(paths map[string]string, output string, format Format, noHighlight string) []string {
	args := []string{
		paths["body.md"],
		"-f", pandocReader,
		"--lua-filter=" + paths["filter.lua"],
		"--metadata-file=" + paths["meta.json"],
		"--number-sections", // 見出しの番号（標準の見出しは filter.lua で番号なしにする）
		// 文献の引用（filter.lua が残した、文献のキーの @キー）を [1] にし、文献の一覧を作る。
		// filter.lua のあとに実行する（引数の順に実行される）
		"--citeproc",
		"--data-dir=" + paths[dataDirKey],
		"--csl=" + cslName,
	}
	if format != Pptx {
		// 本文の [1] から、文献の一覧のその文献へ移動できるようにする（PowerPoint はリンクにできない）
		args = append(args, "--metadata=link-citations:true")
	}
	if noHighlight != "" {
		// 言語名（クラス）は残したまま、色だけを付けない（numberLines などのクラスも残る）
		args = append(args, noHighlight)
	}
	switch format {
	case LaTeX: // PDF も、いったん LaTeX にしてから XeLaTeX にかける（latex.go）
		args = append(args,
			"-t", "latex", "-s",
			"--include-in-header="+paths["preamble.tex"],
			"-V", "indent=true") // Pandoc 標準の段落間隔・字下げなしの設定を無効にする
	case HTML:
		// ページの題名（pagetitle）は、filter.lua が設定の page_title から入れる（WorkFiles）
		args = append(args, "-t", "html5", "-s", "--mathml")
	case Docx:
		// 設定を反映した雛形（docx.go）のスタイルを使う
		args = append(args, "-t", "docx", "--reference-doc="+paths[referenceDocxName])
	case Pptx:
		// 見出しごとに1枚のスライドにする（filter.lua が見出しをすべて最上位にする）。
		// 題名と本文の書式は、設定を反映した雛形（pptx.go）を使う
		args = append(args, "-t", "pptx", "--slide-level=1", "--reference-doc="+paths[referencePptxName])
	}
	return append(args, "-o", output)
}

// NoHighlightArg は、構文の色を付けないための Pandoc の引数を、入っている Pandoc の版に合わせて返す。
// Pandoc 3.8 で --syntax-highlighting=none ができ、それまでの --no-highlight は、動くものの
// 非推奨の警告を出すようになった（Pandoc の警告は、そのまま利用者に表示される）。
// 版がわからなければ、どの版でも動く --no-highlight にする。
func NoHighlightArg() string {
	pandocVersionOnce.Do(func() {
		if out, err := exec.Command("pandoc", "--version").Output(); err == nil {
			pandocMajor, pandocMinor, pandocVersionKnown = parsePandocVersion(string(out))
		}
	})
	return noHighlightArgFor(pandocMajor, pandocMinor, pandocVersionKnown)
}

var (
	pandocVersionOnce        sync.Once
	pandocMajor, pandocMinor int
	pandocVersionKnown       bool
	pandocVersionPattern     = regexp.MustCompile(`^pandoc(?:\.exe)?\s+(\d+)\.(\d+)`)
)

// parsePandocVersion は、pandoc --version の出力の最初の行（"pandoc 3.1.3"）から版を読む。
func parsePandocVersion(out string) (major, minor int, ok bool) {
	m := pandocVersionPattern.FindStringSubmatch(strings.TrimSpace(out))
	if m == nil {
		return 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	return major, minor, true
}

func noHighlightArgFor(major, minor int, known bool) string {
	if known && (major > 3 || major == 3 && minor >= 8) {
		return "--syntax-highlighting=none"
	}
	return "--no-highlight"
}

// source は元の .rmd の内容（LaTeX のエラーの位置を推定するために使う）。
func runPandoc(dir, markdown, output string, format Format, opts Options, source string) (string, error) {
	paths, err := WorkFiles(dir, markdown, opts.Config, opts.Input, format)
	if err != nil {
		return "", err
	}
	switch format {
	case Docx:
		if err := writeDocxFiles(dir, opts.Config, paths); err != nil {
			return "", err
		}
	case Pptx:
		if err := writePptxFiles(dir, opts.Config, paths); err != nil {
			return "", err
		}
	}
	noHighlight := ""
	if !opts.Config.Code.Highlight {
		noHighlight = NoHighlightArg()
	}
	cmd := exec.Command("pandoc", PandocArgs(paths, output, format, noHighlight)...)
	// 画像などの相対パスは、入力ファイルのある場所を基準にする
	cmd.Dir = filepath.Dir(opts.Input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	text := strings.TrimSpace(stderr.String())
	if err == nil && format == Docx {
		if err := fixDocx(output, opts.Config); err != nil {
			return "", &Error{Message: fmt.Sprintf("Word の文書を書き換えられません（%v）", err)}
		}
	}
	if err == nil && format == Pptx {
		if err := fixPptx(output, opts.Config); err != nil {
			return "", &Error{Message: fmt.Sprintf("PowerPoint のスライドを書き換えられません（%v）", err)}
		}
	}
	if err == nil {
		return text, nil
	}

	var exitErr *exec.ExitError
	code := -1
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	}
	return "", toolError("pandoc", code, text, source)
}

// toolError は、Pandoc・XeLaTeX が失敗したときのエラーを作る。
// LaTeX のよくあるエラーには説明を付け、エラーの箇所の文字から入力ファイルの行番号を推定する。
func toolError(tool string, code int, text, source string) error {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimRight(line, " \t\r"); line != "" {
			lines = append(lines, "  "+line)
		}
	}
	if len(lines) > pandocErrorLines {
		lines = lines[len(lines)-pandocErrorLines:]
	}
	message := fmt.Sprintf("文書の生成に失敗しました（%s の終了コード: %d）", tool, code)
	hint, line := explainLaTeXError(text, strings.ReplaceAll(source, "\r\n", "\n"))
	if hint != "" {
		message += "\n  原因の候補: " + hint
	}
	if line > 0 {
		message += "\n  （行番号は、エラーの箇所の文字から推定したものです）"
	}
	return &Error{Line: line, Message: message + "\n" + strings.Join(lines, "\n")}
}

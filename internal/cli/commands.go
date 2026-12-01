package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"reportmd/internal/build"
	"reportmd/internal/config"
)

// --- watch ----------------------------------------------------------------

// watchInterval は、変更を確かめる間隔（短いほど、保存してから生成を始めるまでが速い）。
const watchInterval = 200 * time.Millisecond

// watchLoop は、生成したあと、入力ファイルのあるディレクトリ（画像や設定ファイルを含む）の
// 変更を監視し、変更があるたびに生成し直す。エラーがあっても監視は続ける。
// live（--stdin）があれば、文書の内容はファイルの代わりに live のものを使い、その内容が変わったときに
// 生成し直す（保存して、ファイルが受け取った内容と同じになっただけなら、生成し直さない）。
func (c *CLI) watchLoop(input, output string, configPaths []string, live *liveSource, run func() int) int {
	ignore := map[string]bool{}
	if abs, err := filepath.Abs(output); err == nil {
		ignore[abs] = true
	}
	state := func() string { return snapshot(input, configPaths, ignore) }
	if live != nil {
		if abs, err := filepath.Abs(input); err == nil {
			ignore[abs] = true
		}
		state = func() string { return snapshot(input, configPaths, ignore) + live.state(input) }
		live.waitFirst()
	}

	last := state()
	run()
	fmt.Fprintln(c.Stderr, "変更を監視しています（Ctrl+C で終了）")
	ticker := time.NewTicker(watchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.watchStop:
			return 0
		case <-ticker.C:
		}
		current := state()
		if current == last {
			continue
		}
		last = current
		fmt.Fprintf(c.Stderr, "\n[%s] 変更を検出しました。生成し直します\n", time.Now().Format("15:04:05"))
		run()
	}
}

// watchMaxFiles は、監視するファイル数の上限（大きなディレクトリで重くならないように）。
const watchMaxFiles = 5000

// snapshot は、監視対象のファイルの更新時刻と大きさをまとめた文字列を返す。
func snapshot(input string, configPaths []string, ignore map[string]bool) string {
	var b strings.Builder
	add := func(path string, info fs.FileInfo) {
		fmt.Fprintf(&b, "%s|%d|%d\n", path, info.ModTime().UnixNano(), info.Size())
	}
	for _, path := range configPaths {
		if info, err := os.Stat(path); err == nil {
			add(path, info)
		}
	}

	count := 0
	root := filepath.Dir(input)
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") || count >= watchMaxFiles {
			return nil
		}
		if abs, err := filepath.Abs(path); err == nil && ignore[abs] {
			return nil
		}
		if info, err := d.Info(); err == nil {
			count++
			add(path, info)
		}
		return nil
	})
	return b.String()
}

// --- init -----------------------------------------------------------------

const initReport = `---
title: レポートのタイトル
author: 氏名
cover:
  副題: 副題
  科目: 科目名
  担当教員: 担当教員名
  提出日: 2026年10月15日
  学籍番号: 0000000
bibliography: references.bib
---

#1 目的

本文を書きます。段落の間は空行で区切ります。

  行頭に半角スペースを2個置くと、その段落は1字下がります。

#1 方法

#2 実験装置

実験の構成を @setup に示します。

![t:実験装置の一覧]{#setup}
| 装置 | 型番 |
| :--- | :--- |
| 電源 | ABC-123 |
| オシロスコープ | XYZ-9 |

#2 原理

独立した数式には、右端に番号が自動で付きます。

$$
F = m a
$$ {#newton}

@newton より、加速度は力に比例します。

#1 結果

図は ` + "`![f:タイトル](images/a.png){#名前}`" + ` のように、行頭に1行で書きます。

#1 考察

文献は、references.bib に書いたキーで [@sample] のように引用します。
引用した文献は、最後の「参考文献」に番号順に並びます。

#1 結論

# 参考文献
`

const initReferences = `% 参考文献のデータ（BibTeX の形式）。
% 本文で [@キー] と書くと [1] になり、引用した文献だけが、文書の最後の「参考文献」に並びます。
% Google Scholar や CiNii Research の「BibTeX」で表示した文献を、そのまま貼り付けられます。

@book{sample,
  author    = {姓, 名},
  title     = {書名},
  publisher = {出版社},
  year      = {2026}
}
`

// init は、新しいレポートの雛形を作る。既にあるファイルは、--force がなければ上書きしない。
func (c *CLI) init(args []string) int {
	opts, err := parseOptions(args, "force")
	if err != nil {
		return c.fail("error: " + err.Error())
	}
	if opts.help {
		fmt.Fprint(c.Stdout, usage)
		return 0
	}
	if len(opts.args) > 1 {
		return c.fail("error: 作成先のディレクトリは1つだけ指定してください")
	}
	dir := "."
	if len(opts.args) == 1 {
		dir = opts.args[0]
	}
	if code := c.writeTemplate(dir, opts.force, false); code != 0 {
		return code
	}
	next := "reportmd"
	if dir != "." {
		next = "cd " + dir + " && reportmd"
	}
	fmt.Fprintf(c.Stdout, "\n次のコマンドで、書きながら PDF を確認できます:\n  %s\n", next)
	return 0
}

// writeTemplate は、雛形（report.reportmd・setting.json・references.bib・images/）を dir に書き出す。
// 既にあるファイルは、force なら上書きし、keepExisting ならそのまま残す。
// どちらでもなければエラーにする（何も書かない）。
func (c *CLI) writeTemplate(dir string, force, keepExisting bool) int {
	if err := os.MkdirAll(filepath.Join(dir, "images"), 0o755); err != nil {
		return c.fail(diagnostic(dir, 0, "error", fmt.Sprintf("ディレクトリを作れません（%v）", err)))
	}

	files := []struct {
		name string
		data []byte
	}{
		{"report.reportmd", []byte(initReport)},
		{config.SettingFileName, config.DefaultJSON()},
		{"references.bib", []byte(initReferences)},
	}
	var writes []string
	for _, f := range files {
		path := filepath.Join(dir, f.name)
		if _, err := os.Stat(path); err == nil && !force {
			if keepExisting {
				continue
			}
			return c.fail(diagnostic(path, 0, "error", "ファイルが既にあります（上書きするには --force を付けてください）"))
		}
		writes = append(writes, f.name)
	}
	for _, f := range files {
		if !hasString(writes, f.name) {
			continue
		}
		path := filepath.Join(dir, f.name)
		if err := os.WriteFile(path, f.data, 0o644); err != nil {
			return c.fail(diagnostic(path, 0, "error", fmt.Sprintf("ファイルを書き込めません（%v）", err)))
		}
		fmt.Fprintf(c.Stdout, "%s を作成しました\n", path)
	}
	return 0
}

func hasString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// --- fonts ----------------------------------------------------------------

// fonts は、設定に書けるフォント名を表示する。既定は日本語に対応したフォントだけ。
func (c *CLI) fonts(args []string) int {
	opts, err := parseOptions(args, "all")
	if err != nil {
		return c.fail("error: " + err.Error())
	}
	if opts.help {
		fmt.Fprint(c.Stdout, usage)
		return 0
	}
	pattern := ":lang=ja"
	if opts.all {
		pattern = ":"
	}
	out, err := exec.Command("fc-list", pattern, "family").Output()
	if err != nil {
		return c.fail("error: fc-list が使えないため、フォントを調べられません（fontconfig をインストールしてください）")
	}

	seen := map[string]bool{}
	var names []string
	for _, line := range strings.Split(string(out), "\n") {
		for _, name := range strings.Split(line, ",") {
			name = strings.TrimSpace(name)
			if name != "" && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintln(c.Stdout, name)
	}
	if len(names) == 0 {
		fmt.Fprintln(c.Stderr, "フォントが見つかりませんでした")
	}
	return 0
}

// --- doctor ---------------------------------------------------------------

// latexPackages は、PDF の生成に使う LaTeX のパッケージ。
var latexPackages = []string{"xeCJK.sty", "geometry.sty", "indentfirst.sty", "tabularx.sty", "array.sty", "calc.sty", "fontspec.sty",
	"xcolor.sty", "fvextra.sty", "framed.sty"}

// doctor は、PDF の生成に必要なものが揃っているかを調べて表示する。
// --fix なら、足りないものを OS のパッケージマネージャで入れる（実行する前に確認する。--yes で確認しない）。
func (c *CLI) doctor(args []string) int {
	opts, err := parseOptions(args, "config", "fix", "yes")
	if err != nil {
		return c.fail("error: " + err.Error())
	}
	if opts.help {
		fmt.Fprint(c.Stdout, usage)
		return 0
	}
	if opts.yes && !opts.fix {
		return c.fail("error: --yes は --fix と一緒に使ってください")
	}

	fmt.Fprintf(c.Stdout, "reportmd %s\n\n", Version)
	missing, ok := c.diagnose(opts.config)
	fmt.Fprintln(c.Stdout)
	if ok {
		fmt.Fprintln(c.Stdout, "PDF を生成する準備ができています")
		return 0
	}
	plan := planInstall(detectPlatform(), missing)
	if !opts.fix {
		fmt.Fprintln(c.Stdout, "足りないものがあります。上の NG の項目を確認してください")
		if len(plan.steps) > 0 {
			fmt.Fprintln(c.Stdout, "reportmd doctor --fix で、足りないものをまとめて入れられます")
		} else if len(plan.manual) > 0 {
			fmt.Fprintln(c.Stdout, "入れ方は reportmd doctor --fix で表示できます")
		}
		return 1
	}
	if code := c.fix(plan, opts.yes); code != 0 {
		return code
	}

	// 入れたあとで、もう一度調べる
	addTeXToPath()
	fmt.Fprint(c.Stdout, "\nもう一度調べます\n\n")
	if _, ok := c.diagnose(opts.config); !ok {
		fmt.Fprintln(c.Stdout)
		fmt.Fprintln(c.Stdout, "まだ足りないものがあります。上の NG の項目を確認してください（端末を開き直すと見つかることがあります）")
		return 1
	}
	fmt.Fprintln(c.Stdout)
	fmt.Fprintln(c.Stdout, "PDF を生成する準備ができました")
	return 0
}

// diagnose は、必要なものを1つずつ調べて表示し、足りないものと、すべて揃っているかを返す。
func (c *CLI) diagnose(configPath string) (missingItems, bool) {
	var missing missingItems
	ok := true
	report := func(good bool, label, detail string) {
		mark := "OK"
		if !good {
			mark = "NG"
			ok = false
		}
		fmt.Fprintf(c.Stdout, "[%s] %s", mark, label)
		if detail != "" {
			fmt.Fprintf(c.Stdout, "  %s", detail)
		}
		fmt.Fprintln(c.Stdout)
	}

	for _, tool := range []struct{ command, label, hint string }{
		{"pandoc", "Pandoc", "https://pandoc.org/installing.html からインストールしてください"},
		{"xelatex", "XeLaTeX", "TeX Live（texlive-xetex・texlive-lang-japanese）をインストールしてください"},
		{"fc-list", "fontconfig（フォントの確認に使う）", "fontconfig をインストールしてください"},
	} {
		if _, err := exec.LookPath(tool.command); err != nil {
			report(false, tool.label, tool.hint)
			missing.tools = append(missing.tools, tool.command)
			continue
		}
		report(true, tool.label, toolVersion(tool.command))
	}

	if _, err := exec.LookPath("kpsewhich"); err == nil {
		for _, pkg := range latexPackages {
			out, err := exec.Command("kpsewhich", pkg).Output()
			found := err == nil && strings.TrimSpace(string(out)) != ""
			hint := ""
			if !found {
				hint = "TeX Live のパッケージが足りません（tlmgr install " + strings.TrimSuffix(pkg, ".sty") + " など）"
				missing.packages = append(missing.packages, pkg)
			}
			report(found, "LaTeX パッケージ "+pkg, hint)
		}
	}

	cfg, err := config.Load(configPath, "", build.PDF.SettingName())
	if err != nil {
		var e *config.Error
		if errors.As(err, &e) {
			report(false, "設定ファイル", diagnostic(e.File, e.Line, "error", e.Message))
		} else {
			report(false, "設定ファイル", err.Error())
		}
		missing.config = true
	} else if families, found := build.InstalledFonts(); found {
		for _, item := range build.FontSettings(cfg) {
			good := families[strings.ToLower(item[1])]
			hint := ""
			if !good {
				hint = "見つかりません。`reportmd fonts` で使えるフォント名を確認してください"
				missing.addFont(item[1])
			}
			report(good, fmt.Sprintf("フォント %s（%s）", item[1], item[0]), hint)
		}
	} else {
		// fontconfig がなくてフォントを調べられないときは、設定のフォントも入れる候補にする
		// （既に入っていれば、パッケージマネージャは何もしない）
		missing.fontsUnchecked = true
		for _, item := range build.FontSettings(cfg) {
			missing.addFont(item[1])
		}
	}
	return missing, ok
}

// toolVersion は、コマンドの --version の1行目を返す。
func toolVersion(command string) string {
	out, err := exec.Command(command, "--version").Output()
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return first
}

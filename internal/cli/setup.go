package cli

// doctor --fix：足りないものを、OS のパッケージマネージャで入れる。
// 自動で入れるのは、Debian・Ubuntu（WSL を含む）の apt と、macOS の Homebrew。
// apt 以外で入れた TeX Live（MacTeX など）に足りない LaTeX パッケージは tlmgr で入れる。
// それ以外の OS（Windows など）では、入れ方を表示するだけにする。

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// missingItems は、doctor が見つけた足りないもの。
type missingItems struct {
	tools    []string // コマンド名（pandoc・xelatex・fc-list）
	packages []string // LaTeX パッケージのファイル名（xeCJK.sty など）
	fonts    []string // 設定のフォント名
	// fontsUnchecked は、fontconfig がなくてフォントを調べられなかったか（fonts は「入っていないかもしれない」もの）。
	fontsUnchecked bool
	// config は、設定ファイルに誤りがあるか（インストールでは直せない）。
	config bool
}

func (m *missingItems) addFont(name string) {
	for _, f := range m.fonts {
		if f == name {
			return
		}
	}
	m.fonts = append(m.fonts, name)
}

func (m missingItems) has(tool string) bool {
	for _, t := range m.tools {
		if t == tool {
			return true
		}
	}
	return false
}

// platform は、インストールに使える仕組み。
type platform struct {
	goos string
	apt  bool // apt-get がある（Debian・Ubuntu）
	brew bool // Homebrew がある（macOS）
	root bool // 管理者として動いている
	sudo bool // sudo がある
	// tlmgr は、apt 以外で入れた TeX Live（MacTeX など）の tlmgr のパス（なければ空）。
	tlmgr string
}

// detectPlatform は、この環境の platform を調べる。
func detectPlatform() platform {
	p := platform{goos: runtime.GOOS, root: os.Geteuid() == 0}
	has := func(command string) bool {
		_, err := exec.LookPath(command)
		return err == nil
	}
	p.apt = p.goos == "linux" && has("apt-get")
	p.brew = p.goos == "darwin" && has("brew")
	p.sudo = has("sudo")
	// xelatex と同じフォルダに tlmgr があれば、その TeX Live は tlmgr で管理する
	// （Debian・Ubuntu の /usr/bin/tlmgr は、apt で入れた TeX Live を管理できないので使わない）
	if xelatex, err := exec.LookPath("xelatex"); err == nil {
		dir := filepath.Dir(xelatex)
		tlmgr := filepath.Join(dir, "tlmgr")
		if _, err := os.Stat(tlmgr); err == nil && !(p.apt && dir == "/usr/bin") {
			p.tlmgr = tlmgr
		}
	}
	return p
}

// installPlan は、足りないものを入れる手順。
type installPlan struct {
	steps  [][]string // 実行するコマンド
	notes  []string   // 実行したあとの注意
	manual []string   // 自動では入れられないもの（自分で入れる方法）
}

// aptTeX は、apt で XeLaTeX を入れるときのパッケージ（Dockerfile と同じもの）。
var aptTeX = []string{"texlive-xetex", "texlive-latex-recommended", "texlive-latex-extra", "texlive-fonts-recommended",
	"texlive-lang-cjk", "texlive-lang-chinese", "lmodern"}

// aptLaTeXPackage は、LaTeX パッケージを含む apt のパッケージ。
func aptLaTeXPackage(sty string) string {
	switch sty {
	case "xeCJK.sty":
		return "texlive-lang-chinese"
	case "fvextra.sty", "framed.sty":
		return "texlive-latex-extra"
	}
	return "texlive-latex-recommended"
}

// tlmgrPackage は、LaTeX パッケージを含む TeX Live のパッケージ名。
func tlmgrPackage(sty string) string {
	switch sty {
	case "indentfirst.sty", "tabularx.sty", "array.sty", "calc.sty":
		return "tools"
	}
	return strings.ToLower(strings.TrimSuffix(sty, ".sty"))
}

// fontPackages は、既定で使うフォントを入れるパッケージ（apt・Homebrew の cask）。知らないフォントなら空。
func fontPackages(name string) (apt, brew string) {
	switch strings.ToLower(name) {
	case "ipaexmincho", "ipaex明朝", "ipaexgothic", "ipaexゴシック":
		return "fonts-ipaexfont", "font-ipaexfont"
	case "noto sans cjk jp", "noto sans mono cjk jp":
		return "fonts-noto-cjk", "font-noto-sans-cjk"
	case "noto serif cjk jp":
		return "fonts-noto-cjk", "font-noto-serif-cjk"
	}
	return "", ""
}

// planInstall は、足りないものを入れる手順を作る。
func planInstall(p platform, m missingItems) installPlan {
	var plan installPlan
	var apt, brew, casks, tlmgr []string
	add := func(list *[]string, name string) {
		for _, item := range *list {
			if item == name {
				return
			}
		}
		*list = append(*list, name)
	}

	// コマンド
	for _, tool := range m.tools {
		switch {
		case p.apt:
			switch tool {
			case "pandoc":
				add(&apt, "pandoc")
			case "xelatex":
				for _, pkg := range aptTeX {
					add(&apt, pkg)
				}
			case "fc-list":
				add(&apt, "fontconfig")
			}
		case p.brew:
			switch tool {
			case "pandoc":
				add(&brew, "pandoc")
			case "xelatex":
				add(&casks, "mactex-no-gui")
				plan.notes = append(plan.notes,
					"MacTeX の xelatex は /Library/TeX/texbin に入ります。ほかの端末やエディタからは、開き直すと使えるようになります")
			case "fc-list":
				add(&brew, "fontconfig")
			}
		}
	}

	// LaTeX パッケージ（XeLaTeX が入っていて、パッケージだけ足りないとき）
	for _, sty := range m.packages {
		switch {
		case p.tlmgr != "":
			add(&tlmgr, tlmgrPackage(sty))
		case p.apt:
			add(&apt, aptLaTeXPackage(sty))
		default:
			plan.manual = append(plan.manual, "LaTeX パッケージ "+sty+"（TeX のパッケージマネージャで入れてください）")
		}
	}

	// フォント
	for _, font := range m.fonts {
		aptPkg, cask := fontPackages(font)
		switch {
		case aptPkg != "" && p.apt:
			add(&apt, aptPkg)
		case cask != "" && p.brew:
			add(&casks, cask)
		case m.fontsUnchecked:
			// 入っているかわからないものは、案内しない（fontconfig を入れたあとで調べ直す）
		case aptPkg == "":
			plan.manual = append(plan.manual,
				"フォント "+font+"（自動では入れられません。フォントを入れるか、setting.json で別のフォントを指定してください）")
		case p.goos != "windows" && p.goos != "darwin": // Windows・macOS は manualTools で案内する
			plan.manual = append(plan.manual,
				"フォント "+font+"（OS のパッケージマネージャで入れてください。Debian・Ubuntu では "+aptPkg+"）")
		}
	}

	// 手順
	if len(apt) > 0 {
		var prefix []string
		if !p.root {
			prefix = []string{"sudo"}
		}
		if !p.root && !p.sudo {
			plan.manual = append(plan.manual, "管理者の権限で次を実行してください: apt-get update && apt-get install -y "+strings.Join(apt, " "))
		} else {
			update := append(append([]string{}, prefix...), "apt-get", "update")
			install := append(append(append([]string{}, prefix...), "apt-get", "install", "-y"), apt...)
			plan.steps = append(plan.steps, update, install)
		}
	}
	if len(brew) > 0 {
		plan.steps = append(plan.steps, append([]string{"brew", "install"}, brew...))
	}
	if len(casks) > 0 {
		plan.steps = append(plan.steps, append([]string{"brew", "install", "--cask"}, casks...))
	}
	if len(tlmgr) > 0 {
		argv := append([]string{p.tlmgr, "install"}, tlmgr...)
		if !p.root && p.sudo {
			argv = append([]string{"sudo"}, argv...)
		}
		plan.steps = append(plan.steps, argv)
	}

	// 自動で入れられない OS では、入れ方を案内する
	if !p.apt && !p.brew {
		plan.manual = append(plan.manual, manualTools(p.goos, m)...)
	}
	return plan
}

// manualTools は、パッケージマネージャを使えない OS での、コマンドの入れ方。
func manualTools(goos string, m missingItems) []string {
	var lines []string
	switch goos {
	case "windows":
		if m.has("pandoc") {
			lines = append(lines, "Pandoc: winget install --id JohnMacFarlane.Pandoc")
		}
		if m.has("xelatex") || len(m.packages) > 0 {
			lines = append(lines, "TeX Live: https://www.tug.org/texlive/windows.html の install-tl-windows.exe で入れてください")
		}
		if len(m.fonts) > 0 && !m.fontsUnchecked {
			lines = append(lines, "IPAex フォント: https://moji.or.jp/ipafont/ 、Noto Sans Mono CJK JP: https://github.com/notofonts/noto-cjk")
		}
		lines = append(lines, "WSL（Ubuntu）の中で reportmd doctor --fix を使うか、README の「Docker で使う」の方法も使えます")
	case "darwin":
		lines = append(lines, "Homebrew（https://brew.sh/）を入れてから、もう一度 reportmd doctor --fix を実行してください")
	default:
		if m.has("pandoc") {
			lines = append(lines, "Pandoc: https://pandoc.org/installing.html")
		}
		if m.has("xelatex") {
			lines = append(lines, "TeX Live（XeLaTeX・xeCJK・fvextra・framed を含むもの）: https://www.tug.org/texlive/")
		}
		if m.has("fc-list") {
			lines = append(lines, "fontconfig: OS のパッケージマネージャで入れてください")
		}
		lines = append(lines, "README の「Docker で使う」の方法も使えます")
	}
	return lines
}

// fix は、plan を表示し、確認してから実行する。実行しなかったとき・失敗したときは 1 を返す。
func (c *CLI) fix(plan installPlan, yes bool) int {
	if len(plan.manual) > 0 {
		fmt.Fprintln(c.Stdout, "自分で入れる必要があるもの:")
		for _, line := range plan.manual {
			fmt.Fprintf(c.Stdout, "  - %s\n", line)
		}
		fmt.Fprintln(c.Stdout)
	}
	if len(plan.steps) == 0 {
		fmt.Fprintln(c.Stdout, "自動で入れられるものはありません。上の NG の項目を確認してください")
		return 1
	}

	fmt.Fprintln(c.Stdout, "次のコマンドで、足りないものを入れます:")
	for _, argv := range plan.steps {
		fmt.Fprintf(c.Stdout, "  %s\n", strings.Join(argv, " "))
	}
	for _, note := range plan.notes {
		fmt.Fprintf(c.Stdout, "（%s）\n", note)
	}
	if !yes {
		if !c.Interactive {
			fmt.Fprintln(c.Stdout, "確認できないため、実行しませんでした。確認せずに実行するときは reportmd doctor --fix --yes としてください")
			return 1
		}
		fmt.Fprint(c.Stdout, "実行しますか？ [y/N] ")
		answer, _ := bufio.NewReader(c.Stdin).ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes", "はい":
		default:
			fmt.Fprintln(c.Stdout, "実行しませんでした")
			return 1
		}
	}

	for _, argv := range plan.steps {
		fmt.Fprintf(c.Stdout, "\n$ %s\n", strings.Join(argv, " "))
		if err := c.run(argv); err != nil {
			fmt.Fprintf(c.Stderr, "error: コマンドが失敗しました: %s（%v）\n", strings.Join(argv, " "), err)
			return 1
		}
	}
	return 0
}

// run は、コマンドを、利用者の端末につないで実行する（sudo のパスワードなどを入力できるように）。
func (c *CLI) run(argv []string) error {
	if c.runCommand != nil {
		return c.runCommand(argv)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = c.Stdout
	cmd.Stderr = c.Stderr
	return cmd.Run()
}

// addTeXToPath は、MacTeX を入れたばかりで PATH にない /Library/TeX/texbin を、このプロセスの PATH に加える
// （入れたあとで調べ直すときに、xelatex を見つけられるように）。
func addTeXToPath() {
	if runtime.GOOS != "darwin" {
		return
	}
	const dir = "/Library/TeX/texbin"
	if _, err := os.Stat(dir); err != nil {
		return
	}
	path := os.Getenv("PATH")
	for _, d := range filepath.SplitList(path) {
		if d == dir {
			return
		}
	}
	os.Setenv("PATH", dir+string(os.PathListSeparator)+path)
}

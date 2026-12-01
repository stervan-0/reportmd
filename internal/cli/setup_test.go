package cli

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestPlanInstallApt(t *testing.T) {
	m := missingItems{
		tools:    []string{"pandoc", "xelatex"},
		packages: []string{"fvextra.sty", "framed.sty"},
		fonts:    []string{"IPAexMincho", "IPAexGothic", "Noto Sans Mono CJK JP"},
	}
	plan := planInstall(platform{goos: "linux", apt: true, sudo: true}, m)
	want := [][]string{
		{"sudo", "apt-get", "update"},
		{"sudo", "apt-get", "install", "-y", "pandoc", "texlive-xetex", "texlive-latex-recommended", "texlive-latex-extra",
			"texlive-fonts-recommended", "texlive-lang-cjk", "texlive-lang-chinese", "lmodern", "fonts-ipaexfont", "fonts-noto-cjk"},
	}
	if !reflect.DeepEqual(plan.steps, want) {
		t.Errorf("steps = %q, want %q", plan.steps, want)
	}
	if len(plan.manual) != 0 {
		t.Errorf("manual = %q", plan.manual)
	}

	// root なら sudo を付けない
	plan = planInstall(platform{goos: "linux", apt: true, root: true}, missingItems{tools: []string{"fc-list"}})
	if !reflect.DeepEqual(plan.steps, [][]string{{"apt-get", "update"}, {"apt-get", "install", "-y", "fontconfig"}}) {
		t.Errorf("root steps = %q", plan.steps)
	}

	// root でも sudo もなければ、実行せずに案内する
	plan = planInstall(platform{goos: "linux", apt: true}, missingItems{tools: []string{"pandoc"}})
	if len(plan.steps) != 0 || len(plan.manual) != 1 || !strings.Contains(plan.manual[0], "apt-get install -y pandoc") {
		t.Errorf("no sudo: steps = %q, manual = %q", plan.steps, plan.manual)
	}
}

func TestPlanInstallTlmgr(t *testing.T) {
	// apt 以外で入れた TeX Live に足りないパッケージは、tlmgr で入れる
	p := platform{goos: "linux", apt: true, sudo: true, tlmgr: "/usr/local/texlive/2025/bin/x86_64-linux/tlmgr"}
	plan := planInstall(p, missingItems{packages: []string{"xeCJK.sty", "tabularx.sty", "calc.sty"}})
	want := [][]string{{"sudo", p.tlmgr, "install", "xecjk", "tools"}}
	if !reflect.DeepEqual(plan.steps, want) {
		t.Errorf("steps = %q, want %q", plan.steps, want)
	}
}

func TestPlanInstallBrew(t *testing.T) {
	m := missingItems{
		tools: []string{"pandoc", "xelatex", "fc-list"},
		fonts: []string{"IPAexMincho", "Noto Sans Mono CJK JP"},
	}
	plan := planInstall(platform{goos: "darwin", brew: true, sudo: true}, m)
	want := [][]string{
		{"brew", "install", "pandoc", "fontconfig"},
		{"brew", "install", "--cask", "mactex-no-gui", "font-ipaexfont", "font-noto-sans-cjk"},
	}
	if !reflect.DeepEqual(plan.steps, want) {
		t.Errorf("steps = %q, want %q", plan.steps, want)
	}
	if len(plan.notes) != 1 {
		t.Errorf("notes = %q", plan.notes)
	}

	// Homebrew がなければ、入れ方を案内する
	plan = planInstall(platform{goos: "darwin"}, m)
	if len(plan.steps) != 0 || !strings.Contains(strings.Join(plan.manual, "\n"), "brew.sh") {
		t.Errorf("no brew: steps = %q, manual = %q", plan.steps, plan.manual)
	}
}

func TestPlanInstallWindows(t *testing.T) {
	plan := planInstall(platform{goos: "windows"}, missingItems{tools: []string{"pandoc", "xelatex"}})
	if len(plan.steps) != 0 {
		t.Errorf("steps = %q", plan.steps)
	}
	text := strings.Join(plan.manual, "\n")
	for _, want := range []string{"winget install --id JohnMacFarlane.Pandoc", "install-tl-windows", "Docker"} {
		if !strings.Contains(text, want) {
			t.Errorf("manual に %q がありません:\n%s", want, text)
		}
	}
}

func TestPlanInstallFonts(t *testing.T) {
	// 既定でないフォントは、自動では入れられない
	plan := planInstall(platform{goos: "linux", apt: true, root: true}, missingItems{fonts: []string{"Yu Mincho"}})
	if len(plan.steps) != 0 || len(plan.manual) != 1 || !strings.Contains(plan.manual[0], "Yu Mincho") {
		t.Errorf("steps = %q, manual = %q", plan.steps, plan.manual)
	}
	// fontconfig がなくて調べられなかったフォントは、既定のものだけ入れ、ほかは案内しない
	plan = planInstall(platform{goos: "linux", apt: true, root: true},
		missingItems{tools: []string{"fc-list"}, fonts: []string{"Yu Mincho", "IPAexGothic"}, fontsUnchecked: true})
	want := [][]string{{"apt-get", "update"}, {"apt-get", "install", "-y", "fontconfig", "fonts-ipaexfont"}}
	if !reflect.DeepEqual(plan.steps, want) || len(plan.manual) != 0 {
		t.Errorf("steps = %q, manual = %q", plan.steps, plan.manual)
	}
}

func TestFix(t *testing.T) {
	plan := installPlan{steps: [][]string{{"apt-get", "update"}, {"apt-get", "install", "-y", "pandoc"}}}
	newCLI := func(input string, interactive bool) (*CLI, *bytes.Buffer, *[][]string) {
		var out bytes.Buffer
		ran := &[][]string{}
		c := &CLI{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(input), Interactive: interactive,
			runCommand: func(argv []string) error { *ran = append(*ran, argv); return nil }}
		return c, &out, ran
	}

	// y と答えたら実行する
	c, out, ran := newCLI("y\n", true)
	if code := c.fix(plan, false); code != 0 || len(*ran) != 2 {
		t.Errorf("y: code = %d, ran = %q\n%s", code, *ran, out)
	}
	// 何も答えなければ実行しない
	c, out, ran = newCLI("\n", true)
	if code := c.fix(plan, false); code != 1 || len(*ran) != 0 || !strings.Contains(out.String(), "実行しませんでした") {
		t.Errorf("no: code = %d, ran = %q\n%s", code, *ran, out)
	}
	// 端末でなければ、--yes がない限り実行しない
	c, out, ran = newCLI("y\n", false)
	if code := c.fix(plan, false); code != 1 || len(*ran) != 0 || !strings.Contains(out.String(), "--yes") {
		t.Errorf("non-interactive: code = %d, ran = %q\n%s", code, *ran, out)
	}
	c, _, ran = newCLI("", false)
	if code := c.fix(plan, true); code != 0 || len(*ran) != 2 {
		t.Errorf("--yes: code = %d, ran = %q", code, *ran)
	}
	// 失敗したら、そこで止める
	c, out, ran = newCLI("", false)
	c.runCommand = func(argv []string) error { *ran = append(*ran, argv); return errors.New("exit status 100") }
	if code := c.fix(plan, true); code != 1 || len(*ran) != 1 || !strings.Contains(out.String(), "失敗しました") {
		t.Errorf("failure: code = %d, ran = %q\n%s", code, *ran, out)
	}
	// 自動で入れられるものがなければ、案内だけ
	c, out, _ = newCLI("", true)
	if code := c.fix(installPlan{manual: []string{"フォント Yu Mincho"}}, false); code != 1 || !strings.Contains(out.String(), "Yu Mincho") {
		t.Errorf("manual only: code = %d\n%s", code, out)
	}
}

func TestDoctorYesWithoutFix(t *testing.T) {
	code, _, stderr := runCLI("doctor", "--yes")
	if code != 1 || !strings.Contains(stderr, "--fix") {
		t.Errorf("code = %d, stderr = %q", code, stderr)
	}
}

func TestAptLaTeXPackage(t *testing.T) {
	// Ubuntu 24.04 の dpkg -S で確かめたもの
	for sty, want := range map[string]string{
		"xeCJK.sty": "texlive-lang-cjk", "fvextra.sty": "texlive-latex-extra", "framed.sty": "texlive-latex-extra",
		"fontspec.sty": "texlive-latex-recommended", "xcolor.sty": "texlive-latex-recommended",
	} {
		if got := aptLaTeXPackage(sty); got != want {
			t.Errorf("aptLaTeXPackage(%q) = %q, want %q", sty, got, want)
		}
	}
}

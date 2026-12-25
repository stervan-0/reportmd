package build

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// texName は、作業ディレクトリに置く LaTeX のファイルの名前（拡張子なし）。
const texName = "report"

// latexMaxRuns は、XeLaTeX を実行する最大の回数（しおり・相互参照が落ち着くまで）。
const latexMaxRuns = 3

// latexRerun は、もう一度実行する必要があることを表すログの文言
// （hyperref のしおり、rerunfilecheck、LaTeX の相互参照）。
var latexRerun = regexp.MustCompile(`Rerun to get|Rerun LaTeX|Label\(s\) may have changed|has changed\. Rerun|Please rerun`)

// latexErrorStart は、ログのエラーの始まり（「! Undefined control sequence.」など）。
var latexErrorStart = regexp.MustCompile(`(?m)^! `)

// runLaTeX は、作業ディレクトリ dir の report.tex を XeLaTeX で PDF にし、output に書き出す。
// ログが求める間だけ実行し直す（最大 latexMaxRuns 回）。実行した回数を返す。
// 画像などの相対パスは、入力ファイルのある場所を基準にする。
// reused（作業ディレクトリを使い回している）なら、前回の補助ファイルが壊れていて失敗した場合に、
// 補助ファイルを消して1回だけやり直す。
func runLaTeX(dir, input, output, source string, reused bool) (int, error) {
	runs, err := latexUntilStable(dir, input, source)
	if err != nil && reused && errorInAuxFile(dir) {
		removeAuxFiles(dir)
		runs, err = latexUntilStable(dir, input, source)
	}
	if err != nil {
		return runs, err
	}
	if err := copyAtomic(filepath.Join(dir, texName+".pdf"), output); err != nil {
		return runs, writePDFError(output, err)
	}
	return runs, nil
}

// writePDFError は、PDF を output に書き込めなかったときのエラーを返す。
// 既にある output への名前の変更が失敗したときは、わかる範囲で理由を示す。
//   - output がディレクトリなら、そう示す。
//   - Windows の共有違反、または（読み取り専用でないファイルへの）アクセス拒否なら、ほかのアプリ
//     （PDF ビューアなど）が output を開いているためと考えて ErrOutputInUse を返す（Windows では、
//     開いているファイルを置き換えられない）。閉じるように知らせるメッセージは CLI が作る。
//   - Windows のアクセス拒否で output が読み取り専用なら、そう示す。
//
// 共有違反を読み取り専用より先に見るのは、共有違反ならファイルを開いているのは確かだから
// （読み取り専用でもあれば、閉じてからもう一度実行したときに、読み取り専用と示す）。ただし、
// 開いているのは output ではなく、名前を変えるもとの一時ファイルのこともある（ウイルス対策などが、
// 作ったばかりの一時ファイルを開いているとき）。err からはどちらか見分けられないので、output を
// 開いているとする。
// アクセス拒否は、書き込みを禁じた ACL や、ほかのユーザーのファイルなどでも起き、それとは
// 見分けられない。そのときも開いているとするが、メッセージは「開いている場合は」と言い切らない。
func writePDFError(output string, err error) error {
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) && linkErr.Op == "rename" {
		if info, statErr := os.Stat(output); statErr == nil {
			switch {
			case info.IsDir():
				return &Error{Message: fmt.Sprintf("%s はディレクトリなので、PDF を書き込めません", filepath.Base(output))}
			case isSharingViolation(err):
				return outputInUseError(err)
			case isAccessDenied(err):
				if info.Mode().Perm()&0o200 == 0 {
					return &Error{Message: fmt.Sprintf("%s は読み取り専用なので、上書きできません", filepath.Base(output))}
				}
				return outputInUseError(err)
			}
		}
	}
	return &Error{Message: fmt.Sprintf("PDF を書き込めません（%v）", err)}
}

// outputInUseError は、出力先をほかのアプリが開いていて置き換えられないときのエラー。
// Message は CLI を通さずに使ったとき向けで、CLI は ErrOutputInUse を見てメッセージを作り直す。
func outputInUseError(err error) error {
	return &Error{Message: fmt.Sprintf("PDF を書き込めません（%v）", err), Err: ErrOutputInUse}
}

func latexUntilStable(dir, input, source string) (int, error) {
	tex := filepath.Join(dir, texName+".tex")
	for runs := 1; ; runs++ {
		cmd := exec.Command("xelatex", "-interaction=nonstopmode", "-halt-on-error", "-output-directory="+dir, tex)
		cmd.Dir = filepath.Dir(input)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		log, _ := os.ReadFile(filepath.Join(dir, texName+".log"))
		if err != nil {
			code := -1
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			}
			text := latexErrorExcerpt(string(log))
			if text == "" {
				text = out.String()
			}
			return runs, toolError("xelatex", code, text, source)
		}
		if runs >= latexMaxRuns || !latexRerun.Match(log) {
			return runs, nil
		}
	}
}

// latexErrorExcerpt は、XeLaTeX のログから、エラーの部分（「! 」の行から、エラーの箇所を示す「l.行番号」の
// 次の行まで）を取り出す。エラーがなければ空。
func latexErrorExcerpt(log string) string {
	loc := latexErrorStart.FindStringIndex(log)
	if loc == nil {
		return ""
	}
	lines := strings.Split(log[loc[0]:], "\n")
	var excerpt []string
	for i, line := range lines {
		excerpt = append(excerpt, line)
		if strings.HasPrefix(line, "l.") || i >= 15 {
			if strings.HasPrefix(line, "l.") && i+1 < len(lines) {
				excerpt = append(excerpt, lines[i+1])
			}
			break
		}
	}
	return strings.TrimSpace(strings.Join(excerpt, "\n"))
}

// latexErrorAt は、ログのエラーの箇所の行「l.2 \broken」の、行番号と内容。
var latexErrorAt = regexp.MustCompile(`(?m)^l\.(\d+) (.*)$`)

// errorInAuxFile は、XeLaTeX のエラーが、補助ファイル（.aux）の中で起きたかどうか。
// エラーの箇所の行（l.行番号 のあとの内容）が、.aux のその行と一致するかで判断する
// （前回の実行が途中で止められて、.aux が壊れている場合など）。
func errorInAuxFile(dir string) bool {
	log, err := os.ReadFile(filepath.Join(dir, texName+".log"))
	if err != nil {
		return false
	}
	m := latexErrorAt.FindStringSubmatch(latexErrorExcerpt(string(log)))
	if m == nil {
		return false
	}
	aux, err := os.ReadFile(filepath.Join(dir, texName+".aux"))
	if err != nil {
		return false
	}
	lines := strings.Split(string(aux), "\n")
	n := 0
	fmt.Sscanf(m[1], "%d", &n)
	return n >= 1 && n <= len(lines) && strings.TrimSpace(m[2]) != "" &&
		strings.HasPrefix(strings.TrimSpace(lines[n-1]), strings.TrimSpace(m[2]))
}

// removeAuxFiles は、作業ディレクトリの LaTeX の補助ファイルを消す。
func removeAuxFiles(dir string) {
	for _, ext := range []string{".aux", ".out", ".toc", ".log"} {
		os.Remove(filepath.Join(dir, texName+ext))
	}
}

// copyAtomic は、src を dst にコピーする。いったん同じディレクトリの一時ファイルに書いてから
// 名前を変えるので、PDF ビューア・プレビューが書き込みの途中のファイルを読むことがない。
func copyAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".*.tmp")
	if err != nil {
		return err
	}
	defer removeTemp(tmp.Name()) // 名前を変えたあとは、何もしない
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return renameRetry(tmp.Name(), dst)
}

// renameRetry は、src の名前を dst に変える。Windows で、共有違反・アクセス拒否で失敗したときは、
// 少し待って数回やり直す（ウイルス対策・検索のインデックス・OneDrive などが、出力先や一時ファイルを
// 一瞬だけ開いていることがあるため）。それでも失敗すれば、最後のエラーを返す
// （ほかのアプリが開いたままなら、writePDFError が閉じるように知らせる）。
// 出力先がディレクトリや読み取り専用のファイルでも、Windows ではアクセス拒否になるので、同じだけ
// やり直してから返す（仕様。docs/spec.md 4.6。理由を調べるのは writePDFError に任せ、ここでは見分けない）。
func renameRetry(src, dst string) error {
	err := renameFile(src, dst)
	for i := 0; i < renameRetries && err != nil && retryableRename(err); i++ {
		time.Sleep(renameRetryInterval)
		err = renameFile(src, dst)
	}
	return err
}

// removeTemp は、copyAtomic の一時ファイルを消す（名前を変えたあとは、もうないので何もしない）。
// Windows で、ウイルス対策などが一時ファイルを開いたままだと消せないので、renameRetry と同じだけ
// やり直す。それでも消せなければ残る（「.」で始まる名前だが、Windows では隠しファイルにならない）。
func removeTemp(name string) {
	err := removeFile(name)
	for i := 0; i < renameRetries && err != nil && retryableRename(err); i++ {
		time.Sleep(renameRetryInterval)
		err = removeFile(name)
	}
}

// renameFile・removeFile・retryableRename は、renameRetry・removeTemp が名前を変える・消す処理と、
// やり直すエラーかの判定（テストで差し替えて、Windows 以外でもやり直しを確かめる）。
// 差し替えるテストは、t.Parallel にしない（ほかのテストと同時に動くと、差し替えが混ざる）。
var (
	renameFile      = os.Rename
	removeFile      = os.Remove
	retryableRename = func(err error) bool { return isSharingViolation(err) || isAccessDenied(err) }
)

// renameRetries・renameRetryInterval は、renameRetry・removeTemp がやり直す回数と間隔（合わせて約0.5秒。
// 開いているビューアを閉じるように知らせるまでを、長く待たせない）。テストで差し替える
// （差し替えるテストは、t.Parallel にしない）。
var (
	renameRetries       = 5
	renameRetryInterval = 100 * time.Millisecond
)

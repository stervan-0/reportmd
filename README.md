# reportmd

Markdown の書きやすさのまま、大学のレポートに必要な組版（改ページ・右揃え・中央揃え・字下げ・見出し番号・図表番号・数式番号）を追加して、PDF を出力するツールです。次のような文書から、見出し番号や図表番号の付いた PDF ができます。

```markdown
#1 実験結果

表の番号は自動で付き、本文から @result のように参照できる。

![t:測定結果]{#result}

| 回 | 時間（秒） |
| --- | --- |
| 1 | 12.3 |
| 2 | 11.8 |

<-> 中央揃えの行
```

Go で書いた1つの実行ファイルで動きます（Ruby などの実行環境は不要です）。0.1.0（Ruby 版）と同じ記法・設定ファイルがそのまま使えます。

## 必要なもの

- Pandoc
- XeLaTeX（TeX Live など。`xeCJK`・`fvextra`・`framed`・`xltabular` パッケージを含むもの）
- 既定のフォント：IPAex明朝・IPAexゴシック・Noto Sans Mono CJK JP（設定で変更できます）
- ビルドする場合のみ：Go 1.22 以上

入れ方は [Pandoc・XeLaTeX・フォントを入れる](docs/install.md#pandocxelatexフォントを入れる)に、OS ごとに書いています。揃っているかどうかは `reportmd doctor` で確認できます。

## インストール

次のどれかで入れます。

- **ダウンロード**：[Releases](https://github.com/stervan-0/reportmd/releases) に、Linux・macOS・Windows 向けの実行ファイルがあります。置き方は[インストール](docs/install.md#ダウンロード)を参照してください。
- **ソースから**（Linux・macOS・WSL）：`git clone https://github.com/stervan-0/reportmd.git` で取ってきたフォルダの中で `make install` を実行すると、`~/.local/bin/reportmd` に入ります（[詳しく](docs/install.md#ソースからインストール)）。
- **Docker**：Pandoc・XeLaTeX・フォントを自分で入れずに使えます。まず、イメージを作ります（最初の1回だけ）。

  ```bash
  git clone https://github.com/stervan-0/reportmd.git
  cd reportmd
  docker build -t reportmd .
  ```

  あとは、レポートを置くフォルダで実行します（Linux・macOS・WSL の例）。`init` で雛形を作り、`build` で `report.pdf` を作ります。

  ```bash
  mkdir -p ~/myreport && cd ~/myreport
  docker run --rm -it -v "$PWD:/work" -u "$(id -u):$(id -g)" reportmd init
  docker run --rm -it -v "$PWD:/work" -u "$(id -u):$(id -g)" reportmd build report.reportmd
  ```

  PowerShell での打ち方や、`reportmd` という名前で呼べるようにする方法は [Docker で使う](docs/docker.md)にあります。下の「使い方」の `reportmd` は、この方法で名前を付けてから使えます。

## 使い方

ふだんは、レポートのフォルダで `reportmd` と打つだけです。

```bash
mkdir myreport && cd myreport
reportmd
```

- フォルダに `.reportmd` がなければ、雛形（`report.reportmd`・`setting.json`・`references.bib`・`images/`）を作るか尋ねます。
- `.reportmd` を PDF にしてビューアで開き、あとは `.reportmd`・画像・設定を保存するたびに PDF を作り直します（Ctrl+C で終了）。
- Windows では、開いている PDF を置き換えられるビューア（SumatraPDF やブラウザなど）を使ってください。Adobe Acrobat Reader のように PDF を開いたままにするビューアでは、作り直すたびに「上書きできません」のエラーになります（そのときは PDF を閉じてから、`.reportmd` をもう一度保存してください）。SumatraPDF は作り直した PDF を自動で読み込み直しますが、ブラウザはふつう読み込み直さないので、手で再読み込みしてください。
- WSL で動かして Windows のフォルダ（`/mnt/c/...`）に PDF を作るときは、Windows で動かしたときと違い、Adobe Acrobat Reader で開いたままでも作り直せます。ただし、Acrobat Reader は作り直した PDF を自動で読み込み直さないので、表示が変わらないときは開き直してください。ビューアによっては作り直せず、「PDF を書き込めません」のエラーになることがあります。そのときは、PDF を閉じてから `.reportmd` をもう一度保存してください。

文書の拡張子は `.reportmd` です。0.1.0 の `.rmd` もそのまま使えます（`.rmd` は R Markdown と同じ拡張子なので、0.11.0 で変えました）。

個別のコマンドも使えます（意味は下の表のとおり）。

```bash
reportmd init myreport
reportmd report.reportmd
reportmd watch report.reportmd
reportmd check report.reportmd
reportmd build report.reportmd -o out.pdf -c setting.json
reportmd build report.reportmd -o report.tex
```

| コマンド | 説明 |
| --- | --- |
| `build` | PDF を1回だけ生成する（`build` は省略できる。`-o` の拡張子で `.tex` `.html` `.docx` `.pptx` も出力できる） |
| `watch` | ファイルの変更を監視し、保存のたびに生成し直す（`build -w` と同じ） |
| `check` | PDF を作らずに、構文・設定・参照（`@名前`）の誤りを調べる（速い） |
| `init` | 新しいレポートの雛形を作る（`--force` で上書き） |
| `fonts` | 設定に書ける日本語フォントの名前を表示する（`--all` ですべて） |
| `doctor` | Pandoc・XeLaTeX・LaTeX パッケージ・フォントが揃っているか調べる |

| オプション | 説明 |
| --- | --- |
| `-o`, `--output` | 出力するファイルのパス（省略時は入力ファイルと同じ場所・同じ名前の PDF） |
| `-c`, `--config` | 設定ファイルのパス（省略時は入力ファイルと同じ場所の `setting.json`、なければ内蔵の既定値） |
| `--keep-temp` | 一時ファイルを残す（前処理後の Markdown などを確認できる） |
| `-w`, `--watch` | 生成したあと、変更を監視して生成し直す |
| `--open` | 生成したファイルを PDF ビューアなどで開く（`reportmd watch report.reportmd --open` が便利） |
| `-v`, `--version` | バージョンを表示 |
| `-h`, `--help` | ヘルプを表示 |

エラーと警告は `ファイル名:行番号: error: メッセージ` の形で表示します（エディタから行に飛べます）。

## VS Code 拡張機能

独自記法の色分け、保存するたびの誤りの表示（波線）、VS Code の中での PDF のプレビュー（保存しなくても、入力するたびに更新）、ボタンからの PDF の生成・監視、`setting.json` の補完と検査ができます。

[Releases](https://github.com/stervan-0/reportmd/releases) の `.vsix` をダウンロードして、VS Code の拡張機能ビューの「…」→「VSIX からのインストール...」で入れます。reportmd の場所の設定・Docker 版の使い方・自分で `.vsix` を作る方法は、[vscode/README.md](vscode/README.md) を参照してください。

## 記法

| 記法 | 意味 |
| --- | --- |
| `^`（行だけ） | 改ページ |
| `-> 文字列` | 右揃え（連続する行はまとめて1行ずつ。0.1.0 の `-->` も使える。行頭に矢印を文字で書くときは `\->`） |
| `<-> 文字列` | 中央揃え |
| `#1` `#2` `#3` | 番号付き見出し（1、1.1、1.1.1） |
| `#` `##` `###` | 番号なし見出し |
| 行頭に半角スペース2個 | その段落を1字下げ |
| `![f:タイトル](画像)` | 番号付きの図（図1 タイトル） |
| `![t:タイトル]` + 直後の表 | 番号付きの表（表1 タイトル） |
| `{#名前}` と `@名前` | 図表・数式の参照。`![f:…](a.png){#sys}`・`![t:…]{#result}` で名前を付け、本文の `@sys` が「図1」になる（PDF 内でクリックすると図へ移動する） |
| `$$ … $$` | 独立した数式。右端に通し番号 (1) が自動で付く。閉じの `$$` の後ろに `{#名前}` で参照用の名前（`@名前` が「式(1)」）、`{-}` で番号なし |
| `[@キー]` | 文献の引用。フロントマターの `bibliography` に書いた文献のファイル（`.bib`）のキーで、本文が [1] になり、最後に文献の一覧が付く（[参考文献](docs/syntax.md#参考文献)） |

コードブロック・数式ブロック（`$$`）・YAML フロントマターの中は変換されません。フロントマターで使えるキーは `title`・`author`（PDF のメタデータになります）と `cover`（表紙）、`bibliography`（文献のファイル）だけで、ほかのキーは警告を出して無視します。

コードブロック・表紙・参考文献の書き方は[記法の詳細](docs/syntax.md)に、サンプルは [examples/report.reportmd](examples/report.reportmd) にあります（`make example` で PDF を作れます）。

## 設定

用紙・余白・フォント・文字サイズ・行間・見出し・表・コードブロックなどの書式は、文書と同じ場所の `setting.json` で変えられます。書かなかった項目は既定値になります。

```json
{
  "page": { "margin": { "top": "30mm" } },
  "text": { "font_size": "11pt", "paragraph_indent": 0 }
}
```

`setting.docx.json` のような、出力形式ごとの設定ファイルも置けます。詳しくは[設定](docs/settings.md)を参照してください。

## 詳しい説明

| 文書 | 内容 |
| --- | --- |
| [インストール](docs/install.md) | Pandoc・XeLaTeX・フォントと reportmd の入れ方 |
| [Docker で使う](docs/docker.md) | Docker のイメージの作り方・使い方・注意 |
| [記法の詳細](docs/syntax.md) | コードブロック・表紙・参考文献 |
| [設定](docs/settings.md) | 形式ごとの設定、表・コードブロック・表紙の書式 |
| [VS Code 拡張機能](vscode/README.md) | 拡張機能の機能・設定・作り方 |
| [開発](docs/development.md) | ビルド・テスト・リリースの手順 |
| [仕様書](docs/spec.md) | 記法・設定・出力の詳しい仕様 |

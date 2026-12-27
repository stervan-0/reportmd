# reportmd for VS Code

reportmd（Markdown で大学のレポートを書いて PDF にするツール）を、VS Code で使いやすくする拡張機能です。

- **色分け**：`.reportmd` の独自記法（`^` `->` `<->` `#1` `![f:…]` `![t:…]` `$$ … $$ {#名前}` `@名前`）に色を付けます。そのほかは Markdown と同じ色分けです。
- **エラーの表示**：開いたときと保存するたびに `reportmd check` を実行し、誤りの箇所に波線を引きます（「問題」パネルにも一覧が出ます）。
  - 見つからない参照・文献（`@名前`）は、その `@名前` の位置に表示します。
  - `setting.json` の誤りは、`setting.json` のその項目の位置に表示します。
- **PDF のプレビュー**：エディタの右上のプレビューのボタン（またはコマンド「reportmd: プレビューを横に表示」）で、生成した PDF を VS Code の横に表示します。
  - 開くと監視を始め、入力するたびに（保存しなくても）PDF を作り直して、プレビューも表示し直します（見ていた位置と倍率はそのまま）。
  - 生成中・エラーは、プレビューの上の欄に表示します。エラーのときは、前の PDF を表示したままにします。
  - 倍率は「幅に合わせる」「ページ全体」と 50%〜200%。Ctrl+マウスホイール、Ctrl+`+` / `-` / `0` でも変えられます。
  - プレビューを閉じると、プレビューから始めた監視も止まります。
- **PDF の生成**：エディタの右上のボタン、ステータスバー、コマンドパレット（`reportmd:` で始まるコマンド）から実行できます。
  - 「PDF を生成」：`reportmd build` を1回実行します。
  - 「監視」：`reportmd watch` を実行し、入力・保存するたびに PDF を作り直します。もう一度押すと止まります。監視中は、生成したときのエラー（LaTeX のエラーを含む）を表示します。
- **setting.json の補完と検査**：項目と値の候補・説明を表示し、誤った値に印を付けます。形式ごとの設定ファイル（`setting.pdf.json`・`setting.html.json`・`setting.docx.json`・`setting.pptx.json`）も同じです。

## 必要なもの

- reportmd 本体（[Releases](https://github.com/stervan-0/reportmd/releases) の実行ファイルか、`make install` で入れたもの）。拡張機能は `reportmd` コマンドを呼び出します。
  - または、Docker と reportmd のイメージ（下の「Docker で使う」）。reportmd・Pandoc・XeLaTeX を入れなくても使えます。
- WSL のフォルダを使う場合は、次のどちらでも動きます。
  - **WSL に接続した VS Code**（左下が「WSL: Ubuntu」の状態。おすすめ）：拡張機能は WSL の中で動きます。
  - Windows の VS Code で `\\wsl.localhost\...` のフォルダを直接開いた場合：`wsl.exe` を通して WSL の中の reportmd を実行します。

## インストール

リポジトリの最上位で次を実行すると、`vscode/reportmd-0.10.6.vsix` ができます（Node.js が必要です）。

```bash
make vscode
```

`make vscode` は、`.vsix` を作る vsce を含む依存パッケージをロックファイルのとおりに取り込み（依存パッケージのインストールスクリプトは動かしません）、pdf.js をコピーしてから `npm run package` を実行します。GitHub の [Releases](https://github.com/stervan-0/reportmd/releases) に、できあがった `.vsix` も置いています。

Node.js がなく Docker がある場合は、リポジトリの最上位で `make vscode-docker` を実行すると、Node.js のイメージの中で同じ `.vsix` を作れます。`make` のない PowerShell では、リポジトリのフォルダで次を実行します。

```powershell
docker run --rm -v "$($PWD.ProviderPath)\vscode:/out" node:22 sh /out/scripts/package-in-docker.sh
```

VS Code の拡張機能ビューの「…」メニュー →「VSIX からのインストール...」で、できた `.vsix` を選びます。WSL に接続した VS Code で行うと、WSL の側に入ります。

拡張子 `.rmd`（reportmd 0.1.0）のファイルにも使う場合は、VS Code の設定に次を加えます（R Markdown を使わない場合のみ）。

```json
"files.associations": { "*.rmd": "reportmd" }
```

## 設定

| 設定 | 説明 |
| --- | --- |
| `reportmd.path` | reportmd コマンドのパス。空なら `reportmd` を PATH から探し、見つからなければ `~/.local/bin/reportmd`（Linux・macOS）を使う（下の「reportmd の探し方」）。ユーザーの設定でだけ指定できます（ワークスペースの設定には書けません） |
| `reportmd.docker.enabled` | reportmd を Docker のイメージの中で実行する（既定 `false`。下の「Docker で使う」）。オンのときは `reportmd.path` を使いません。ユーザーの設定でだけ指定できます |
| `reportmd.docker.image` | `reportmd.docker.enabled` がオンのときに使うイメージ（既定 `reportmd`）。ユーザーの設定でだけ指定できます |
| `reportmd.checkOnSave` | 保存するたびに誤りを調べる（既定 `true`） |
| `reportmd.openPdf` | 「PDF を生成」「監視を開始」で生成した PDF を開く場所。`preview`（VS Code の横のプレビュー。既定）・`external`（OS の PDF ビューア）・`none` |
| `reportmd.liveUpdate` | プレビュー・監視の間は、保存しなくても入力するたびに PDF を作り直す（既定 `true`。オフにすると保存したときだけ） |
| `reportmd.liveUpdateDelay` | 入力が止まってから作り直すまでの時間（ミリ秒。既定 `300`） |

### reportmd の探し方

- `reportmd.path` が空のとき（または `reportmd2` のように名前だけのとき）は、PATH の絶対パスのフォルダだけから探し、見つかったファイルを絶対パスで実行します。Windows では `reportmd.exe`（`.com`）を探します（`.bat`・`.cmd` は使いません）。
- 文書のフォルダ（作業フォルダ）にある `reportmd`・`reportmd.exe` は使いません。名前のまま実行すると、Windows は PATH より先に作業フォルダを探すため、リポジトリに置かれた `reportmd.exe` が、文書を開いただけで動いてしまうからです。PATH の `.` や空の項目も飛ばします。
- どこにも見つからなければ、reportmd を実行せずに、インストールか `reportmd.path` の設定を促す通知を出します。
- Windows で `\\wsl.localhost\...` のフォルダを開いている場合は、`reportmd.path`（空なら `reportmd`）を WSL の中のログインシェルに渡し、WSL の PATH から探します。
- 信頼していないフォルダ（VS Code の制限モード）では、拡張機能は動きません。フォルダを信頼すると使えるようになります。

### Docker で使う

reportmd・Pandoc・XeLaTeX を入れずに、Docker のイメージの中の reportmd を使えます。

1. reportmd のリポジトリのフォルダで `docker build -t reportmd .` を実行して、イメージを作ります（[Docker で使う](https://github.com/stervan-0/reportmd/blob/main/docs/docker.md)）。
2. VS Code のユーザーの設定（`settings.json`）に次を書きます。

   ```json
   "reportmd.docker.enabled": true
   ```

   WSL に接続した VS Code（左下が「WSL: Ubuntu」の状態）では、ユーザーの設定ではなく、リモートの設定（設定画面の「リモート [WSL: Ubuntu]」のタブ。コマンド「基本設定: リモート設定を開く」）に書きます。ユーザーの設定に書いても、このウィンドウでは使われません（`reportmd.path` も同じです）。

あとは、ふつうに入れたときと同じように、誤りの表示・PDF の生成・監視・プレビューが使えます。拡張機能は、次のように `docker run` を実行します。

- 文書のあるワークスペースのフォルダ（文書がワークスペースの外なら、文書のフォルダ）を、コンテナの `/work` に見せて、文書のフォルダに当たる場所で reportmd を実行します。そのため、ワークスペースのフォルダより上のファイル（`../../図/a.png` など）は使えません。
- Linux・macOS では、できた PDF が自分の持ち物になるよう、自分の利用者の番号でコンテナを動かします（`--user`）。rootless モードの Docker や Podman では、このためにレポートのフォルダに書き込めないことがあります（この拡張機能の Docker 対応は、ふつうの Docker と Docker Desktop を前提にしています）。
- イメージがないときに、Docker Hub から同じ名前のイメージを取ってくることはしません（`--pull never`）。イメージがない・Docker が動いていない・Docker を使う権限がない・`docker` コマンドが見つからないときは、そのことを通知します。そのほかの理由で `docker run` が失敗したときは、docker のエラーを「出力」パネルに書いて通知します。
- 監視を止めると、コンテナも止めます（`docker kill`）。
- `reportmd.openPdf` が `external` のときは、コンテナの中からは PDF ビューアを開けないので、拡張機能が PDF を開きます。
- 監視中に `reportmd.docker.enabled`・`reportmd.docker.image` を変えたときは、監視を止めて始め直すと、新しい設定で動きます。
- 保存のたびの誤りの検査（`reportmd.checkOnSave`）も、毎回コンテナを起動します。コンテナを起動するぶん、ふつうに入れたときより結果が出るまで少し長くかかります。
- 使えるフォントは、イメージに入っているものだけです（[Docker で使う](https://github.com/stervan-0/reportmd/blob/main/docs/docker.md)の注意）。
- `docker` は PATH から探します。macOS で見つからないときは、Docker Desktop と Homebrew の場所も探します。
- Windows で `\\wsl.localhost\...` のフォルダを開いている場合は、WSL の中の `docker` を使います（Docker Desktop の「WSL integration」を有効にしておきます）。WSL に接続した VS Code では、WSL の中で動くので、Linux と同じです。

## 開発

```bash
npm ci --ignore-scripts && node scripts/copy-pdfjs.js
npm test
```

1行目で、テストに使うライブラリと vsce を取り込み、プレビューに使う pdf.js を `media/pdfjs` にコピーします。2行目で、色分け・出力の読み取り・スキーマ・拡張機能の動作・プレビューの画面をテストします。

リポジトリの最上位で `make vscode-test` とすると、取り込みからテストまでを同じ手順で行います。

- 色分けのテストは、VS Code 本体に入っている Markdown などの文法を使います（VS Code が見つからなければ飛ばします）。
- 拡張機能の動作のテストは、VS Code の API の代わり（`test/vscode-mock.js`）の上で `extension.js` を動かし、実際に reportmd を実行します（reportmd を実行できなければ飛ばします。`REPORTMD_PATH` で指定できます）。
- プレビューの画面のテストは、ヘッドレスの Chrome（または Edge）で実際に PDF を描かせます（見つからなければ飛ばします。`CHROME_PATH` で指定できます）。
- ビルドの手順はありません（JavaScript をそのまま使います）。pdf.js（`media/pdfjs`）はコミットせず、依存パッケージを取り込むとき（`node scripts/copy-pdfjs.js`、`npm install` の postinstall）と `.vsix` を作るときにコピーします。

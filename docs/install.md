# インストール

reportmd のほかに、Pandoc・XeLaTeX・フォントが必要です。自分で入れたくないときは、すべて入ったイメージを使う方法もあります（[Docker で使う](docker.md)）。

1. [Pandoc・XeLaTeX・フォントを入れる](#pandocxelatexフォントを入れる)
2. reportmd を入れる（[ダウンロード](#ダウンロード) か [ソースから](#ソースからインストール)）
3. `reportmd doctor` で、揃ったかどうかを[確かめる](#確かめる)

## Pandoc・XeLaTeX・フォントを入れる

| 必要なもの | 用途 |
| --- | --- |
| [Pandoc](https://pandoc.org/installing.html) | Markdown の変換 |
| XeLaTeX（[TeX Live](https://tug.org/texlive/) など） | PDF の生成。`xeCJK`・`fvextra`・`framed`・`xltabular` などのパッケージも使う |
| IPAex明朝・IPAexゴシック・Noto Sans Mono CJK JP | 既定のフォント（[設定](settings.md)で変えられる） |

TeX Live は大きいので、ダウンロードとインストールに時間がかかります。

### Ubuntu・WSL

[Dockerfile](../Dockerfile) と同じパッケージを入れます（Ubuntu 24.04 で確認しています）。

```bash
sudo apt-get update
sudo apt-get install -y --no-install-recommends \
  pandoc texlive-xetex texlive-latex-recommended texlive-fonts-recommended \
  texlive-lang-cjk texlive-lang-chinese lmodern \
  fontconfig fonts-ipaexfont fonts-noto-cjk
```

### macOS

[Homebrew](https://brew.sh/ja/) を使う例です（この手順は、実機ではまだ確かめていません）。

```bash
brew install pandoc fontconfig
brew install --cask mactex-no-gui font-ipaexfont font-noto-sans-mono-cjk-jp
```

`mactex-no-gui` は、GUI のアプリを除いた TeX Live の全体です。入れたあとは、端末を開き直すと `xelatex` が使えるようになります。

### Windows

この手順は、実機ではまだ確かめていません。うまくいかないときは、WSL の中で上の Ubuntu の手順を使うか、[Docker](docker.md) を使ってください。

1. Pandoc を、PowerShell で入れます。

   ```powershell
   winget install --source winget --exact --id JohnMacFarlane.Pandoc
   ```

2. TeX Live を、[TeX Live の Windows 向けのページ](https://tug.org/texlive/windows.html)にあるインストーラーで入れます。インストール先のパスには、日本語などの文字を入れないでください。
3. フォントのファイルをダウンロードして、右クリックの「すべてのユーザーに対してインストール」で入れます。
   - IPAex明朝・IPAexゴシック：[IPAex フォントのページ](https://moji.or.jp/ipafont/)
   - Noto Sans Mono CJK JP：[Noto CJK の Sans2.004 の Releases](https://github.com/notofonts/noto-cjk/releases/tag/Sans2.004) の `11_NotoSansMonoCJKjp.zip` を展開した `.otf`
4. PowerShell を開き直します。

## ダウンロード

[Releases](https://github.com/stervan-0/reportmd/releases) に、ビルド済みの実行ファイルと VS Code 拡張機能を置いています。Go や Node.js を入れなくても使えます（Pandoc・XeLaTeX・フォントは、[上のとおり](#pandocxelatexフォントを入れる)別に必要です）。

| ファイル | 対象 |
| --- | --- |
| `reportmd-<版>-linux-amd64` / `-linux-arm64` | Linux・WSL |
| `reportmd-<版>-darwin-arm64` / `-darwin-amd64` | macOS（Apple シリコン / Intel） |
| `reportmd-<版>-windows-amd64.exe` | Windows |
| `reportmd-<拡張機能の版>.vsix` | VS Code 拡張機能（版は reportmd とは別に付けています。例：`reportmd-0.10.6.vsix`） |
| `SHA256SUMS` | 各ファイルのチェックサム |

ダウンロードした実行ファイルは、チェックサムを確かめてから、`reportmd`（Windows では `reportmd.exe`）に名前を変えて、PATH の通ったフォルダに置きます。次の例では、ダウンロードした版（`v=` の値）と、自分の OS・CPU に合うファイル名（`f=` の値。Apple シリコンの macOS なら `reportmd-$v-darwin-arm64`）を書き換えてください。版の入ったファイル名をそのまま書くので、ダウンロードのフォルダに前の版が残っていても、取り違えません。

Linux・macOS（WSL を含む）では、端末で次を実行します。`SHA256SUMS` も同じフォルダにダウンロードしておきます。

```bash
v=0.23.2
f=reportmd-$v-linux-amd64
grep " $f\$" SHA256SUMS | shasum -a 256 -c \
  && mkdir -p ~/.local/bin \
  && chmod +x "$f" \
  && mv "$f" ~/.local/bin/reportmd
```

チェックサムが一致したとき（「OK」と出たとき）だけ、`~/.local/bin/reportmd` に置きます。一致しないときや、ファイルが見つからないときは、そこで止まります。`shasum` がない Linux では、`shasum -a 256 -c` を `sha256sum -c` に替えてください。

`SHA256SUMS` には全部のファイルが載っているので、`grep` で自分がダウンロードしたものの行だけを渡します（そのまま `sha256sum -c SHA256SUMS` とすると、ダウンロードしていないファイルが見つからないと言われて失敗します。`--ignore-missing` を付けても同じことができます）。

`~/.local/bin` が PATH に入っていなければ、加えます（Ubuntu は、ログインし直すと自動で入ります。macOS の既定のシェル zsh では `echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zprofile` を実行して、端末を開き直します）。

macOS では、ダウンロードしたファイルに付く隔離の印のため、初回は「開発元を確認できない」と止められます。`xattr -d com.apple.quarantine ~/.local/bin/reportmd` で外してください。

Windows では、PowerShell で次を実行します。チェックサムを確かめて、`%LOCALAPPDATA%\Programs\reportmd\reportmd.exe` に置き、そのフォルダを自分の PATH に加えます。PATH の変更は、開き直した PowerShell や VS Code から有効になります。

```powershell
$v = '0.23.2'
$f = "reportmd-$v-windows-amd64.exe"
$want = ((Select-String -Path SHA256SUMS -SimpleMatch " $f").Line -split ' ')[0]
if ((Get-FileHash $f).Hash -ne $want) { throw "チェックサムが一致しません: $f" }
$dir = "$env:LOCALAPPDATA\Programs\reportmd"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force $f "$dir\reportmd.exe"
$path = [Environment]::GetEnvironmentVariable('Path', 'User')
if (";$path;" -notlike "*;$dir;*") {
  [Environment]::SetEnvironmentVariable('Path', (@($path, $dir) | Where-Object { $_ }) -join ';', 'User')
}
```

## ソースからインストール

Go 1.22 以上が必要です。リポジトリを取ってきて、そのフォルダで実行します。

```bash
git clone https://github.com/stervan-0/reportmd.git
cd reportmd
make install
```

`~/.local/bin/reportmd` に入ります。場所は `make install PREFIX=/usr/local` のように変えられます。

そのほかに、次のコマンドがあります。

- `make uninstall`：取り除きます（監視で使うキャッシュ `~/.cache/reportmd` も消します）。`make install` で `PREFIX` を指定した場合は、同じ `PREFIX` を指定します。
- `make dist`：Linux・macOS・Windows 向けの実行ファイルを `dist/` に作ります。

`make install` は Linux・macOS（WSL を含む）向けです。Windows の PowerShell では動きません。Windows では、上の[ダウンロード](#ダウンロード)の実行ファイルを使うか、WSL の中で `make install` するか、[Docker](docker.md) を使ってください。

## 確かめる

```bash
reportmd doctor
```

「PDF を生成する準備ができています」と出れば、揃っています。`[NG]` の行があれば、そこに書かれたものを入れてください。

フォントだけが足りないときは、手元のフォントを使うこともできます。`reportmd fonts` に出る名前を、レポートのフォルダの `setting.json` に書きます。本文は `font.main`、コードは `font.mono`、見出しは `heading.font` です。

```json
{
  "font": { "main": "Yu Mincho" },
  "heading": { "font": "Yu Gothic" }
}
```

`reportmd doctor` は、指定しなければ既定のフォントを調べます。設定に書いたフォントを調べるときは、設定ファイルを指定します。

```bash
reportmd doctor -c setting.json
```

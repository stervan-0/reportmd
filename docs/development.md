# 開発

```bash
make build     # ./reportmd を作る
make test      # go vet と go test
```

リリースは、Version を上げたコミットを main に入れてから、GitHub Actions のワークフロー（`.github/workflows/release.yml`）で作ります。全 OS 向けの実行ファイル・`.vsix`・`SHA256SUMS` が Releases に置かれます。始め方は次の2つです。

- **Actions のタブから**：release を選び、「Run workflow」を押します（ブランチは `main` のまま）。タグの欄が空なら、`internal/cli/cli.go` の Version から `v0.23.0` のようなタグにします。そのタグがまだなければ、ビルドとテストがすべて通ったあとで、実行した時点の `main` のコミットにタグを作ります（途中で失敗したら、タグは作りません）。既にあるタグを書くと、そのタグで作り直します（このワークフローを加えた後のタグ、v0.23.0 以降に限ります）。
- **タグの push で**：

  ```bash
  git tag v0.23.0
  git push origin v0.23.0
  ```

どちらでも、タグと `internal/cli/cli.go` の Version が違うと止まります。版に `-` が入るタグ（`v0.24.0-rc.1` など）は、試験版（pre-release）として置かれ、Latest にはなりません。

PDF の生成が必要なテストは、Pandoc・XeLaTeX・既定のフォントが揃っていない環境では飛ばされます。`internal/build/testdata` には Ruby 版が生成したプリアンブルがあり、Go 版の出力が一致することを確かめています。

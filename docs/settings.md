# 設定

用紙・余白・フォント・文字サイズ・行間・見出し・キャプション・表の書式・数式の番号・コードブロックの書式・参考文献・表紙のレイアウトを JSON で指定します。書かなかった項目は [internal/config/default.json](../internal/config/default.json) の値になります。項目の一覧は[仕様書](spec.md#7-設定ファイル)の7章を参照してください。`reportmd init` で作られる `setting.json` には、すべての項目が既定値で書かれています。

```json
{
  "page": { "margin": { "top": "30mm" } },
  "text": { "font_size": "11pt", "paragraph_indent": 0 }
}
```

`setting.json` はどの出力形式にも使う共通の設定です。同じ場所に形式ごとの設定ファイルを置くと、その形式の出力だけ設定を変えられます。

| ファイル | 内容 |
| --- | --- |
| `setting.pdf.json`・`setting.html.json`・`setting.docx.json` | `setting.json` と同じ項目。書いた項目だけ、その形式で上書きします（例：Word だけ `{"font": {"main": "Yu Mincho"}}`） |
| `setting.pptx.json` | PowerPoint のスライドの題名（フォント・太字・文字サイズ・色・下線）と本文の文字サイズ。既定値は [internal/config/default.pptx.json](../internal/config/default.pptx.json) |

## 表の書式

表は、既定では三線表（上端と下端に 0.8pt、見出し行の下に太い 1.2pt の線、縦線なし）になります。`table` で細かく変えられます。

```json
{
  "table": {
    "position": "center",
    "width": "auto",
    "font_size": "9pt",
    "row_spacing": 1.3,
    "cell_padding": "6pt",
    "header": { "bold": true, "align": "center" },
    "rules": {
      "top": "0.8pt", "header": "1.2pt", "bottom": "0.8pt",
      "rows": false, "vertical": false, "sides": false
    }
  }
}
```

| 項目 | 意味 |
| --- | --- |
| `position` | 表の配置（`"center"` / `"left"`） |
| `width` | `"auto"`（内容に合わせる）/ `"full"`（本文幅いっぱい） |
| `font_size` | 表の中の文字サイズ（`null` なら本文と同じ） |
| `row_spacing` | 行の高さ（倍率） |
| `cell_padding` | セルの左右の余白 |
| `header.bold` / `header.align` | 見出し行の太字と揃え（`"column"` なら列の揃えに従う） |
| `rules.*` | 各罫線の太さ。`false` で線を引かない（`top` 上端、`header` 見出しの下、`bottom` 下端、`rows` 行の間、`vertical` 列の間、`sides` 左右の端） |

## コードブロックの書式

```json
{
  "code": {
    "font_size": "9pt",
    "line_spacing": 1.2,
    "background": "F5F5F5",
    "border": "0.4pt",
    "highlight": true
  }
}
```

| 項目 | 意味 |
| --- | --- |
| `font_size` | コードの文字サイズ（`null` なら本文と同じ） |
| `line_spacing` | コードの行間（倍率。本文の行間とは別） |
| `background` | 背景の色（16進数6桁。文中のコードには、この色を少し濃くした背景を付ける）。`false` で背景なし |
| `border` | 枠の線の太さ。`false` で枠なし |
| `highlight` | 言語名を書いたコードに構文の色を付けるか |

## 表紙のレイアウト

`cover.layout` に、表紙の項目を上から順に並べます。文字の中の `{名前}` には、フロントマターの `cover` の値（`{title}` と `{author}` はフロントマターの `title`・`author`）が入ります。差し込む値がどれも空の行は出しません。

```json
{
  "cover": {
    "layout": [
      { "space": "30mm" },
      { "text": "第 {回} 回 {科目} レポート", "size": "14pt" },
      { "space": "10mm" },
      { "text": "{title}", "size": "28pt", "bold": true },
      { "space": "fill" },
      { "fields": [["学籍番号", "{学籍番号}"], ["氏名", "{author}"]], "align": "right", "size": "12pt" }
    ]
  }
}
```

| 項目 | 意味 |
| --- | --- |
| `text` | 1行の文字。`{名前}` で値を差し込む（文字の `{` `}` は `{{` `}}` と書く） |
| `space` | 縦の空き（`"20mm"` など）。`"fill"` は残りの空きを埋める（複数あれば等分） |
| `fields` | `["項目名", "値"]` の組の配列。項目名をそろえた表にする。値が空の行は出さない |
| `align` | 揃え（`"center"`（既定）/ `"left"` / `"right"`） |
| `size` | 文字サイズ（`"6pt"`〜`"72pt"`。既定は本文と同じ） |
| `bold` | 太字にするか（既定は `false`） |

1つの項目には、`text`・`space`・`fields` のどれか1つを書きます。レイアウトで使っていない `cover` の値があれば、書き間違いに気付けるよう警告を出します。

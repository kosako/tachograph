# tachograph

日本語 | [English](README.en.md)

[![npm](https://img.shields.io/npm/v/tachograph)](https://www.npmjs.com/package/tachograph)
[![release](https://img.shields.io/github/v/release/kosako/tachograph)](https://github.com/kosako/tachograph/releases)
[![license](https://img.shields.io/github/license/kosako/tachograph)](LICENSE)

> コーディングエージェントのためのコンパクトな計器盤。

`tacho` は、AIコーディングエージェントの稼働状況と残り枠を「パッと見」で把握するためのCLIです:

- セッションごとの現在使用モデル
- レートリミットの残量(5時間枠 / 週次枠)とリセット時刻
- コンテキストウィンドウ使用率
- 推定コスト / トークン(現セッション・当日合計。日ごとの一覧は `tacho daily`)

対応エージェント: **Claude Code** / **Codex CLI**

## はじめかた

```sh
npm install -g --allow-scripts=tachograph tachograph
```

次のコマンドで Claude Code の `statusLine` を設定します。Codex だけを使う場合は、設定と再起動を省いて最後の `tacho` を実行してください。

```sh
tacho setup claude --write
```

Claude Code を再起動します。サブスクリプションで使っている場合は、再起動後に Claude Code が一度応答すると残量が表示されます。

```sh
tacho
```

## なぜ "tachograph"?

タコグラフは、トラックに搭載が義務付けられた、運転時間・休憩義務・運転再開可能時刻を記録する計器です。このツールがコーディングエージェントに対してやることはまさにそれです — レートリミット枠をどれだけ使ったか、いつリセットされるか、いま何が動いているかを記録・表示します。

## 設計原則

1. **計器であって観測基盤ではない。** ログ蓄積・ダッシュボードは作らない。「パッと見」に特化する(例外はコスト系の当日合計と、既存ログから再計算する日次一覧(`tacho daily` と SwiftBar の直近 7 日表示)のみ。tacho 自身は履歴を保存しない。SwiftBar 用の `daily-history.json` はログから作り直せる派生キャッシュ)
2. **コレクタ(収集)とレンダラ(表示)の分離。** コアは統一スキーマのJSON(`tacho status --json`)を出力し、表示先はプラガブル
3. **常駐デーモンなし。** オンデマンド収集+ファイルキャッシュのみ
4. **薄く作る。** エージェントが既にディスクへ書いているデータを読むだけ

## インストール

一番簡単なのは **npm** です(Go不要。各OS向けの事前ビルドバイナリを取得し、`tacho` は自動でPATHに通ります):

```sh
npm install -g --allow-scripts=tachograph tachograph
```

postinstall でGitHubリリースから該当プラットフォームのバイナリ(macOS / Linux / Windows の x64・arm64)を取得します。`--allow-scripts=tachograph` は、この postinstall の実行を許可する指定です。npm 12 からは許可の無い postinstall が実行されないので、付けずに入れると、npm は成功で終わるのにバイナリが入らず、`tacho` は動きません。

プロキシが必要な場合は、`npm install` に環境変数 `HTTPS_PROXY` と `NODE_USE_ENV_PROXY=1` を渡します([コマンド例](npm/README.md))。`.npmrc` の `https-proxy` だけでは本体を取得できません。`NODE_USE_ENV_PROXY` は Node.js 22 系の 22.21.0 以降と 24 以降で使えます。古い版では下記の GitHub Releases から手動で導入してください。

対応バイナリが無い環境や、Goユーザは `go install` でもどうぞ:

```sh
go install github.com/kosako/tachograph/cmd/tacho@latest
```

npm も Go も使わない場合は、[GitHub Releases](https://github.com/kosako/tachograph/releases) から環境に合ったアーカイブ(`tachograph_<os>_<arch>.tar.gz`、Windows は `.zip`)を取得し、中の `tacho` を PATH の通った場所に置いても使えます。

### PATHを通す(go install の場合)

> npm で入れた場合は不要です(`tacho` は自動でPATHに入ります)。

`go install` はバイナリを `$(go env GOPATH)/bin`(既定 `~/go/bin`)に置きます(`GOBIN` が設定されていればそちら。mise などのバージョン管理ツールが設定していることがあるので、`go env GOBIN` が空でなければ、以下の `$(go env GOPATH)/bin` はその値に読み替えてください)。ここがPATHに通っていないと `tacho` で実行できません(Claude CodeのstatusLineも起動できず無言で失敗します)。

```sh
command -v tacho            # 出れば通っている。何も出なければ未通
go env GOPATH               # 入った場所(/bin がインストール先)
```

未通なら、シェルの設定に追記して通します:

```sh
# zsh(macOSの既定)
echo 'export PATH="$(go env GOPATH)/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc
# bash の場合は ~/.bashrc / ~/.bash_profile に同様に追記
```

PATHを通したくない場合は、`tacho` を絶対パス(例 `~/go/bin/tacho`)で呼べばそのまま使えます。Claude Codeの設定でも絶対パスを書けます(後述の `tacho setup claude` が正しい絶対パス入りのスニペットを出力します)。

### アップデート

npm で入れた場合は、再インストールで最新版に入れ替わります(同じ場所を上書きするので、statusLineやSwiftBarの設定はそのままでOK。ただし Node の版を切り替えた後は入る場所が変わるので、`tacho setup claude --write` をやり直してください。SwiftBar のプラグインを `tacho setup swiftbar --write` で置いている場合は、それもやり直します):

```sh
npm install -g --allow-scripts=tachograph tachograph@latest
tacho version    # 現在の版を確認(tacho doctor でも先頭に表示)
```

`go install` で入れた場合は、同じコマンドを再実行します(`$GOPATH/bin` の同じパスを上書きします):

```sh
go install github.com/kosako/tachograph/cmd/tacho@latest
```

バージョンを固定したい場合は、npm なら `tachograph@0.11.5`、go なら `@v0.11.5` のように指定します。`tacho version` はインストール時に埋め込んだ版(タグ)を表示します — タグ無しのローカルビルドはコミットベースの擬似バージョンになります。

### アンインストール

本体を先に削除すると、存在しない `tacho` を呼び出す設定が残るので、次の順に削除します。

1. Claude Code の `~/.claude/settings.json` (`CLAUDE_CONFIG_DIR` を設定している場合はその下の `settings.json`) から、`tacho` を呼び出す `statusLine` だけを削除します。
   以前の `statusLine` に戻す場合は、同じフォルダの `settings.json.bak` からその項目だけをコピーします。
   このバックアップには、tacho が最初に書き込む直前の設定全体が入っています。ファイルごと戻すと、その後に追加した設定が消えます。
   `tacho setup claude --write` をやり直したときのバックアップ (`settings.json.<日時>.bak`) もある場合は、戻したい時点のファイルからコピーします。
2. SwiftBar を使っている場合は、プラグインフォルダから `tacho.30s.sh` (名前を変えた場合はそのファイル) を削除します。
3. 設定も削除する場合は、先に `tacho config path` で `config.json` の場所を控えておきます。それから、インストール方法に応じて本体を削除します。
   - npm で入れた場合は `npm uninstall -g tachograph` を実行します。
   - `go install` で入れた場合は `$(go env GOPATH)/bin` (既定は `~/go/bin`) から `tacho` を削除します。`go env GOBIN` がパスを返す場合は、そちらから削除します。
   - アーカイブから入れた場合は、自分で置いた `tacho` を削除します。
4. 設定とキャッシュのフォルダは、中身を確認して不要なら削除します。
   - 設定フォルダは、手順 3 で控えた `config.json` がある場所です。自分で書いた設定やテンプレートのほか、SwiftBar プラグインのバックアップ (`swiftbar-plugin.bak` と `swiftbar-plugin.<日時>.bak`) が残っていることもあります。
   - キャッシュの場所は OS によって異なります。
     - macOS は `~/Library/Caches/tachograph`
     - Linux は `~/.cache/tachograph` (`XDG_CACHE_HOME` を設定していれば `$XDG_CACHE_HOME/tachograph`)
     - Windows は `%LocalAppData%\tachograph`

## 使い方

```sh
tacho                  # ワンショット表示(1エージェント=1行。結果は 30 秒キャッシュし、--no-cache で取り直す)
tacho watch -n 5       # 定期再描画
tacho status --json    # 統一スキーマJSON(docs/schema.md 参照)
tacho daily -days 30   # 日ごとの推定コスト / トークン(既定 30 日、ログから再計算)
tacho statusline       # Claude Code statusLineアダプタ(stdinのJSONを読む)
tacho setup claude     # Claude Code statusLine設定を出力/書き込み(--write)
tacho setup swiftbar   # SwiftBarプラグインを出力/設置(--write)
tacho doctor           # インストール先・データソース・キャッシュ・連携の診断(設定ファイルの知らない項目名や値も警告)
tacho version          # インストール済みの版を表示(tacho --version も可)
tacho config show|set  # 設定の表示 / 変更(~/.config/tachograph/config.json。show は知らない項目名や値も警告。statusline-preset などは後述)
tacho help             # コマンドの一覧(tacho -h / --help も可)
```

```
claude Fable 5              ctx 32%  5h ███░░░░░ 37% ↻10:30  wk █████░░░ 68% ↻17:00
codex  gpt-5.5        ⚠6h   ctx 13%  5h --%  wk ░░░░░░░░  2% ↻06/17
```

`⚠6h` は古いデータの印(数値は経過時間)で、その行は全体が薄く表示されます — stale な値は最終観測時点の残量で、その後のリセット(残量の回復)や別セッションでの消費は反映していません。stale 扱いになる閾値はツール別で、Claude は60分(約1時間)、Codex はライブ入力が無くリミット枠が数時間有効なため5時間です。時計が進んだ状態で書かれ、時刻が未来になっているログしか無いときも stale になり、`⚠` だけが付きます。行が stale でなくても、観測がこの閾値より古い 5h / weekly の枠は、その枠だけを薄く表示して観測からの経過時間(例: `⚠3h`)を付けます(行が stale のときは行頭の印に任せます)。リセット時刻を過ぎた枠は、終わった周期の値なので `--%` と表示します(今の周期の使用量は、次に観測するまで分かりません)。レートリミット枠の情報が無いとき(Bedrock上のClaude Codeのように枠が存在しないバックエンドなど)は、セッショントークン数と推定コスト(分かる場合)の表示に自動で切り替わります。Claude のレートリミットとコンテキスト% は statusLine 経由でしか取得できないため、statusLine を設定して Claude Code で一度動かすまで(直近 30 日にスナップショットが無いとき)は、サブスクリプションでも Claude の行はトランスクリプトから数えたセッショントークン数だけの表示になります(ctx は `--%`。statusLine は後述の `tacho setup claude` で設定できます)。トランスクリプトに記録された、使用量のある最後の応答から 60 分を超えると、行は stale になり、セッションのトークン数も出ません。

### Claude Code ステータスライン

一番簡単なのは tacho に設定させることです:

```sh
tacho setup claude --write   # ~/.claude/settings.json にマージ(statusLine の type と command だけ書き換え、他は保持。退避は下の説明のとおり)
tacho setup claude           # 貼り付け用スニペットを表示するだけ(自動編集しない)
```

`--write` は、既にある `statusLine` の `type` と `command` だけを書き換えます。`padding` や `refreshInterval` など、ほかの項目はそのまま残ります。`command` に自分で足した引数や、自作のスクリプトは引き継ぎません。

空でない既存の `settings.json` は、最初に `settings.json.bak` へ退避します。この退避は、やり直しても上書きしません。退避が無くても、`statusLine` がすでに tacho の書いた形なら作りません。やり直しで tacho の書いていないものが消えるときは、書き換える前の `settings.json` を残し、その場所を表示します。残す先は、`settings.json.bak` がまだ無ければそこ、内容の違う `settings.json.bak` があれば、同じフォルダの `settings.json.<UTC の YYYYmmddTHHMMSSZ>.bak` です。当たるのは、`command` に引数を足した、別のプログラムに替えた、相対パスで書いた、同じ名前の項目を 2 つ書いた、などの場合です。引数は、そのファイルから書き戻してください。tacho のパスだけが変わるときと、`settings.json.bak` と内容が同じときは、新しい退避を作りません。退避に失敗したときと、同じ名前のファイルが既にあるときは、`settings.json` を書き換えずに止まります。

空でない既存の `settings.json` を書き換えるとき、`--write` の退避先 `settings.json.bak` が通常のファイルでない(シンボリックリンクやディレクトリ)と、指す先に関わらず `settings.json` を書き換えずに止まります。退避のつもりのリンクが `settings.json` 自身を指していると、元の内容が残らないためです。退避先を別の場所へ動かしてから実行し直してください。逆に、`settings.json` が `settings.json.bak` を指すリンクのときも、退避した内容を上書きしないように止まります。

PATH 上の `tacho` が実行中のバイナリ自身であれば `tacho statusline`、そうでなければ(PATH 未通、または別のインストールが PATH にある場合)解決済みの絶対パスを自動で埋めます。npm で入れた場合も、statusLine の更新のたびに Node を起動しないよう、Node の版ごとのディレクトリにある実体の絶対パスを埋めます。Node の版を切り替えたり入れ直したりしたら `tacho setup claude --write` をやり直してください(statusLine が別の tacho を指したままだと `tacho doctor` が警告します)。手で書く場合は `~/.claude/settings.json`(`CLAUDE_CONFIG_DIR` を設定している場合はその下の `settings.json`。`--write` の書き込み先も同じ)に追加:

```json
{
  "statusLine": {
    "type": "command",
    "command": "tacho statusline",
    "padding": 0
  }
}
```

うまく動かないときは `tacho doctor` がバイナリの実パス・PATH疎通・各設定ファイル・データソースの鮮度・キャッシュ・SwiftBar連携・各ツールの現在の取得状態(ok / stale / エラー時の対処ヒント)・statusLineの設定状況を診断します。当日使ったモデルと、その単価に使った料金表の行も並べます。

Claude CodeはセッションJSON(モデル・コンテキスト・レートリミット)を `tacho statusline` にパイプし、tachoはそれにCodexの残量を合成して1行表示します。副作用として、呼び出しのときにClaudeのリミット情報をスナップショットに保存するため、別ターミナルの `tacho` / `tacho watch` でも直近のリミットが表示できます(last-known値として最大30日保持され、60分を超えると stale 表示になります。ctx / セッションのトークン・コストは「最後に使ったセッション」の値で、stale になると `--` になります。どれが最後かは、最後の応答と開始のうち新しい方で決めます。使っていないセッションが描き直されても、stale になるまでは替わりません。statusLine を通らない Claude(IDE・デスクトップ版・`claude -p` など)で作業中も、スナップショットが stale になるまではそのスナップショットを表示し、stale になったあとは transcript の方が新しければそちらのモデルとセッションを表示します。リミットは、どちらもサブスクリプションのものなら、まだリセットされていない枠だけを引き継ぎます)。提供元の手掛かりが `ANTHROPIC_API_KEY` だけで、リミットの枠も届いていないときは、入力の `context_window` に `current_usage` が無い(または null の)間は保存しません。最初の応答が返る前や `/compact` の直後などで、サブスクリプションかどうかがまだ分からないためです(条件の詳細は [docs/schema.md](docs/schema.md) の `backend`)。スナップショット(と 30 秒のキャッシュ)は観測したときの設定ディレクトリ(`CLAUDE_CONFIG_DIR` / `CODEX_HOME`、既定は `~/.claude` / `~/.codex`)に紐づき、別の設定ディレクトリに対して動かす tacho には使われません。

**現状の制約(Claude の残量の鮮度、#331)**: tacho が読める Claude の 5h / weekly は、Claude Code が statusLine に渡す値(Claude Code が API の応答で受け取った値)だけです。このため、この Mac の Claude Code が API を呼んでいない間は更新されず、Claude.ai・デスクトップアプリのチャット・別のマシンでの使用は、次にこの Mac の Claude Code が API を呼ぶまで反映されません。使っている間も、公式の表示(Claude Code の `/usage`、デスクトップアプリの設定画面)より遅れることがあります(1 ポイントの差が約 20 分続いた例があります)。観測が古い値には、SwiftBar で `⚠` が付きます。

### ステータスラインのカスタマイズ

`~/.config/tachograph/statusline.tmpl` にテンプレート1行を置きます(または `tacho statusline --template '…'` でテンプレート文字列を直接渡します。ファイルのパスではありません)。

#### プリセット(まずはここから)

「こうしたい」に合う**プリセット**を選ぶだけでも始められます:

```sh
tacho config statusline-preset --list   # 一覧(名前・説明・テンプレ文字列)
tacho config statusline-preset moon      # 選んで statusline.tmpl に書き込み(既存のファイルは上書き)
```

| プリセット | 用途 | 例 |
|---|---|---|
| `bar` | デフォルト。コンテキスト+レートリミット(一番短い枠はゲージつき。Codex の枠も併記) | `Fable 5 ctx 8% · 5h █░░░░░ 24% ↻02:00 · wk 41% · codex 5h 24% wk 41%` |
| `minimal` | モデル+レートリミットの%だけ | `Fable 5 5h 24% · wk 41%` |
| `dial` | 1文字ダイヤルでコンパクト(`○◔◑◕●`) | `Fable 5 ctx 8% · 5h ◔ 24% ↻02:00 · wk ◑ · codex 5h ◔ wk ◑` |
| `moon` | 月齢ダイヤル(`🌑🌒🌓🌔🌕`) | `Fable 5 5h 🌒 24% · wk 🌓 · codex 5h 🌒 wk 🌓` |
| `cost` | モデル+コンテキスト+一番短い枠のリミット+現セッションのトークン/コスト | `Fable 5 ctx 8% · 5h 24% · 989k $0.05` |
| `cwd` | 作業ディレクトリ+モデル+コンテキスト+一番短い枠のゲージ | `myproj · Fable 5 ctx 8% · 5h █░░░░░ 24%` |

どのプリセットも、ツールが報告している枠だけを表示します。例は 5h と週次の両方があるときの表示です。週次だけのときは、`minimal` なら `Fable 5 wk 41%` になり、5h の報告が戻れば 5h も表示します。以前の版で書き込んだ `statusline.tmpl` は書き換えません。新しい表示に替えるには、`tacho config statusline-preset` で選び直してください。

手で組みたい場合は [`contrib/statusline.tmpl.example`](contrib/statusline.tmpl.example) を `~/.config/tachograph/statusline.tmpl` にコピーし、好きな1行のコメントを外してください(`#` で始まる行と空行は無視され、最初の有効行がテンプレートになります)。

#### プレースホルダ

プレースホルダは `{tool.field}` 形式(`tool` = `claude` | `codex`):

| field | 表示 |
|---|---|
| `model` | モデル表示名(`Fable 5`、`gpt-5.5`) |
| `effort` | reasoning effort、`⚡xhi `(`low`/`med`/`high`/`xhi`/`max`、印+末尾スペース。Claudeのみ、非対応モデルでは空) |
| `ctx` | コンテキスト使用率、`8%`。Claude Code 2.1.336 以降のローカルセッションで自動 compact が有効なら、自動 compact までの枠に対する入力トークンの割合です(無効時や 2.1.336 より前は `context_window_size` が分母)。Codex では直近の応答で使った総トークン数(入力と出力)をモデルのコンテキストウィンドウサイズで割るため、計算方法が違う Codex の画面とは少しずれることがあります |
| `5h.pct` / `wk.pct` | 5時間枠 / 週次枠のリミット**残量**(残り割合)、`76%`。`limits.display: used` なら使用率 |
| `5h.bar:8` / `wk.bar:8` | 指定幅の残量ゲージ(`:幅` 省略時は 8。使うほど減る。`used` なら使うほど増える。データ無しは幅を保った破線 `┄┄┄┄┄┄┄┄` で、残量 0% の `░░░░░░░░` と見分けられる)、`██████░░` |
| `5h.dial` / `wk.dial` | 1文字の残量ダイヤル、`○◔◑◕●`(● = 全部残っている。`used` なら ● = 使い切り。データ無しは `◌`) |
| `5h.moon` / `wk.moon` | 大きめの月齢残量ダイヤル、`🌑🌒🌓🌔🌕`(🌕 = 全部残っている。`used` なら 🌕 = 使い切り。絵文字のため色分け対象外。データ無しは `◌`) |
| `5h.resets` / `wk.resets` | リセット時刻、`↻02:00`(24時間以内)または `↻06/15`(それ以外) |
| `limits` / `limits.first` / `limits.rest` | ツールが報告している枠だけを、短い順に枠の名前つきで並べる、`5h 76% wk 59%`(下の「報告のある枠だけを並べる」) |
| `tokens` / `tokens.session` | **現セッション**のトークン、`989k`(Claude は、そのセッションの subagents / workflows も含む) |
| `tokens.session.today` | **現セッションの当日分**トークン(Claudeのみ)、`68k` |
| `tokens.all` | **当日の全セッション合計**トークン、`12.7M/d`(`/d`=当日合計) |
| `cost` / `cost.session` | **現セッション**の推定コスト、`$0.05`(Claude は Claude Code が statusline に渡す推定値。Codex は料金表から tacho が概算し、セッションの累積トークンを現在のモデルの単価で換算) |
| `cost.session.today` | **現セッションの当日分**推定コスト(Claudeのみ)、`$1.84` |
| `cost.all` | **当日の全セッション**推定コスト(料金表ベース・概算)、`$1.20/d` |
| `plan` | プラン名(`prolite` 等。Codex の `rate_limits.plan_type` 由来で、Claude では常に `--`) |
| `credits` | クレジット残高(Codex の `rate_limits.credits` の `balance` 由来。Claude、クレジットの無いプラン、無制限のときは `--`)、`23.5` |
| `cwd` | 作業ディレクトリ(basename) |
| `stale` | 60分超で `⚠1h `(印+経過時間)、それ以外は空(Codexはライブ入力が無く、リミット枠が数時間有効なため5時間超で stale。statusline の Claude は Claude Code から毎回受け取る値なので `{claude.stale}` は通常空) |
| `age` | データの経過時間、`42s` / `5m` / `1h` / `3d` |

`{claude.week.pct}` のように、小文字・数字・`.` だけで書かれていて tacho が知らない名前は、データが無いときと同じ `--` になります。`statusline.tmpl` にそのような名前があれば、`tacho doctor` が知らせます。大文字や `_` を含む名前はプレースホルダとして扱わず、書いた文字のまま表示します(`tacho doctor` は知らせません)。

`tokens` 系はどのスコープも**課金対象トークン**(input + cache write + cache read + output)で、`cost` と同じ分母です(v0.5.0 以降。以前の `tokens.all` / `tokens.session.today` は cache read を除いた「新規トークン」でした)。`*.session.today` はClaudeのみです(tacho は Codex の現セッションの当日分を集計しないため、Codex では `--`)。

ステータスラインでは、`*.session.today` は描画のたびに数えますが、`tokens.all` / `cost.all` は SwiftBar や `tacho` と共有するキャッシュの値で、保存から最大 30 秒の間は同じ値を使います。Claude Code は、動きが無い間はステータスラインをあまり描き直さない(リセット時刻の通過やプロンプトキャッシュの期限などでは描き直します)ので、その値は次に描き直されるまで残ります。そのため、両方を並べると、一部であるはずの `*.session.today` が合計を上回って見えることがあります。最新の当日合計は `tacho status --json --no-cache` の `daily` で分かります。

`limits` は、報告のある枠だけを並べます。`5h.pct` や `wk.pct` は、ツールがその枠を報告していないと `--` になります。`limits` なら、報告の無い枠は場所を取らず、報告が戻れば自動で現れます。

| 書き方 | 両方の枠があるとき | 週次だけのとき | 枠が無いとき |
|---|---|---|---|
| `{claude.limits}` | `5h 76% wk 59%` | `wk 59%` | `--` |
| `{claude.limits.bar.pct:4}` | `5h ███░ 76% wk ██░░ 59%` | `wk ██░░ 59%` | `--` |
| `{claude.limits.first}`(一番短い枠だけ) | `5h 76%` | `wk 59%` | `--` |
| `{claude.limits.rest}`(残りの枠) | ` · wk 59%` | (空) | (空) |

- 後ろに `pct` / `bar` / `dial` / `moon` / `resets` を `.` でつなぐと、枠ごとにその順で並べます(例: `{claude.limits.dial.pct.resets}`)。何も書かなければ `pct` です。`:幅` は `bar` に効きます
- `limits.rest` は枠ごとに前へ ` · ` を付けるので、`{claude.limits.first.bar.pct:6}{claude.limits.rest}` のように、間を空けずに続けて書きます
- 値の無い枠と、リセット時刻を過ぎた枠は、`5h --` のように名前と `--` だけになります
- statusline の Claude の枠には、以前の呼び出しで受け取った枠も入ります。Claude Code が送ってこなくなった枠も、リセット時刻までは前の値で並びます(今のセッションと保存された値が、どちらもサブスクリプションのものであるときだけ)

欠損値は `--` で表示されます。リセット時刻を過ぎた 5h / 週次の枠(終わった周期の値)も、パーセントとリセット時刻は `--`、ゲージとダイヤルはデータ無しの表示になります。観測が古い枠(観測がツールの stale 閾値より前か、ツールの行が stale のとき)の値は薄く表示し、枠ごとに `⚠` を 1 つ付けます(例: `41%⚠`)。`⚠` はテンプレートにあるその枠の最初のパーセントの後ろに付き、パーセントが無いときは最初のゲージかダイヤルの後ろに付きます。行が stale で、テンプレートにそのツールの `stale`(`{claude.stale}` / `{codex.stale}`)があるときは、その印に任せて、値には `⚠` を付けず、色も通常の使用率の色のままにします。5h / 週次のパーセントとゲージは既定で**残量**(残り割合)を表示し、色分けは使用率基準(使用 <50% 緑 / ≥50% 黄 / ≥80% 赤)です。`tacho config set limits.display used` で**使用率**表示に切り替えられます(ゲージは使うほど増え、色分けはそのまま。`remaining` で既定の残量表示に戻ります)。`ctx` はコンテキストの使用率のままです。`--no-color` または `NO_COLOR` で無効化できます。

### macOSメニューバー(SwiftBar)

どのエージェントが動いていても(何も動いていなくても)常時見える表示面として、[SwiftBar](https://github.com/swiftbar/SwiftBar) プラグインを同梱しています。メニューバーにはツールごとのタコメーター(ロゴの周りのリングが既定では 5h 枠の残量を示し、使うほど時計回りに減っていく燃料計。使用率表示に切り替えると使うほど溜まる。後述の「指標」で weekly 枠にも切り替え可)、クリックで各ツールの詳細が出ます。リングは使用率で緑/黄/赤(古い値はグレー)。表示している 5h / weekly の値が古いとき — その枠の観測がツールの stale 閾値(Claude 60 分 / Codex 5 時間)より前か、ツールの行が stale のとき — は、リングがグレーになり、数字や月齢テキストには `⚠` が付きます(例: `C 8%⚠`)。表示している枠のリセット時刻を過ぎたときは、終わった周期の値なので、リングは値を出さず、数字は `--`、月齢テキストは `◌` になります(別の枠には切り替えません)。ドロップダウンのその枠の行も `--` です。ドロップダウンでは、行が stale のときの各ツールの見出し(`⚠` + 経過時間)に加えて、観測が古い枠の行も薄く表示し、観測からの経過時間(例: `⚠3h`)を付けます。ロゴ/トラックは既定で白(ダークモードや壁紙で暗くなったメニューバー向け)。ライト背景のメニューバーなら `TACHO_APPEARANCE=light` で黒にできます。`TACHO_SWIFTBAR_TEXT=1` で月齢テキスト表示(`C🌔 X🌑`、既定の残量表示では満月 = 全部残っている。使用率表示では満月 = 使い切り)にフォールバックできます。

| 数字表示・残量 | メーター表示・使用率 |
| --- | --- |
| <img src="assets/screenshots/swiftbar-number.png" alt="SwiftBarの数字表示(残量)とドロップダウン" height="720"> | <img src="assets/screenshots/swiftbar-meter.png" alt="SwiftBarのメーター表示(使用率)とドロップダウン" height="720"> |

```sh
brew install swiftbar          # 未導入なら(起動してプラグインフォルダを選んでおく)
tacho setup swiftbar --write   # プラグインフォルダに tacho.30s.sh を置く
```

`tacho setup swiftbar` は、この tacho を絶対パスで実行するプラグインを作ります(SwiftBar から起動されるプラグインにはシェルの PATH が効かないため)。`--write` を付けると SwiftBar の設定からプラグインフォルダを読んで書き込み、付けなければ標準出力に出すだけです。フォルダに tacho のプラグイン(`tacho.*.sh`)が既にあれば、名前を保ったまま置き換えます。tacho のプラグインが複数ある場合、`--write` は書き込まずに止まるので、1 つだけをプラグインフォルダの直下に残して実行し直してください。SwiftBar は下位のフォルダのプラグインも動かします。tacho のプラグインが下位のフォルダにあるときも、`--write` は書き込まずに場所を示して止まります。直下に移すか削除してから実行し直してください。シンボリックリンクは、移さずに直下に作り直します。ただし、直下と下位のプラグインが同じファイルに行き着き、少なくとも一方がシンボリックリンクのときは、合わせて 1 つとして扱い、今までどおりそのファイルを置き換えます。置き換える元のファイルが空でなく、書く内容と違うときは、最初に設定ディレクトリ(後述の CLI の設定と同じ場所で、`tacho config path` が出す `config.json` と同じディレクトリ)の `swiftbar-plugin.bak` に退避します。再実行時にその退避と内容が同じなら新しい退避は作りません。違う場合は、同じフォルダに `swiftbar-plugin.<UTC の YYYYmmddTHHMMSSZ>.bak` として残します。既存の退避は上書きしません。退避が要るとき(既存のプラグインが空でなく、書く内容と違うとき)に `swiftbar-plugin.bak` が通常のファイルでない(シンボリックリンクやディレクトリ)と、内容を比べる前に、プラグインを書き換えずに止まるので、別の場所へ動かしてから実行し直してください。tacho を移したり入れ直したりしたら(npm で入れた場合は Node のバージョンを切り替えたときも)、もう一度実行してください。プラグインの `exec` の行が実行する tacho が無い・実行できない・この tacho と別のインストールのときは、`tacho doctor` が警告します。確かめるのは tacho が書く形のプラグインだけです。PATH で探す `exec tacho swiftbar`、`export` の行のほかにコマンドを足したもの、`export` で `PATH`・`TACHO_` で始まる変数・`CLAUDE_CONFIG_DIR`・`CODEX_HOME` 以外を設定するものは確かめず、その旨の note を出します。手で置くなら `contrib/tacho.30s.sh` をプラグインフォルダにコピーして `chmod +x` します。ただしこのファイルが PATH に足すのは `/opt/homebrew/bin` と `~/go/bin` だけなので、それ以外の場所(`GOBIN`、nvm / mise 管理下の npm グローバルなど)に入れた tacho は見つかりません。

ファイル名の `30s` が更新間隔です(リネームで変更可)。キャッシュの有効期限も 30 秒なので、ほかに tacho が動いていなければ、表示と通知の判定に使う値は最大で約 60 秒前のものになります。実体は `tacho swiftbar` を呼ぶだけなので、出力を変えたければ tacho 側のレンダラを直します。

SwiftBar から起動されるプラグインにはシェルの設定(`~/.zshrc` など)が効かないことがあります。`TACHO_APPEARANCE` / `TACHO_SWIFTBAR_TEXT` はこのファイルの `exec` の前に書きます(例: `export TACHO_APPEARANCE=light`)。`CLAUDE_CONFIG_DIR` / `CODEX_HOME` / `TACHO_CONFIG_DIR` をシェルで変えている場合も、同じ値をここで `export` してください。`XDG_CONFIG_HOME` を使っている場合は、これをプラグインに書くと `tacho doctor` の検査対象から外れるので、`TACHO_CONFIG_DIR` に `tachograph` までの絶対パスを書きます。`tacho setup swiftbar --write` で置き直すと消えるので、退避したファイルから書き戻します。

#### 表示内容の設定

ドロップダウンには各ツールの全メトリクス(リミットの枠 / context / cost / tokens)が並びます。メニューバーはそのうち選んだ1つを表示します。選んだ 5h / weekly 枠をツールが報告していないとき(例: Codex の 5h 枠が無いとき)は、報告のある枠で代わりに表示します(数字表示では `X wk85%` のように枠名が付きます)。月齢テキスト表示(`TACHO_SWIFTBAR_TEXT=1`)も選んだ枠を描き、同じように代わりの枠へ切り替わります。ドロップダウンも、ツールが報告している枠だけを、短い順に並べます。5h と weekly 以外の長さの枠は `720h`(30 日)のように長さで、長さの分からない枠は `unknown` と出し、最後に置きます。値の無い枠とリセット時刻を過ぎた枠は `--` の行で出し、枠の報告が 1 つも無いとき(Bedrock など)は 5h と weekly の両方を `--` で出します。Claude の行が transcript に切り替わったとき(前述)は、リセット時刻を過ぎた枠を引き継ぎません。引き継いだ枠が片方だけならその行だけを出し、どちらも残らなければ両方を `--` で出します。

その下に**直近 7 日の cost/tokens**が 1 日 1 行で並びます(`09/17  C $150.76/179M  X $0.13/27k`)。値は `tacho daily` と同じ定義で、今日の行は上の cost / tokens 行と同じ値です(当日の使用がまだ無い日は、どちらも `$0.00` / `0`。当日合計が不明で、上の行が現セッション値に切り替わっているときだけ一致しません)。ログが見つからない(まだ使っていない)ツールの日は `$0.00` / `0` と数えるので、片方のツールだけを使っていても、下の合計が出ます。ツールごとに cost 上位 3 日は青で示します(重かった日を一瞥するため。cost が 0 / 不明の日は対象外)。最後の行(`7日計  C $812.40  X $31.07  計 $843.47`)は、その期間のツールごとの cost の合計と、表示中の全ツールの合計(`計`。ツールが 1 つだけのときは出しません)です。どれかの日が不明か、tokens があって cost が不明な日があると、その合計は `--` になります(`tacho daily` の total 行と同じ規則)。tokens は合計しません。昨日以前の行は、キャッシュに無い日だけを集計して(ふだんは日付が変わった後に昨日 1 日分。初回やキャッシュを作り直すときは昨日までの 6 日分をまとめて)`daily-history.json`(キャッシュ dir、`tacho doctor` で場所が分かります)に持ち、7 日より古い分は捨てます。日付が変わってから 10 分の間は、書き終わっていないログを拾うため、昨日をキャッシュに入れずに更新のたびに集計し直します。ログが読めずに不明だった日は 1 時間ごとに集計し直し、そのときはその日から昨日までをまとめて集計します。これはログから作り直せる派生キャッシュで、tacho のバイナリ(版)や `pricing.json`、読み取る設定ディレクトリ(`CLAUDE_CONFIG_DIR` / `CODEX_HOME`)が変わると作り直され、タイムゾーンが変わって日付の区切りが動いた日も集計し直されます。消しても次の更新で再生成されるだけです。

ドロップダウン下部の **Settings** サブメニューから、一覧から選ぶだけで切り替えられます(現在の選択に ✓ / ☑):

- **表示形式**: メーター(ゲージ)/ 数字(cost / tokens はゲージにできないため、メーターでも数字で表示)
- **指標**: 5h limit / weekly limit / cost / tokens(ラジオ選択。contextはセッションごとに変動が大きくメニューバー向きでないため除外。config.json に `context` などほかの値を手で書いた場合、メニューバーは `--` になり、`tacho doctor` / `tacho config show` が警告する)。cost / tokens は当日合計(`/d` 付き)で、当日合計が不明なときは現セッション値(`/d` なし)に切り替わる(ツールの行が stale なら、その値にも `⚠` が付く)
- **リミット表示**: 残量 / 使用率(5h / weekly などすべての枠の、パーセント・ゲージ・リングが示す値。ステータスラインや `tacho` にも同じ設定が効く。色分けは使用率基準のまま)
- **表示するツール**: Claude / Codex(チェックボックス)。メニューバー・ドロップダウン・通知に加え、`tacho` / `tacho watch` / `tacho daily` もこの設定で絞り込まれ、`tools` に書いた順に並ぶ。両方のチェックを外すと、この 3 つは表示の代わりに、理由と戻し方を標準エラーに出す。ステータスライン(テンプレートに書いたツールがそのまま出る。既定のテンプレートは Codex も含む)と `tacho status --json`(常に両ツール)には効かない
- **表示する項目**: リミット(5h / weekly)/ 直近 7 日(チェックボックス)。リミットを外すと、各ツールの枠の行(5h / weekly など)と「リミット表示」、指標の 5h / weekly をドロップダウンから消します。指標が 5h / weekly のままのときはメニューバーに cost を出します(設定値は書き換えないので、戻せば元の指標に戻ります)。Bedrock / Vertex / API キーのようにサブスクリプションの枠が無い環境向けです。ステータスライン・`tacho`・`tacho status --json`・残量通知には効きません。直近 7 日を外すと、その節が消え、履歴の集計も `daily-history.json` の読み書きもしません(`tacho daily` には効きません)

CLI でも設定できます(設定は `~/.config/tachograph/config.json`。`TACHO_CONFIG_DIR` を設定していればそのディレクトリ(指定したパスをそのまま使います)、そうでなく `XDG_CONFIG_HOME` を設定していれば `$XDG_CONFIG_HOME/tachograph/` の下になり、`statusline.tmpl` / `pricing.json` も同じ場所です。実際のパスは `tacho config path` で確認できます。`tacho config` の変更は、同時に走っても片方が失われないよう、`config.json` の隣の `config.json.lock` で 1 つずつ行います。`config.json` がリンクなら、リンク先の隣に、リンク先のファイル名に `.lock` を付けた名前で作ります):

```sh
tacho config show
tacho config set menubar.style number      # メーター→数字(meter / number)
tacho config set menubar.metric cost       # 使った金額を表示(limit_5h / limit_weekly / cost / tokens)
tacho config set limits.display used       # 5h / weekly を残量→使用率で表示(remaining / used)
tacho config set menubar.limits hide       # 5h / weekly をドロップダウンから消す(show / hide。Bedrock など枠が無い環境向け)
tacho config set menubar.history hide      # 直近 7 日をドロップダウンから消す(show / hide。履歴の集計もしない)
tacho config set tools codex               # Codexだけ表示(claude-code / codex をカンマ区切り、書いた順に表示)
```

`CLAUDE_CONFIG_DIR` を変えて並行して使う場合、Claude の残量を示すスナップショットは最後に保存した設定ディレクトリの分だけが残ります。もう一方では、そこで Claude Code が次に応答するまで残量が表示されません。`CLAUDE_CONFIG_DIR` か `CODEX_HOME` を切り替えると、tacho は切り替え先のログから履歴を再集計するので、SwiftBar ではどちらの設定でも直近 7 日分を表示できます。

`config.json`・Claude Code の `settings.json`・SwiftBar のプラグインが dotfiles などからの symlink なら、tacho(`tacho config set`・ドロップダウンの Settings・`tacho setup ... --write`)は link 先の file を書き換え、link はそのまま残します。link 先が見つからないときや、link 先の場所に書けないとき(読み取り専用の場所など)は、link も link 先の file もそのままで、エラーになります。

#### 残量の通知(既定オフ)

5h / weekly の残量が設定した % まで下がったら、macOS の通知で知らせます。常駐プロセスはなく、SwiftBar がプラグインを実行するたび(同梱の `tacho.30s.sh` なら 30 秒ごと)に便乗して判定するので、**SwiftBar でプラグインが動いているときだけ**通知されます(ステータスラインや `tacho` からは通知しません)。通知は SwiftBar のアプリ通知として届くので、macOS の通知設定で SwiftBar を許可しておいてください。

```sh
tacho config set notify.thresholds 50,30,10   # 残り 50% / 30% / 10% で通知
tacho config set notify.thresholds ""         # オフ(既定)
```

- 閾値は「残り %」(1〜99 の整数、複数可)。`limits.display` が使用率表示でも、閾値と通知文は残量で統一です
- 表示しているツール(`tools`)× 5h / weekly の全部に同じ閾値が効きます。通知文は `Claude weekly: 28% left · resets ↻09/20` のようにツールと枠を含みます
- 同じ (ツール, 枠, 閾値) は**リセット周期ごとに 1 回**だけ鳴ります。残量が閾値を上回るか、次の周期に入ってリセット時刻が変わると再び鳴るようになります(Codex は同じ周期のリセット時刻を数秒ずらして記録することがあるため、記録との差が 5 分以内なら同じ周期とみなします)。一度に複数の閾値を跨いだときは最も深い 1 つだけ鳴ります
- stale(古い)値からは鳴りません。ツールが stale のときだけでなく、観測が古い 5h / weekly(SwiftBar で ⚠ が付く枠)も同じで、その値では通知済みの記録も変えません。リセット時刻を過ぎた枠(終わった周期の値)も、観測が新しくても同じ扱いです。通知の送信に失敗した場合は次の更新で再試行します
- 通知済みの記録は `notify-state.json`(キャッシュ dir)に持ちます。消しても再び 1 回鳴るだけです。記録は設定ディレクトリ(`CLAUDE_CONFIG_DIR` / `CODEX_HOME`)ごとに分けて持つので、設定ディレクトリを切り替えたり、設定ディレクトリごとにプラグインを分けて同じキャッシュ dir を使ったりしても、それぞれの記録が保たれます

### コスト料金表(概算・上書き可)

メニューバー / ドロップダウンの `cost` / `tokens`(ステータスラインでは `cost.all` / `tokens.all`)は**当日の全セッション合計**です(`tokens` は cache read を含む課金対象トークンで、`cost` と同じ分母)。Claude Code は通常セッションに加え、その配下の subagents / workflows transcript も集計します。応答の途中で advisor(別のモデルへの相談)が呼ばれた分も、相談先のモデルの標準単価で数えます。

tacho は当日・日別のコストと Codex のセッションコストをモデル別の料金表(トークン×単価)から推定します。Claude のセッションコストには Claude Code が計算した値を使います。料金は正確ではなく目安なので、`~/.config/tachograph/pricing.json` で上書き・追加できます(単位はUSD/100万トークン):

```json
{
  "claude-fable": { "input": 10, "output": 50, "cache_read": 1, "cache_write": 12.5 },
  "gpt-5":        { "input": 1.25, "output": 10, "cache_read": 0.125, "cache_write": 1.25 }
}
```

Codex では cache write を 0 トークンとして計算するため、上の `gpt-5` のように OpenAI のモデルに `cache_write` を指定してもコストは変わりません。

指定したフィールドだけが組み込みの既定値に上書きされます(例: `input` だけ書けば他の単価は既定のまま。部分上書き)。料金表に無い**新規モデルID**は既定が無いため、未指定の単価は `0` になります(使用があって推定額が 0 の日は、日別のコストが `--` になります。`claude-fable-5-3` のように組み込みキーを延ばしたキーも同じで、`claude-fable` の単価は引き継がれません)。キーはモデルIDの前方一致(`claude-fable` は `claude-fable-5` 等にマッチ)。ただし数字で終わるキーは、モデルIDのその位置にさらに数字が続くときは一致しません(`claude-fable-5-2` は `claude-fable-5-20260801` に一致せず、その ID は `claude-fable` の単価になります)。**より長く一致するキーが優先される**ため、組み込みで専用の行を持つティア(`claude-fable-5-2` / `claude-mythos-5-2` / `claude-fable-5-1` / `claude-mythos-5-1` / `claude-opus-5-6` / `claude-opus-5-5` / `claude-sonnet-5-6` / `claude-sonnet-5-5` / `claude-sonnet-5` / `claude-haiku-5-5` など)を上書きするときは、そのキー自体を書いてください(`claude-fable` の上書きは `claude-fable-5-1` や `claude-fable-5-2` には効きません)。OpenAI も同じで、`gpt-5` の上書きは `gpt-5-mini` / `gpt-5-nano` / `gpt-5-pro` / `gpt-5.2` などの専用の行には効きません。Bedrock 形式の ID(`us.anthropic.claude-…` など)は、そのままではどのキーにも一致しないとき `[リージョン.]anthropic.` / `openai.` を外して照合し直します(`us.anthropic.claude-fable-5` のように接頭辞付きのキーを書けば、そのキーで始まる Bedrock の ID だけに効きます。これも新規モデルID扱いなので、4 つの単価をすべて書いてください)。Claude transcript が 1h cache write を記録している場合、input 単価の2倍として計算します(`cache_write` は 5 分キャッシュの単価で、1h cache write には使われません)。

長いプロンプトの割増は扱いません。たとえば Claude Haiku 5.5 は 10 万 token を超えるプロンプトで全項目が 5 倍になりますが、標準の単価で数えるので、その分は少なく出ます。

Claude 4.6 以降では、`inference_geo` が既定の `global` なら標準の単価です。`us` (US 限定の推論)の応答では、入力・出力・cache write・cache read の単価がすべて 1.1 倍になります。web search にはトークン料金とは別に 1,000 回あたり 10 ドルかかります。tacho はこの割増と検索料金を含めないため、どちらを使っても推定コストはその分少なく出ます。検索結果のトークンは入力として数えます。

Claude の fast mode(Fable 5.2 / Mythos 5.2 / Opus 5.6 / Opus 5.5 / Opus 5 / Opus 4.8)で処理された応答(transcript の usage の `speed` が `fast`)は、その model の単価(`pricing.json` で上書きしていればその値)の 4 項目すべてを 2 倍にして数えます(公式の fast mode の単価と同じ)。`/fast` を ON にしていても、実際に標準の速度で処理された応答は標準の単価です。ほかの model に `fast` が記録されていても、割増は推測せず標準の単価のまま数えます。料金表に無いモデルもトークン数の合計には含まれますが、コストは計算されず、コストの合計にも含まれません(使用があっても推定額が 0 の日、つまり価格付きモデルが一つも無い日や、使ったモデルの単価がすべて 0 の日は、コストは「不明」= `--` 表示)。当日使ったモデルがどの行の単価で数えられたかは、`tacho doctor` の `models used today` に `claude-opus-5-6 → claude-opus-5-6` の形で出ます。`no row` のモデルは、コストに入っていません。新しいモデルに、同じ系列の古い世代の行が当たっていることもここで分かります(正しい行かどうかの判定はしません)。`pricing.json` が読めない(JSON の構文エラー、数値を文字列で書くなどの型違い、負の単価)ときはファイル全体が無視され、組み込みの料金のままになります。構文エラー、型違い、負の単価は `tacho doctor` が知らせます。`inputs` のように単価の項目名を書き間違えると、その項目だけが無視されます。これも `tacho doctor` が知らせます。

### 日ごとのコスト / トークン(`tacho daily`)

「昨日どれくらい使ったか」「この 1 ヶ月の推移」を、ターミナルで一覧します。

```sh
tacho daily            # 直近 30 日
tacho daily -days 7    # 直近 7 日(1〜3660 日)
```

```
day         claude $  claude tokens  codex $  codex tokens  total $
2026-09-16   $138.28         126.9M    $0.14           21k  $138.42
2026-09-17   $150.76           179M    $0.13           27k  $150.89
2026-09-18    $46.08          23.9M    $0.00             0   $46.08
-------------------------------------------------------------------
total        $335.13         329.8M    $0.27           48k  $335.40

note: recomputed from the logs still on disk; days past Claude Code's transcript retention are under-reported.
```

- 値の定義は当日合計(`cost.all` / `tokens.all`、SwiftBar の `/d`)と同じです。今日の行は `tacho status` の `daily` と一致し、昨日の行は、昨日の時点で「今日」だった値をログから計算し直したものです。ただし、ツールが見つからない(`available: false`)か取得に失敗した(`error` が非 null)ときは、`tacho status` の `daily` は null になります。日次一覧の今日の行は、ログを読めればその値(ログが無ければ 0)、読めなければ `--` です。表示するツールは `tools` 設定に従います
- `tacho daily` は履歴を保存しません。対象期間の Claude Code の transcript と Codex のセッションログを毎回読み直すため、集計時間はログの量によります。表に出るのはディスクに残っているログの分だけで、Claude Code が保持期間を過ぎた transcript を削除した日は小さく出ます(脚注はその注意です)。長期保存や分析が要る場合は、別のツールに任せてください
- Codex は、最後の書き込みから約 7 日たったログを圧縮します。圧縮されたログ(`.jsonl.zst`)と、アーカイブしたスレッドのログ(`archived_sessions`)も数えます。どちらも当日合計・日次一覧・`tacho doctor` の `models used today`(今日使ったモデル)に入り、残量と、現在のセッションやそのモデルを調べるのには使いません
- `--` はそのツールのログが読めなかった(不明)印です。0 は「ログ上に使用が無い」を意味します。コストは、使用があっても推定額が 0 の日(価格付きモデルが一つも無い日や、使ったモデルの単価がすべて 0 の日)は `--`、使用が 0 の日は `$0.00` です。`total` 行は、不明な日を 1 日でも含むとそのツールの列が `--` に、コストが `--` の日を含むとコストが `--` になります

### Codex TUI

Codex自身のステータスラインはネイティブ設定です — TUIで `/statusline` を実行し、`model + five-hour-limit + weekly-limit` などを選んでください。tachographはCodex TUIの中には描画できません(する必要もありません)。Codexのセッションログを非侵襲に読んで、それ以外のあらゆる場所に表示します。

## どの版が反映される?

tachograph はローカルのログ(`~/.claude/projects`、`~/.codex/sessions`、`~/.codex/archived_sessions`。`CLAUDE_CONFIG_DIR` / `CODEX_HOME` を設定している場合はその配下の同じ名前のディレクトリ)を読みます。ターミナル/デスクトップ/IDE のどの版でも、そこに書き込むものは集計対象です。

| | トークン / コスト(当日) | レートリミット / コンテキスト |
|---|---|---|
| **Codex**(TUI / Desktop) | ✅ | ✅ |
| **Claude Code**(CLI / IDE) | ✅ | ✅ |
| **Claude Desktop** | ✅ | ⚠️ ターミナル併用が必要 |

- **Codex Desktop** は `~/.codex/sessions` に書くため、リミットも含めて完全に反映されます。
- **Claude Desktop** のトークン/コストは transcript に記録されるため当日合計に含まれます。ただし 5h/週次リミットとコンテキスト% は**ターミナル版の statusLine からのみ**取得できます(transcript にリミット情報が無いため)。レートリミットはアカウント共通なので、ターミナル版 Claude Code を時々でも使っていれば、デスクトップ分も合算された残量が表示されます。ターミナルを一切使わない場合、リミットは `--` になります(消費はされていても tacho からは見えない)。

## ライセンス

[MIT](LICENSE)

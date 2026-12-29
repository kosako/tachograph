# 統一JSONスキーマ v3.1

`tacho status --json` が出力する、コレクタ層とレンダラ層の境界となるスキーマ。
本ファイルが仕様の正本。Goの型定義は `internal/schema/schema.go`。

## 設計方針

- **キー集合は常に一定**: 値が取れないフィールドは省略せず `null` を出す。
  レンダラ側の分岐を「null チェック」に統一するため
- **縮退はスキーマで表現する**: レートリミットという概念が存在しないバックエンド
  (Bedrock等)では `limits: null` とし、代わりに `fallback` を主表示とする
- **時刻はすべて ISO 8601(RFC 3339)文字列**: Claude statusline / Codex が返す epoch 秒
  (`resets_at`)は変換して載せる。オフセットはローカルタイムゾーン

## トップレベル

```jsonc
{
  "schema_version": "3.1",
  "generated_at": "2026-06-12T21:00:00+09:00",  // この JSON を生成した時刻(stale もこの時刻で判定)。--no-cache なしでは最大 30 秒前のキャッシュを返すことがある(ローカルの日付が変わった後は、前の日のキャッシュを返さない、#552)
  "tools": [ /* ツールごとのエントリ。検出されないツールも available:false で常に載る */ ]
}
```

## ツールエントリ

以下の例は全キーを示すため、codex のエントリに Claude のみのフィールド(`session.transcript_path` / `session_today`)の値も入れている。
実際の codex エントリでは `session.transcript_path` はキーごと省略され、`session_today` は null になる。

```jsonc
{
  "tool": "codex",                    // "claude-code" | "codex"
  "available": true,                  // データソース(セッションファイル等)が見つかったか
  "error": null,                      // 取得失敗時 {"code": "...", "message": "..."}
  "stale": false,                     // 最終観測データが古いとき true(閾値はツール別: Claude transcript / snapshot 経路=60分 StaleAfterMinutes、Codex=5時間)
  "collected_at": "2026-05-24T22:40:28+09:00",  // データの実観測時刻(Claude transcript経路は、最後の usage 行の timestamp が最も新しい transcript のその行。file の mtime では選ばない、#437。エラーや中断のときに Claude Code が自分で書く、model が `<synthetic>` の行は数えない、#597。Codex は最後の利用可能な token_count イベント(制限到達時などに書かれる空の token_count は読み飛ばす)の timestamp で、リミットを別の token_count から取ったときは古い方。statusline 経由は受信時刻)。不明なら null
  "backend": "subscription",          // "subscription" | "api" | "bedrock" | "vertex" | "unknown"
  "plan": "prolite",                  // プラン名。不明なら null
  "model": {
    "id": "gpt-5.4-codex",
    "display_name": null,             // 表示名が別途取れる場合のみ
    "effort": null                    // reasoning effort(low|medium|high|xhigh|max)。Claude statusline経由のみ、非対応/不明は null
  },
  "session": {
    "id": "019e5933-...",
    "cwd": "/Users/example/dev/...",
    "context_window": 258400,
    "context_used_pct": 38.2,         // 算出不能なら null
    "tokens": {                       // セッション累計。算出不能なら null
      "input": 986913,
      "cached_input": 803712,
      "output": 2207,
      "total": 989120                 // input + output(input は cached_input を含む。Codex は total_token_usage.total_tokens をそのまま載せる)
    },
    "transcript_path": "/Users/example/.../<session>.jsonl"  // 任意。session_today算出に使用
  },
  "limits": [                         // 枠がないか値を取得できないときは null。枠の有無は backend で判定
    {
      "window": "5h",                 // "5h" | "weekly"。Codex がそれ以外の長さの枠を返すと "<N>h"(60分の倍数のとき)/ "<N>m"、長さが分からないと "unknown"
      "window_minutes": 300,          // 枠の長さ(分)。不明なら null(window は "unknown")
      "used_pct": 5.0,                // 使用率(残量ではない)
      "resets_at": "2026-06-13T02:00:58+09:00",  // 不明なら null
      "saved_resets": null,           // Codex「保存式リセット」用に予約。現状は常に null
      "observed_at": "2026-06-12T22:00:58+09:00",  // この枠の used_pct / resets_at を観測した時刻。不明なら null
      "projection": {                 // 最新の観測 1 点からの窓平均の外挿(履歴は持たない、#295)。キーは固定
        "method": "window_average",
        "elapsed_pct_at_observation": 20.0,  // 観測時点の窓の経過割合(%)
        "pace_pct_per_hour": 5.0,     // 窓平均のペース(パーセントポイント / 時間)
        "used_pct_at_reset": 25.0,    // reset 時点の予測使用率。上限で丸めない(100 超は超過見込み)
        "headroom_pct_at_reset": 75.0, // 100 − used_pct_at_reset(負なら超過見込み)
        "unavailable_reason": null    // 算出できなければ理由(下記)。算出できたときは null
      }
    }
  ],
  "credits": null,                    // クレジット残高。概念がない/無制限/不明なら null
  "fallback": {                       // limits が null のときレンダラが主表示に使う
    "session_tokens": 989120,
    "estimated_cost_usd": null
  },
  "daily": {                          // 当日(ローカル日付)の全セッション合計。ログの走査に失敗したとき(集計値が不明のとき)は null(0 と区別)
    "tokens": 12704565,               // 課金対象トークン = input + output(session.tokens.total と同じ尺度。2.0 で意味変更 #234)
    "input": 12504028,                // cache write / cache read を含む
    "cached_input": 11800000,         // input のうち cache read
    "output": 200537,
    "cost_usd": null                  // 料金表ベースの推定コスト。推定額が 0 のとき(料金表にあるモデルの使用が無いときなど)は null
  },
  "session_today": {                  // 現セッションの当日分のみ。Claudeのみ(Codexは累積記録のためnull)。内訳は daily と同じ
    "tokens": 68000,
    "input": 66000,
    "cached_input": 60000,
    "output": 2000,
    "cost_usd": 1.84
  }
}
```

## フィールド規約

| フィールド | 規約 |
|---|---|
| `available` | データソース自体の有無。`false` のときデータ由来の nullable フィールドはすべて null(`tool` / `available` / `stale` などの必須フィールドは除く)。Codex のログが圧縮されたものかアーカイブされたものだけのときは、`available: true`・`backend: "unknown"` で、`daily` 以外のデータ由来フィールドは null になる(#583) |
| `error` | 取得を試みて失敗したときのみ非null。`available:false`(未インストール等)はエラーではない。非null のときは `available: true`・`backend: "unknown"` で、他のデータ由来フィールド(`daily` / `session_today` を含む)はすべて null。`code` は現状 `home_dir` / `read_error`(両ツール)、`no_usage`(Claude)、`no_token_count`(Codex) |
| `stale` | `collected_at` が古いとき true。閾値はツール別: Claude(transcript経路・snapshot経路とも)=60分(`StaleAfterMinutes`)、Codex=5時間(ライブ入力が無くリミット枠が数時間有効なため)。レンダラは灰色表示などに使う。payload を受け取る statusline 以外の経路の Claude では、`session` / `fallback` / `session_today` は「最後に使ったセッション」(最後の応答か開始がいちばん新しいもの)の値で、stale になると null(不明)に落ちる(snapshot 経路・transcript 経路とも、#235)。使っていない session も statusline を描き直すので、snapshot の行が別の session のもので、stale でなく、そちらの方が後まで使われていれば、payload は `limits` だけを合わせて、ほかの値と `collected_at` は残す(#596)。どちらが後かは、transcript に記録された最後の API 応答と session の開始(`cost.total_duration_ms` から逆算)のうち新しい方で比べる。描き直しは応答が記録される前に走ることがあり、payload の `context_window.current_usage` の入力側の 3 項目(`input_tokens`・`cache_creation_input_tokens`・`cache_read_input_tokens`)が記録された最後の応答と違えば、応答の代わりに最後のメッセージ(user / assistant の行)の時刻を使う。出力だけが違うときと、3 項目がすべて 0 か null のとき(`/compact` の後など)は、記録された応答の時刻のまま。最初の応答がまだ無い session は開始の時刻だけで比べる。時刻か session ID が分からない session があるときと、同じ時刻のときは、payload を保存する。この時刻は snapshot のファイルにだけ持ち、`tacho status --json` には出さない。snapshot が stale のときは transcript 経路と比べ、transcript の方が新しければ(`collected_at` は秒の単位なので、同じ秒なら transcript が stale でないとき、#437)その `session` / `model` / `collected_at` を使い、snapshot の `limits` のうちリセット時刻を過ぎていない枠を持ち越す(どちらもサブスクリプションのときだけ、#263)。statusline の payload が snapshot の枠を引き継ぐときも同じ条件で、リセット時刻が未来の枠だけを引き継ぐ(#318)。引き継ぎは枠ごとで、payload に無い枠を補い、両方にある枠は `observed_at` が新しい方を残す(同時刻なら payload。アイドルな session が古い値で描き直しても、別の session が書いた新しい値を巻き戻さない、#330)。snapshot と 30 秒の TTL cache は観測した取得元(`CLAUDE_CONFIG_DIR` / `CODEX_HOME`、既定は `~/.claude` / `~/.codex`。絶対パスに解決して記録)に紐づき、別の取得元に対する実行では使わない(#321)。`collected_at` が、読んだ時点の時刻より 2 秒を超えて未来の snapshot(書いた後に時計を戻したとき)は使わず、`observed_at` か `limits_collected_at` が未来の枠も持ち越さない(#438)。集計に時間がかかっている間に別の session が保存した snapshot は、開始の後の時刻でも未来とみなさずに使う(#595)。ログの記録も同じ幅で判定し、読んだ時点の時刻より 2 秒を超えて未来の応答や `token_count` は、時刻の分かるほかの記録があれば使わない(#601)。大きなログの末尾で見つかったのが未来の記録だけのときは、今の記録を探すために手前まで読み足すことはせず、読んだ範囲の中で選ぶ(Codex がモデルなどを探して手前まで読んだときは、そこで見つけた今の記録を使う)。未来の記録しか無いときは、それを出したうえで true にする(`collected_at` は記録のままの未来の時刻)。Claude の `session` などは、上の規則のとおり null に落ちる。Codex で session の時刻が未来でなければ、未来の `limits` / `plan` / `credits` は、古すぎるものと同じく出さない。snapshot の `limits` / `model` / `plan` / `credits` は最大 30 日保持 |
| `backend` | 必須。リミット概念の有無の判定に使う(`bedrock`/`vertex`/`api` → `limits: null`) |
| `session.transcript_path` | 例外的に nil 時はキーごと省略(`omitempty`)。「キー集合は常に一定」原則の唯一の例外 |
| `observed_at` | その枠の `used_pct` / `resets_at` を観測した時刻。Claude の statusline の値は、Claude Code がその値を取った時刻の推定で、その session の transcript に記録された最後の API 応答(`<synthetic>` の行は除く、#597)と、session の開始(`cost.total_duration_ms` から逆算。起動時の取得)のうち新しい方。Claude Code は値を API 応答でしか更新しないが、statusline はリセット時刻の通過やプロンプトキャッシュの期限などでも描き直すため、アイドルな session が出した値は古い時刻になる(#330)。どちらも無い payload は `collected_at`。同じ秒の中の観測の順を保つため小数秒を含むことがある。snapshot から持ち越した枠(`stale` の項)は元の観測時刻のままで、tool の `collected_at` より古いことがある。Codex は limits を含む `token_count` の timestamp(usage の `collected_at` より新しいことがある) |
| `projection` | 最新の観測 1 点からの窓平均の外挿(#295)。D = `window_minutes`、R = `resets_at`、O = `observed_at`、U = `used_pct`、E = O − (R − D)(分)として、`elapsed_pct_at_observation` = 100 × E / D、`pace_pct_per_hour` = 60 × U / E、`used_pct_at_reset` = U × D / E(上限で丸めない)、`headroom_pct_at_reset` = 100 − `used_pct_at_reset`(負は超過見込み)。**前提**: 窓は R − D に始まり、その時点の使用率は 0(保存式リセット等でこの前提が崩れる枠は `unsupported_window`)。**参考値**: 「これまでの平均が続いた場合」の外挿で、精度は未検証。開始できる量の保証ではなく、別マシンの消費は次の観測まで反映されない。履歴の蓄積や曜日の学習はしない(設計原則 1 のまま)。0 は有効な結果、null は算出不能。算出不能のとき `pace_pct_per_hour` / `used_pct_at_reset` / `headroom_pct_at_reset` は揃って null で、`unavailable_reason` に最初に当たった理由: `missing_input`(U / R / D / O のどれかが無い)、`invalid_window`(D ≤ 0、E ≤ 0、または E > D)、`unsupported_window`(`saved_resets` が非 null)、`reset_passed`(R が `generated_at` 以前)、`stale`(O が tool の stale 閾値(Claude 60 分 / Codex 5 時間)より古い、または未来の時刻の記録から作った行のもの #601)。`elapsed_pct_at_observation` は窓自体が妥当なら残す。窓の経過が浅いときの閾値は持たない(値と経過割合を返し、採用条件は利用側)。`method` は常に `window_average` |
| `limits` | レートリミットの概念がないか、値を取得できていないときは null。概念の有無は `backend` で判定する。`window_minutes` の昇順(Claude は 5h → weekly。Codex は `rate_limits.primary` / `secondary` をサーバーの割り当て順ではなく長さで並べる、#268)。長さが分からない(`window_minutes` が null の)枠は最後(#600)。枠は配列の位置ではなく `window` / `window_minutes` で引く |
| `used_pct` | 「使った割合」(%)。ツールが報告した値をそのまま入れる(通常は 0–100 だが範囲外の補正はせず、0–100 に丸めるのは表示のときだけ)。ツールが値を報告しない枠(キー欠落 / null)は null のまま(0 とはみなさない、#322)。JSON はこの意味のまま。レンダラは既定で残量 `100 - used_pct` を表示し(`limits.display: used` で使用率)、色分けは `used_pct` 基準(#223 / #228) |
| `fallback` | `limits: null` のときの主表示(セッショントークン数+推定コスト)。値自体は `limits` の有無に関わらず取れる限り入る(`session_tokens` は `session.tokens.total` と同じ値) |
| `daily.tokens` / `session_today.tokens` | 課金対象トークン(`input` + `output`。`input` は cache write / cache read 込み)で、`session.tokens.total` および `cost_usd` と分母が同じ(#234)。`input` / `cached_input` / `output` の内訳を併せて持つ。Claude は、応答の途中で呼ばれた advisor の分(usage の `iterations` のうち `type` が `advisor_message` のもの。応答の最上位の usage には入っていない)も含む(#577)。ほかの `type` の iteration は足さない。Codex は、応答ごとの使用量の記録(`token_usage_record`)を足す。数え方と、`session.tokens` との違いは下の「Codex のトークン集計規約」(#584) |
| `daily.cost_usd` / `session_today.cost_usd` | 料金表に基づく推定値。両ツールで `cache_read` を使い、`cache_write` は Claude だけで使う。Claude transcript が `cache_creation.ephemeral_1h_input_tokens` を持つ場合、1h cache write は input 単価の2倍として計算。Claude の fast mode の応答(usage の `speed` が `fast`)は、Fable 5.2 / Mythos 5.2 / Opus 5.6 / Opus 5.5 / Opus 5 / Opus 4.8 に限り単価の 4 項目を 2 倍にして計算(#407、#484、#573)。Claude の advisor の分は、呼び出した応答の model や速度に関わらず、advisor の model の標準の単価で計算(#577)。Claude 4.6 以降で推論を US に限定した場合の割増(全項目 1.1 倍)と web search の料金(1,000 回あたり 10 ドル)は含めず、その分少なく出る。検索結果のトークンは入力に含める。Codex の daily は、応答ごとの記録の使用量を、その応答のモデルの単価で積算する。記録の無い分は、`token_count` イベント単位の累計の増分を、その時点の `turn_context.model` の単価で積算する(どちらもセッション内のモデル切替に追随する、#584)。Codex の `fallback.estimated_cost_usd`(session cost)は累積値しか持たないため「現在モデル × 全累積」の概算 |

## データソース対応表

| フィールド | claude-code | codex |
|---|---|---|
| `model` | statusline stdin JSON / transcripts の `message.model` | sessions JSONL `turn_context.payload.model` |
| `model.effort` | statusline `effort.level`(ライブ値、`/effort` 変更も反映。transcripts経路や非対応モデルでは null) | —(null) |
| `session.tokens` | 現セッションの transcript ツリー(本体 `<session>.jsonl` と、同名ディレクトリ配下の subagents / workflows transcript)の `message.usage` 集計(advisor の分を含む、#577)。`daily` / `session_today`、Claude Code が渡す cost と同じ範囲(3.0 から。2.0 までは本体 1 ファイルだけ、#262)。statusline 経路も `transcript_path` から集計。v2.1.132 以降の statusline `context_window.total_*` は現在コンテキスト量でありセッション累計ではないため使わない。本体の transcript が読めない / usage が無いとき、または配下の transcript のどれかが読めないときは null(一部だけの合計は出さない) | `token_count.payload.info.total_token_usage` |
| `session.context_window` | statusline `context_window.context_window_size`(transcripts経路では null) | `token_count.payload.info.model_context_window` |
| `session.context_used_pct` | statusline `context_window.used_percentage`(transcripts 経路では null)。Claude Code 2.1.336 以降のローカルセッションで自動 compact が有効なら、自動 compact までの枠に対する入力トークンの割合(無効時や 2.1.336 より前は `context_window_size` が分母)。分母が異なる場合、`context_window` に `context_used_pct` の割合を掛けても入力トークン数にはならない | `last_token_usage.total_tokens` ÷ `model_context_window` × 100(直近の応答で使った入力と出力の合計)。Codex の画面とは計算方法が違うため、値が少しずれることがある |
| `limits` | statusline `rate_limits.five_hour/seven_day`(transcript 自体からは取れない。snapshot が stale で transcript の方が新しいときは、条件を満たす snapshot の枠を持ち越す — `stale` の項を参照) | `token_count.payload.rate_limits.primary/secondary`。`rate_limits.limit_id` が `codex`(または無し)の token_count だけから取る(`premium` やモデル別の枠の token_count はアカウントの枠ではない)。`plan` / `credits` / `backend` も `codex` の token_count から取る。枠を持たず `plan_type` だけの token_count が後に続いたときは、枠は最後に枠を持っていた token_count から(`observed_at` もその時刻)、`plan` / `credits` / `backend` は新しい方から取る(#599) |
| `observed_at` | transcript に記録された最後の API 応答と session の開始のうち新しい方(どちらも無い payload は statusline の `collected_at`。snapshot から持ち越した枠は元の観測時刻、#330) | limits を含む `token_count` の timestamp |
| `projection` | 上の `limits` / `observed_at` から計算(両ツール共通。`projection` の項) | 同左 |
| `plan` | —(null、statusline JSONに含まれない) | `rate_limits.plan_type` |
| `backend` | 環境変数から判定: `CLAUDE_CODE_USE_BEDROCK` → `bedrock`、`CLAUDE_CODE_USE_FOUNDRY` / `CLAUDE_CODE_USE_ANTHROPIC_AWS` / `CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD` → `api`、`CLAUDE_CODE_USE_MANTLE` → `bedrock`、`CLAUDE_CODE_USE_VERTEX` → `vertex`、`ANTHROPIC_API_KEY` → `api`、いずれも無ければ `subscription`(先に書いたものを優先し、順番は Claude Code と同じ。`CLAUDE_CODE_USE_*` は Claude Code と同じ読み方で、`1` / `true` / `yes` / `on` だけを有効とみなす。大文字と小文字は区別しない、#598。`CLAUDE_CODE_USE_*` が有効なら、payload にレートリミット枠があっても `limits` は null。`ANTHROPIC_API_KEY` だけで `api` と判定したときは、statusline 経路でレートリミット枠があれば `subscription`。枠が無くても、payload の `context_window.current_usage` が null か、無い間(セッションの最初の応答の前と `/compact` の直後)はその `api` の行を snapshot に保存せず、前の snapshot の枠を残す。`context_window` 自体が無い payload は保存する、#625。transcripts経路では tacho を実行したプロセスの環境変数を見る) | `rate_limits.plan_type` があれば `subscription`、無ければ `unknown` |
| `credits` | —(null) | `rate_limits.credits.balance`(文字列を数値にする。`has_credits` が true で `unlimited` が false のときだけ。それ以外は null。旧形式の数値の `credits` もそのまま読む、#267) |
| `fallback.estimated_cost_usd` | statusline `cost.total_cost_usd`(Claude Code 自身が算出した値で、tacho の料金表は使わない。transcripts経路では null) | 料金表 × `total_token_usage`(現在モデル × 全累積の概算) |

Claude Code のトークン集計規約: `input` は `input_tokens + cache_creation + cache_read`
の総和(Codexの「inputはcached含む」と意味を揃える)。`cached_input` は `cache_read` の総和。
この規約は `session.tokens` / `session_today` / `daily` で共通(2.0。集計範囲がそろったのは 3.0)。
いずれも同一レスポンスは `message.id` + `requestId` で重複を除いて1回だけ数える(content block ごとに usage を繰り返す行や、
resume / compaction でコピーされた行を二重計上しない)。`daily`・`session_today`・`tacho daily` の各日の値は、重複を
日ごとに除く。同じレスポンスの行が 0 時をまたいで 2 日に現れたときは、それぞれの日に 1 回ずつ数える(`tacho daily`
の各日の値が、集計する期間に依らず単日の `daily` と同じになる。期間の合計にはその分が両方の日から入る、#435)。
セッションの累計の `session.tokens` は日で分けず、そのレスポンスをセッションの全体で 1 回だけ数える。
`daily` は `projects` 配下の通常セッションに加え、同セッション配下の subagents / workflows
transcript も集計する。ログディレクトリの走査自体に失敗したとき(データ未生成の
「実在する 0」と区別できないとき)は `daily` を null にする(不明は null 原則)。`session_today` も現セッション transcript と、その同名セッション
ディレクトリ配下の subagents / workflows transcript を集計する(Claude の `session.tokens` も同じツリーを数え、`session_today` はその当日分)。ただし `session_today` は `daily` と違い、
不明と 0 を区別しない(読めない transcript は 0 として扱う)。`session.transcript_path` が無いとき
(Codex、stale な snapshot など)は null。

Codex のトークン集計規約: `daily` と `tacho daily` の各日の値は、応答ごとの使用量の記録(rollout の `token_usage_record` の `usage`)を、
記録の時刻の日に足す(#584)。同じ応答は、スレッドの ID と応答の ID で重複を除いて 1 回だけ数える。モデルは記録にあるものを使い、
無ければ直前の `turn_context`、それも無ければスレッドの前の応答のものにする。記録の無い応答(Codex 0.152 以前の rollout など)は、
累計(`total_token_usage`)の増分から、記録で数えた分を除いて足す。累計の増分は、次のように数える。

- fork・巻き戻し・subagent のスレッドの累計は、引き継いだ会話の分から始まることがある。その分は、元のスレッドの使用量なので数えない。
  元のスレッドの行が rollout に写されているときも同じ(スレッドを作る前に終わったか、前に始まって終わっていないターンを、写された行とみなす)
- 会話を前の時点に戻すと、累計も減る。そのときは、直前の応答の分(`last_token_usage`)を累計から引いた値を起点にして、増分を数える。
  `last_token_usage` に前の応答の値が残っているときは、代わりに最後の記録の分を引く。減る前に使った分は残す
- 同じスレッドの rollout が複数あり、同じ累計が繰り返されるときは、最初のものだけを数える
- ログの値だけでは区別できない応答は、少なく数えることがある。会話を戻した後の応答で累計が戻す前と同じ値になったときと、記録の無い応答の
  使用量が直前の圧縮の応答と同じときが当たる。引き継いだ累計が、スレッドの最初の応答より前にもう一度書かれると、元のスレッドの最後の応答を
  数えることがある

時刻を読めない記録と累計は、同じ rollout の直前の記録か累計の日に足す。直前に無ければ直後の日、どれも読めなければ rollout の開始日にする。

`session.tokens`(と、それを元にする `fallback`)は、Codex が書いた累計をそのまま載せるので、日ごとの値の合計と一致しないことがある。
fork などのスレッドでは、引き継いだ会話の分を含む。会話の圧縮(compaction)の応答は、累計には入らないことがあり、日ごとの値には入る。

Codex のトークン集計が読むログ: `daily` と `tacho daily` の各日の値は、`sessions` 配下の rollout(`.jsonl`)に加えて、
Codex が圧縮した rollout(`.jsonl.zst`)と、アーカイブしたスレッドの rollout(`archived_sessions`)も数える(#583)。
圧縮の途中などで `.jsonl` と `.jsonl.zst` が並んでいる rollout は、`.jsonl` の方を 1 回だけ数える。残量(`limits` / `credits`)・`plan`・
`model`・`session`・`fallback` は、`sessions` 配下の `.jsonl` だけから決める。圧縮された rollout を展開できないとき
(壊れている、途中で切れているなど)は、ほかの読めないログと同じく、値を不明(null)にする。

## バージョニング

- 後方互換の追加(フィールド追加)はマイナー更新: `0.1` → `0.2`
- 既存フィールドの意味変更・削除はメジャー更新とし、`schema_version` で判定可能にする

### 変更履歴

基準は初版 commit の v0.1(`credits` は初版から存在)。

- `3.1`: 追加(後方互換): `limits[].observed_at`、`limits[].projection`(窓平均のペースと reset 時点の予測、#295)
- `3.0`: Claude の `session.tokens` / `fallback.session_tokens` の意味変更(現セッションの transcript 本体 1 ファイル → 同名ディレクトリ配下の subagents / workflows transcript を含むツリー全体。`session_today` / `daily`、Claude Code が渡す cost と集計範囲をそろえ、「当日分 > 累計」が起きないようにした、#262)
- `2.0`: `daily.tokens` / `session_today.tokens` の意味変更(cache read を除いた「新規トークン」→ cache read を含む課金対象トークン、#234)。追加(後方互換): `daily.input` / `daily.cached_input` / `daily.output`(`session_today` も同じ)。意味変更: statusline 以外の経路で Claude が stale な snapshot から出るとき、`session` / `fallback` / `session_today` を null にする(従来は直近に観測した値のまま、#235)
- `1.0`: v0.1 のまま出荷されてきた追加と意味変更を版に反映
  - 追加(後方互換): `tool.daily`、`tool.session_today`、`session.transcript_path`、`model.effort`
  - 意味変更(メジャー要因): `stale` の閾値(15分 → Claude 60分 / Codex 5時間)、
    `daily` の走査失敗時の扱い(0 → null、#180)
- `0.1`: 初版

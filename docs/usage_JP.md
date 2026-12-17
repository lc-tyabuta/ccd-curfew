# CCD Curfew の使い方

[English](usage_EN.md) | 日本語

このガイドでは、インストールを済ませた後に、CCD Curfew の画面の読み方とコマンドの使い方を
説明します。インストール、更新、停止、削除の方法は
[インストールと運用のガイド](installation_JP.md)を、安全に関する約束は
[安全性の保証](safety_JP.md)を参照してください。

このガイドの画面と出力は、架空の例のデータから作ったものです。プロセス ID、サイズ、時刻、
`/home/user` 以下のプロジェクトのディレクトリは例であり、実際のシステムの出力ではありません。

## おすすめの進め方

![おすすめの進め方: auto_cleanup.enabled を false にし、ccd-curfew scan を実行し、サービスを有効にし、ccd-curfew monitor で様子を見てから、設定画面で enabled を true にする](images/workflow.svg)

1. サービスを有効にする前に、`~/.config/ccd-curfew/config.json` の
   `rules.claude_desktop_ssh.auto_cleanup.enabled` を `false` にします。自動クリーンアップは
   既定で有効なので、この手順で最初の実行を監視だけにします。手順は
   [インストールのガイド](installation_JP.md#最初は監視だけで動かす)にあります。
2. `ccd-curfew scan` を実行し、想定どおりのプロセスが表示されることを確認します。
3. `systemctl --user enable --now ccd-curfew.service` で常駐サービスを有効にします。
4. しばらく `ccd-curfew monitor` で様子を見ます。
5. 監視だけの結果が想定と合っていたら、`s` で設定画面を開き、`enabled` を `true` に
   します。

## 最初の確認: `ccd-curfew scan`

`scan` は `/proc` を一度読み、詳しい結果を表示します。常駐サービスを必要とせず、
シグナルを送ることはありません。

```bash
ccd-curfew scan
```

```text
CCD Curfew v0.2.0  Auto SIGTERM: OFF  2026-10-12 14:30:00

  processes=6  RSS=3.25 GiB  PSS=2.28 GiB  PrivateDirty=1.95 GiB  Swap=410.0 MiB
  - idle_threshold_minutes: 1800 (1 day 6 hours)
  - ccd-cli Version distribution: 2.1.42 × 6
  - Parent PIDs: 1840
  - Launch mode: Claude Desktop 5/6, direct terminal 1/6, unknown 0/6

  STATUS         PID       AGE           PSS         SWAP        SESSION  IDLE          CWD
  Candidate      46120       2d  4h 00m   288.4 MiB    96.0 MiB  idle       2d  1h 00m  /home/user/projects/mobile-app
  TTY attached   47031       4d  2h 00m   458.5 MiB   180.0 MiB  idle       3d  1h 00m  /home/user/projects/data-pipeline
  Candidate      48213       3d  4h 00m   376.6 MiB   122.0 MiB  idle       2d  6h 00m  /home/user/projects/web-shop
  Below thresh   51877       1d 10h 00m   609.7 MiB     0.0 MiB  busy                   /home/user/projects/api-server
  Below thresh   52990           6h 20m   326.9 MiB     0.0 MiB  waiting                /home/user/projects/api-server
  Below thresh   53412          20h 05m   272.3 MiB    12.0 MiB  idle           4h 12m  /home/user/projects/docs-site
```

常駐モニターと違い、`scan` は PSS と Private Dirty も収集します。これらは、ほかのプロセスと
共有していないメモリーを表します。機械で読める出力が必要な場合は `scan --json` を使います。その `status` 項目には、`STATUS` の
列と同じ名前が入ります。`scan` は、アイドルの時間が `idle_threshold_minutes` 以上のセッションが
あるときやほかに対応が必要なことがあるときは終了ステータス `1` で、何もないときは `0` で
終了します。

タイトルの行には、`Auto SIGTERM` の設定が `ON` か `OFF` で表示されます。この例では自動
クリーンアップが無効なので `OFF` です。それでも `STATUS` の列には、自動クリーンアップの
対象になるプロセス（`Candidate`）と、ほかのプロセスが対象にならない理由（この例では
`TTY attached`）が表示されます。[状態の意味](#状態の意味)を参照してください。

## モニター: `ccd-curfew monitor`

`monitor` は動作中のサービスに接続し、最新の結果を表示します。サービスが動いている必要が
あり、動いていない場合は起動の方法を表示します。

```bash
ccd-curfew monitor
```

![番号の付いた6つの領域がある ccd-curfew monitor の画面](images/monitor.svg)

| 番号 | 領域 | 表示する内容 |
|---|---|---|
| 1 | タイトル | 動作中のサービスのバージョンと、最新のスキャンの時刻。 |
| 2 | Auto SIGTERM | 自動 `SIGTERM` の設定。`ON` か `OFF`。送信を一時停止しているときは、後ろに `(Paused)` が付きます。 |
| 3 | 概要 | 条件に一致したプロセスの数と、RSS と Swap の合計。続けて、`idle_threshold_minutes`、`ccd-cli` のバージョン、親プロセスの PID、プロセスの起動方式。 |
| 4 | Stats | 自動クリーンアップで解放したメモリーの統計（下の説明を参照）。 |
| 5 | プロセスの表 | Claude Desktop の SSH ワーカーごとに1行。この例の `TTY attached` のプロセスは端末から起動されたため、自動クリーンアップの対象になりません。 |
| 6 | キーの説明 | 現在の表示方法と、使えるキー。 |

サービスから知らせることがある場合は、タイトルの下に `Notice:` の行が表示されます。

### プロセスの表の列

| 列 | 意味 |
|---|---|
| `STATUS` | プロセスの状態。[状態の意味](#状態の意味)を参照してください。 |
| `PID` | プロセス ID。 |
| `AGE` | プロセスが動き続けている時間。 |
| `RSS` | 物理メモリー上の使用量。モニターは RSS を、`scan` はこの列に PSS を表示します。 |
| `SWAP` | スワップアウトされたメモリー。 |
| `SESSION` | Claude のセッションの状態。`idle`、`busy`、`waiting`、`unknown` のいずれか。 |
| `IDLE` | `idle` のセッションがアイドルになってからの時間。ほかの状態では空欄です。 |
| `CWD` | セッションのプロジェクトのディレクトリ。長いパスは左側を省略し、末尾を残します。 |

### Stats

`Stats` の領域は、サービスの起動（`Since`）以降に自動クリーンアップで解放したものを
表します。各行は直近の1日（`1d`）、7日（`7d`）、30日（`30d`）です。`Procs` は自動
`SIGTERM` の後に終了したプロセスの数、`PSS` と `Swap` は送信の直前に測ったそれらの
サイズです。`≥` が付いた値は、一部のサイズが取れなかったため、実際はその値以上であることを
示します。サービスを再起動すると、集計は最初からになります。サービスが時計を読めない
ときは、読めるようになるまで `Since` を含むすべての値が `n/a` になります。サービスの
起動時に読めなかった場合は、最初に読めた時点から集計を始め、`Since` にはその時刻を
表示します。

### キー

| キー | 操作 |
|---|---|
| `p` | すべてのプロセスの一覧（`view=all`）と、プロジェクトごとの表示（`view=by project`）を切り替えます。 |
| `s` | [設定画面](#設定画面)を開きます。 |
| `↑` / `↓` | プロセスの表をスクロールします。 |
| `PgUp` / `PgDn` | 1ページずつスクロールします。 |
| `Home` / `End` | プロセスの表の先頭か末尾へ移動します。 |
| `q` | モニターを終了します。サービスは動き続けます。 |

プロジェクトごとの表示では、プロジェクトのディレクトリごとに合計を表示します。

![プロジェクトのディレクトリごとに合計を表示したモニター](images/monitor-by-project.svg)

## 状態の意味

![状態の遷移: Below thresh と Candidate はセッションのアイドル時間で入れ替わる。Candidate は Confirming へ進み、SIGTERM の後に Awaiting exit となり、Cleared、Survived、Attention のいずれかで終わる。Paused、Rate limited、Retry wait は Confirming を保留する](images/states.svg)

Claude のセッションが動いているか、アイドルの時間が `idle_threshold_minutes` に達していない
あいだ、プロセスは `Below thresh` です。アイドルの時間がしきい値以上になると、プロセスは
`Candidate` になるか、自動クリーンアップの対象にならない理由を表す `TTY attached`、
`Unverifiable`、`Not swapped` のいずれかになります。`Session error` は、そのプロセスの
セッション情報を使えないことを表します。これらの名前は `Auto SIGTERM` の設定によって
変わりません。自動クリーンアップが有効なとき、`Candidate` のプロセスは `Confirming`、
`Awaiting exit` を経て結果に至ります。

| 状態 | 意味 | 利用者がすること |
|---|---|---|
| `Below thresh` | セッションが処理中か入力待ち、またはアイドルの時間が `idle_threshold_minutes` に達していない。 | 何もしなくてかまいません。 |
| `Session error` | 使えるセッション情報がない。セッションのファイルがないか読めない、内容が不正かプロセスと一致しない、またはアイドルの時間が妥当でない。 | 続かない限り、何もしなくてかまいません。自動クリーンアップの対象にはなりません。 |
| `Candidate` | セッションのアイドルの時間が `idle_threshold_minutes` 以上で、自動 `SIGTERM` の条件をすべて満たしている。 | 何もしなくてかまいません。`Auto SIGTERM: ON` のとき、自動クリーンアップの対象になります。 |
| `TTY attached` | セッションのアイドルの時間が `idle_threshold_minutes` 以上だが、プロセスに制御端末がある。自動クリーンアップの対象にはならない。 | 不要なら自分でそのセッションを閉じてください。 |
| `Unverifiable` | セッションのアイドルの時間が `idle_threshold_minutes` 以上だが、Claude Desktop がプロセスを起動したことを確かめられない。制御端末がなく、標準入力と標準出力が両方パイプではないか、読めない。自動クリーンアップの対象にはならない。 | 不要なら自分でそのセッションを閉じてください。 |
| `Not swapped` | セッションのアイドルの時間が `idle_threshold_minutes` 以上だが、`require_swap` が `true` で、プロセスのメモリーがスワップアウトされていないか、Swap を取得できない。自動クリーンアップの対象にはならない。 | 何もしなくてかまいません。不要なら Claude Desktop でそのセッションを閉じてください。 |
| `Confirming` | 対象の条件を満たしており、確認期間のあいだ条件を満たし続けるかを確かめている。 | 何もしなくてかまいません。セッションを再び使うと確認は取り消されます。 |
| `Paused` | 自動 `SIGTERM` が一時停止中。 | 送信を続けてよいときに `ccd-curfew resume` を実行してください。 |
| `Rate limited` | 1時間あたりのシグナルの上限に達した。上限が空くまで送信を待つ。 | 何もしなくてかまいません。 |
| `Retry wait` | シグナルを送る前の確認で送信を見送り、再び確認を始めるまで待っている。 | 何もしなくてかまいません。繰り返す場合はジャーナルを確認してください。 |
| `Awaiting exit` | `SIGTERM` を送り、プロセスの終了を待っている。 | 何もしなくてかまいません。 |
| `Cleared` | 自動 `SIGTERM` の後にプロセスが終了した。次のスキャンで行が消える。 | 何もしなくてかまいません。 |
| `Survived` | 猶予時間を過ぎても、まったく同じプロセスが動いていた。CCD Curfew は再びシグナルを送らない。 | [対応が必要なプロセスがあるとき](#対応が必要なプロセスがあるとき)を参照してください。 |
| `Attention` | CCD Curfew が安全を確認できず、そのプロセスへの操作をやめた。 | [対応が必要なプロセスがあるとき](#対応が必要なプロセスがあるとき)を参照してください。 |

## 設定画面

モニターで `s` を押すと設定画面が開きます。サービスは動いたまま、変更を反映して保存します。
各設定は、設定ファイルのキーの名前で、そのキーを含むセクションの下に表示されます。選んでいる
キーについては、画面にその説明が表示されます。

![idle_threshold_minutes を選んだ状態の設定画面](images/settings.svg)

キーは、設定ファイルの `rules.claude_desktop_ssh` の下にあります。

| キー | 意味 | 範囲 |
|---|---|---|
| `idle_threshold_minutes` | プロセスが `Below thresh` でなくなるまでに、セッションがアイドルである必要がある時間（分）。値の下の行に、入力中の値を日・時間・分で表示します。 | 5〜43200（5 分〜30 日） |
| `auto_cleanup.enabled` | 条件を満たすプロセスに、CCD Curfew が自動 `SIGTERM` を送るかどうか。 | `true` または `false` |
| `auto_cleanup.require_swap` | `true` にすると、メモリーがスワップアウトされているプロセスだけが対象になります。 | `true` または `false` |
| `auto_cleanup.confirmation_seconds` | 送信の前に、プロセスが条件を満たし続ける必要がある時間（秒）。 | 5〜600 |
| `auto_cleanup.max_batch_size` | 1 回に自動 `SIGTERM` を送るプロセスの最大数。既定値の `0` は上限なしです。 | 0〜64 |
| `auto_cleanup.max_signals_per_hour` | 1 時間に送る自動 `SIGTERM` の最大数。既定値の `0` は上限なしです。上限に達すると、待っているプロセスは `Rate limited` になります。変更しても、直近 1 時間に送ったシグナルは数えられたままです。 | 0〜1024 |

`Tab`、`↑`、`↓` で項目を移動し、`Space` で値を切り替えるか、数値の編集を始めます。数値の
編集中は数字を入力し、`Enter` で確定、`Esc` で編集を取り消します。保存するには
`Apply and save` に移動して `Enter` を押します。`Esc` で画面を閉じます。保存していない
変更があるときは、保存するか破棄するかを尋ねます。

設定画面は端末いっぱいに表示されます。入力エラーなどのお知らせは `Apply and save` の下に表示され、
ほかの行の位置は変わりません。空いている行に収まらないお知らせは、`…` で終わります。端末の高さが
足りないときは、まず空行を詰め、次に選んでいるキーの説明を省き、それでも足りなければ選んでいる行の
前後だけを表示します。

サービスをコマンドラインで idle のしきい値を指定して起動した場合、画面には保存した値と
実際に使っている値の両方が表示されます。保存した値は、そのオプションなしでサービスを次に
起動したときに使われます。

## 日常のコマンド

### `ccd-curfew status`

`status` は、サービスの概要を短く表示します。

```text
CCD Curfew daemon v0.2.0: running  pid=1532  uid=1000  paused=false  ready=true
Policy: enabled=true  require_swap=false  confirmation_seconds=30  max_batch_size=0 (no limit)  max_signals_per_hour=0 (no limit)
State: candidates=2  retained=14  clients=1  workers=6  scan=18ms
```

`automation` は自動クリーンアップが有効かどうかを、`paused` は一時停止中かどうかを示します。
対応が必要なことがあるかは終了ステータスでわかります。終了ステータスの一覧は
[インストールのガイド](installation_JP.md#日常の操作)にあります。

### `ccd-curfew pause` と `ccd-curfew resume`

`pause` は、監視を続けたまま新しい自動 `SIGTERM` の送信を止めます。`resume` で送信を
再開します。更新の前や、何かを調べているあいだに止めておくと便利です。

```bash
ccd-curfew pause
ccd-curfew resume
```

### `ccd-curfew history`

`history` は、保持している自動クリーンアップの結果を一覧にします。

```text
2026-10-11T22:41:07Z  pid=39114  rule=claude-desktop-ssh  status=confirmed_exited
2026-10-12T03:15:52Z  pid=40876  rule=claude-desktop-ssh  status=confirmed_exited
2026-10-12T14:29:41Z  pid=46120  rule=claude-desktop-ssh  status=attention_required  reason=survivor
Journal: journalctl --user -u ccd-curfew.service
```

`confirmed_exited` は `Cleared` を、`reason=survivor` の付いた `attention_required` は
`Survived` を表します。それぞれの出来事の詳細はユーザーのジャーナルにあります。

## 対応が必要なプロセスがあるとき

プロセスが `SIGTERM` の後も残った場合、モニターは `Survived` とお知らせを表示します。

![Survived のプロセスと、1つのプロセスが SIGTERM の後も残ったというお知らせを表示したモニター](images/monitor-survived.svg)

`ccd-curfew status` も同じお知らせを表示し、終了ステータス `1` で終了します。

```text
CCD Curfew daemon v0.2.0: running  pid=1532  uid=1000  paused=false  ready=true
1 process(es) survived SIGTERM; check the journal: journalctl --user -u ccd-curfew.service
Policy: enabled=true  require_swap=false  confirmation_seconds=30  max_batch_size=0 (no limit)  max_signals_per_hour=0 (no limit)
State: candidates=1  retained=14  clients=1  workers=6  scan=18ms
```

CCD Curfew は、残ったプロセスへの送信を再試行せず、`SIGKILL` も送りません。手動でシグナルを
送るコマンドもありません。プロセスを終わらせるには、`CWD` 列でそのプロジェクトを探し、
Claude Desktop で該当するセッションまたはリモート接続を閉じてください。プロセスが終了すると
行は消え、結果は `ccd-curfew history` に残ります。

`Attention` は、必要な情報が得られなかったなどの理由で、CCD Curfew が安全を確認できなかった
状態です。`ccd-curfew history` とユーザーのジャーナルを確認してください。

```bash
journalctl --user -u ccd-curfew.service -n 100 --no-pager
```

ほかの問題については、[インストールのガイド](installation_JP.md#トラブルシューティング)の
トラブルシューティングを参照してください。

## 関連文書

- [README](../README_JP.md)
- [インストールと運用のガイド](installation_JP.md)
- [安全性の保証](safety_JP.md)
- [セキュリティポリシー](../SECURITY_JP.md)

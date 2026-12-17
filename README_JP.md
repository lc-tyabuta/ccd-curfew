# CCD Curfew

![Claude Desktop の SSH ワーカーを、状態、メモリ、Swap、Claude セッションの状態、idle 時間とともに一覧にした ccd-curfew monitor の画面](docs/images/monitor-plain.svg)

[English](README_EN.md) | 日本語

Claude Desktop が SSH で接続する Linux ホストでは、`ccd-cli` のワーカープロセスが
溜まり、メモリと Swap を使い続けることがあります。CCD Curfew は、Claude Desktop の
SSH リモートワーカーを監視する、ユーザー単位の Linux 端末モニターです。溜まった
ワーカープロセスの状態を説明し、検証済みの Claude セッションが設定したしきい値を
超えて idle のままになったときに、慎重に再検証した `SIGTERM` を自動で送ることが
できます。

CCD Curfewは独立したオープンソースプロジェクトであり、Anthropicとの提携関係はなく、
同社による承認を受けたものではありません。本書のClaudeおよびClaude Desktopへの言及は、
CCD Curfewが監視対象とするLinux SSHワーカープロセスの提供元ソフトウェアを識別する
目的に限られます。

## 対応環境

- `amd64` または `arm64` の Linux
- 常駐監視に使う systemd のユーザーサービス
- ソースからビルドする場合は Go 1.26.12 以降
- `~/.claude/remote/ccd-cli/<version>` の直下にインストールされた Claude Desktop の
  SSH ワーカー

CCD Curfew は root なしで動作し、実 UID、実効 UID、保存 UID、ファイルシステム UID の
すべてが自身の実効 UID と一致するプロセスだけを調べます。

## 安全を最優先に

観察は読み取り専用です。自動クリーンアップは、組み込みの Claude Desktop SSH ルールに
限り、すべての適格性と送信時の安全性の検査に合格した場合にだけ行われます。CCD Curfew は
次のように動作します。

- プロセスを PID、UID、開始時刻、実行ファイルのパスで識別し、PID だけでは識別しません。
- シグナルは Linux の pidfd を通してだけ送り、PID によるシグナル送信へ切り替えることは
  ありません。
- 対応するのは自動の `SIGTERM` だけで、`SIGKILL` は送りません。
- シグナルのシステムコールの前に、送信の意図を永続的に記録します。
- 識別情報、所有者、プロセスの親子関係、セッション、必須の Swap の証拠が得られない
  場合は、安全側に倒して送信しません。
- 会話の内容、環境変数、完全なコマンドライン、作業ディレクトリを運用イベントに
  収集しません。

自動クリーンアップは既定で有効です。設定ファイルがない場合、またはインストールされた
設定例を変更していない場合、`rules.claude_desktop_ssh.auto_cleanup.enabled` は `true` です。
インストールによってサービスが有効化・起動されることはありません。サービスを有効にすると、
常駐監視と自動 `SIGTERM` が同時に始まります。先に作業負荷を観察したい場合は、サービスを
有効にする前に `auto_cleanup.enabled` を `false` にしてください。全体的な約束事は
[安全性の保証](docs/safety_JP.md)をご覧ください。

## インストール

Debian と Ubuntu では、ネイティブパッケージをインストールできます。`version` には、
インストールするリリースの版を指定します。

```bash
version=0.2.0
arch=$(dpkg --print-architecture)
base_url="https://github.com/lc-tyabuta/ccd-curfew/releases/download/v${version}"
curl -fLO "$base_url/ccd-curfew_${version}_${arch}.deb"
curl -fLO "$base_url/ccd-curfew-${version}-checksums.txt"
gh attestation verify "ccd-curfew_${version}_${arch}.deb" --repo lc-tyabuta/ccd-curfew
gh attestation verify "ccd-curfew-${version}-checksums.txt" --repo lc-tyabuta/ccd-curfew
sha256sum --check --ignore-missing "ccd-curfew-${version}-checksums.txt"
sudo apt install "./ccd-curfew_${version}_${arch}.deb"
```

パッケージはバイナリとユーザーユニットをインストールしますが、サービスの有効化や起動は
しません。ほかの Linux ディストリビューションや root 権限がない環境では、リリースの
アーカイブを展開し、ガイドの説明どおりにファイルを配置してインストールします。どちらの
方法もインストール中にネットワークを使いません。インターネットに接続できないホストでは、
別の場所でファイルをダウンロードして検証し、そのホストへコピーしてください。

サービスを有効にする前に、[インストールと運用のガイド](docs/installation_JP.md)を
お読みください。パッケージとアーカイブによる方法、来歴の検証、監視のみの設定、
サービスの有効化、更新、停止、削除、トラブルシューティングを説明しています。

## 監視のみでの初回実行

自動クリーンアップは既定で有効なため、監視のみで初回実行するには、サービスを有効にする
前に設定を変更する必要があります。インストールされた設定例を
`~/.config/ccd-curfew/config.json` へコピーし、
`rules.claude_desktop_ssh.auto_cleanup.enabled` を `true` から `false` に変え、設定の
パーミッションを確認します。そのうえで、独立した読み取り専用のスキャンを実行します。

```bash
ccd-curfew scan
```

結果を確認した後、常駐サービスを明示的に有効にします。

```bash
systemctl --user enable --now ccd-curfew.service
ccd-curfew status
ccd-curfew monitor
```

サービスを有効にすることが、常駐動作への明示的なオプトインです。`auto_cleanup.enabled` を
`false` にしていれば、サービスは監視だけを行います。この変更をしていなければ、適格な
ワーカーへの自動 `SIGTERM` も始まります。監視のみの出力が想定どおりのプロセスと一致する
ことを確かめてから、設定画面（`s`）で自動クリーンアップを有効にしてください。

## コマンド

```text
ccd-curfew daemon     Run the supervised foreground service
ccd-curfew status     Show daemon health, policy, candidates, and counters
ccd-curfew monitor    Attach the terminal monitor to the daemon
ccd-curfew pause      Pause new automatic delivery while monitoring continues
ccd-curfew resume     Resume automatic delivery
ccd-curfew history    Show retained automatic-cleanup outcomes
ccd-curfew scan       Perform an independent read-only detailed scan
```

各コマンドの役割は次のとおりです。

| コマンド | 役割 |
|---|---|
| `daemon` | 監督下でフォアグラウンドのサービスとして動作する |
| `status` | daemon の健全性、ポリシー、候補、カウンターを表示する |
| `monitor` | 端末モニターを daemon に接続する |
| `pause` | 監視を続けたまま、新しい自動送信を一時停止する |
| `resume` | 自動送信を再開する |
| `history` | 保持している自動クリーンアップの結果を表示する |
| `scan` | 独立した読み取り専用の詳細スキャンを行う |

常駐モニターは現在の RSS と Swap を表示します。独立した `scan` では PSS と
Private Dirty も収集します。タイトルの行には、自動 `SIGTERM` の設定が
`Auto SIGTERM: ON` か `OFF` で表示されます。状態の表示には `Below thresh`、
`Session error`、`Candidate`、`TTY attached`、`Unverifiable`、`Not swapped`、
`Confirming`、`Paused`、`Rate limited`、`Retry wait`、`Awaiting exit`、`Cleared`、
`Survived`、`Attention` があります。

モニターの画面、各状態の意味、設定画面、日常のコマンドは、画面の画像を使って
[使い方のガイド](docs/usage_JP.md)で説明しています。

## 設定

設定ファイルの既定のパスは次のとおりです。

```text
~/.config/ccd-curfew/config.json
```

対応している設定の全体は [config.example.json](config.example.json) にあります。
その値は、設定ファイルがない場合に使われる既定値と同じで、`auto_cleanup.enabled` は
`true` です。設定ディレクトリは非公開（`0700`）、設定ファイルも非公開（`0600`）に
保ってください。`s` で開く端末の設定画面は、設定を設定ファイルのキーの名前で表示し、daemon の動作中に
変更できます。対象は `idle_threshold_minutes` と、`auto_cleanup` の下の `enabled`、
`require_swap`、`confirmation_seconds`、自動 `SIGTERM` の 1 回あたりの上限
（`max_batch_size`、0〜64）と 1 時間あたりの上限（`max_signals_per_hour`、0〜1024）です。
上限の 0 は上限なしを意味し、既定値は 0 です。

idle のしきい値 `rules.claude_desktop_ssh.idle_threshold_minutes` は、5 から 43200（30 日）までの
整数の分です。以前の版が書いた設定ファイルには `idle_threshold_hours` が残っていることがあります。
これは、`idle_threshold_minutes` がないときは時間として読まれ、両方があるときは無視されます。
設定画面で保存すると、`idle_threshold_minutes` だけが書かれます。

## ビルドと検証

```bash
make check
```

`make check` は `bin/ccd-curfew` をビルドし、`dpkg-deb` がある場合は現在の
アーキテクチャの Debian パッケージも作って、パッケージの版とバイナリがソースのビルドと
一致することを確かめます。試験と開発用の検査は開発用のリポジトリに置いており、公開
リリースのスナップショットを公開する前に実行しています。

## サポートとセキュリティ

バグや一般的な質問には [GitHub Issues](https://github.com/lc-tyabuta/ccd-curfew/issues) を
お使いください。サポート対象は最新の公開リリースだけで、応答時間を約束しない
ベストエフォートでの対応です。

脆弱性を公開 Issue で報告しないでください。[SECURITY_JP.md](SECURITY_JP.md) に従い、
GitHub の Private vulnerability reporting をお使いください。

公開リリースは非公開の開発リポジトリから作る検証済みのスナップショットであるため、
コードのプルリクエストは通常マージしません。

## ライセンスと開発に関する開示

CCD Curfew は [MIT License](LICENSE) で提供しています。同梱している依存物とデータの
表示は [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES) にあります。

開発には AI のコーディング支援ツールを使いました。その結果の変更は、メンテナーが
レビューし、試験しています。

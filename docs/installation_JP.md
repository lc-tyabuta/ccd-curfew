# CCD Curfew のインストールと運用

[English](installation_EN.md) | 日本語

CCD Curfew は、ユーザーごとにインストールして使います。このガイドでは、root ではない
一般ユーザーが、自分のアカウントで使うために新しくインストールする手順を説明します。
インストールしただけでは、ユーザーサービスは有効化・起動・再起動されません。

## 必要な環境とツール

必ず必要なもの:

- `amd64` または `arm64` の Linux
- 常駐監視に使う systemd のユーザーサービス
- `curl` または `wget`、`sha256sum`、`tar`

インストール方法によって必要なもの:

- `.deb` パッケージを使う場合: Debian または Ubuntu
- アーティファクトの発行元を検証する場合: GitHub CLI（`gh`）

CCD Curfew は、Claude Desktop の SSH ワーカーと同じユーザーで実行してください。
サービスを root で実行しないでください。

インストールの前に、`XDG_RUNTIME_DIR` が絶対パスを指し、そのディレクトリを現在の
ユーザーが所有していること、ほかのユーザーからアクセスできないことを確認します。

```bash
printf '%s\n' "$XDG_RUNTIME_DIR"
stat -c '%U %a %n' "$XDG_RUNTIME_DIR"
```

## インストール方法の選択

ファイルをパッケージマネージャーで管理するなら、Debian パッケージを使います。
ほかの Linux ディストリビューションや、システムパッケージをインストールできない環境では、
リリースアーカイブを使って必要なファイルを自分で配置します。システムパッケージを
インストールしたくない場合も同じです。

どちらも、インストール時にネットワーク接続は必要ありません。インターネットに接続できない
ホストでは、別のホストでファイルをダウンロードして検証し、検証済みのファイルをコピーして
からインストールします。

### Debian または Ubuntu

パッケージとチェックサムファイルをダウンロードします。`version` には、インストールする
リリースの版を指定します。

```bash
mkdir -p "$HOME/Downloads/ccd-curfew-install"
cd "$HOME/Downloads/ccd-curfew-install"
version=0.2.0
arch=$(dpkg --print-architecture)
base_url="https://github.com/lc-tyabuta/ccd-curfew/releases/download/v${version}"
curl -fLO "$base_url/ccd-curfew_${version}_${arch}.deb"
curl -fLO "$base_url/ccd-curfew-${version}-checksums.txt"
```

インストールの前に、パッケージが公開元のワークフローで作られたことと、ファイルの
チェックサムを確認します。

```bash
gh attestation verify "ccd-curfew_${version}_${arch}.deb" --repo lc-tyabuta/ccd-curfew
gh attestation verify "ccd-curfew-${version}-checksums.txt" --repo lc-tyabuta/ccd-curfew
sha256sum --check --ignore-missing "ccd-curfew-${version}-checksums.txt"
```

パッケージの情報と内容を確認し、インストールします。

```bash
dpkg-deb --info "ccd-curfew_${version}_${arch}.deb"
dpkg-deb --contents "ccd-curfew_${version}_${arch}.deb"
sudo apt install "./ccd-curfew_${version}_${arch}.deb"
```

インストールされるファイルは次のとおりです。

- `/usr/bin/ccd-curfew`
- `/usr/lib/systemd/user/ccd-curfew.service`
- `/usr/share/doc/ccd-curfew/`

サービスを操作するメンテナースクリプトは入っていません。ユーザーサービスは自動では
有効化・起動されません。

### リリースアーカイブ

アーカイブとチェックサムファイルをダウンロードします。`version` にはインストールする
リリースの版を指定し、`uname -m` が `x86_64` なら `arch=amd64`、`aarch64` なら
`arch=arm64` とします。

```bash
mkdir -p "$HOME/Downloads/ccd-curfew-install"
cd "$HOME/Downloads/ccd-curfew-install"
version=0.2.0
arch=amd64
base_url="https://github.com/lc-tyabuta/ccd-curfew/releases/download/v${version}"
curl -fLO "$base_url/ccd-curfew-${version}-linux-${arch}.tar.gz"
curl -fLO "$base_url/ccd-curfew-${version}-checksums.txt"
```

インストールの前に、アーカイブが公開元のワークフローで作られたことと、ファイルの
チェックサムを確認します。

```bash
gh attestation verify "ccd-curfew-${version}-linux-${arch}.tar.gz" --repo lc-tyabuta/ccd-curfew
gh attestation verify "ccd-curfew-${version}-checksums.txt" --repo lc-tyabuta/ccd-curfew
sha256sum --check --ignore-missing "ccd-curfew-${version}-checksums.txt"
```

別のホストにインストールする場合は、アーカイブと `ccd-curfew-<version>-checksums.txt` を
コピーした後、そのホストでもう一度 `sha256sum` を実行します。

アーカイブのあるディレクトリで `version` と `arch` を同じように設定し、展開したファイルを
配置します。

<!-- archive-install:begin -->
```bash
tar -xzf "ccd-curfew-${version}-linux-${arch}.tar.gz"
cd "ccd-curfew-${version}-linux-${arch}"
install -D -m 0755 ccd-curfew "$HOME/.local/bin/ccd-curfew"
install -D -m 0644 ccd-curfew.service "$HOME/.config/systemd/user/ccd-curfew.service"
install -D -m 0644 ccd-curfew-local.conf "$HOME/.config/systemd/user/ccd-curfew.service.d/10-local-bin.conf"
install -D -m 0644 -t "$HOME/.local/share/doc/ccd-curfew" config.example.json LICENSE THIRD_PARTY_NOTICES
systemctl --user daemon-reload
```
<!-- archive-install:end -->

ファイルを置くのは次の場所だけです。

- `~/.local/bin/ccd-curfew`
- `~/.config/systemd/user/ccd-curfew.service`
- `~/.config/systemd/user/ccd-curfew.service.d/10-local-bin.conf`（ユニットの実行先を
  `~/.local/bin/ccd-curfew` にする設定）
- `~/.local/share/doc/ccd-curfew/`

サービスの有効化・起動・再起動は行いません。

## 最初は監視だけで動かす

非公開の設定ディレクトリを作り、インストールされた設定例をコピーします。

```bash
install -d -m 0700 "$HOME/.config/ccd-curfew"
example="$HOME/.local/share/doc/ccd-curfew/config.example.json"
if [ -f /usr/share/doc/ccd-curfew/config.example.json ]; then
  example=/usr/share/doc/ccd-curfew/config.example.json
fi
install -m 0600 "$example" "$HOME/.config/ccd-curfew/config.json"
```

設定例では自動クリーンアップが有効です。設定ファイルがない場合も、既定で有効になります。
最初は自動 `SIGTERM` を送らないよう、設定ファイルを編集して自動クリーンアップを `false`
にします。

```json
"auto_cleanup": {
  "enabled": false
}
```

ほかのキーは設定例のままにします。ファイルの所有者とパーミッションを確認し、daemon を
使わない読み取り専用のスキャンを実行します。

```bash
stat -c '%U %a %n' "$HOME/.config/ccd-curfew/config.json"
ccd-curfew scan
```

先へ進む前に、条件に一致した実行ファイルと起動方式をすべて確認してください。
このスキャンがシグナルを送ることはありません。

## 常駐監視を有効にする

まず、systemd が実際に使うユニットを確認します。

```bash
systemctl --user daemon-reload
systemctl --user cat ccd-curfew.service
```

実行コマンドは、Debian パッケージなら `/usr/bin/ccd-curfew daemon`、リリースアーカイブなら
`%h/.local/bin/ccd-curfew daemon` です。

ユニットを確認できたら、サービスを有効にして状態を見ます。

```bash
systemctl --user enable --now ccd-curfew.service
systemctl --user status ccd-curfew.service
ccd-curfew status
journalctl --user -u ccd-curfew.service -n 100 --no-pager
```

`auto_cleanup.enabled=false` なら、サービスは監視だけを行います。端末で見るには
`ccd-curfew monitor` を使います。十分に様子を見てから、必要なら `s` で設定画面を開くか、
設定ファイルを編集して自動クリーンアップを有効にしてください。安全確認に必要な情報が
欠けていたり不確かだったりする場合、CCD Curfew はシグナルを送りません。

### ログアウトの後も監視を続ける

サービスは systemd のユーザーマネージャーの下で動きます。自分のアカウントで linger が有効かを確認します。

```bash
loginctl show-user "$USER" -p Linger
```

`Linger=no` の場合、systemd は最初のログインセッションが開いたときにユーザーマネージャーを起動し、
最後のログインセッションが閉じたときに、サービスとともに停止します。Claude Desktop が開く接続を含め、
SSH の接続はそれぞれログインセッションになります。Claude Desktop SSH のワーカーはそのログイン
セッションに残り、セッションが閉じた後も動き続けることがありますが、再びログインするまで、CCD Curfew は
それらを監視しません。

ログインセッションがなくてもユーザーマネージャーとサービスを動かし続けるには、linger を有効にします。

```bash
loginctl enable-linger "$USER"
loginctl show-user "$USER" -p Linger
```

ホストのポリシーによっては、このコマンドは管理者の許可を求めたり、拒否されたりします。自分で linger を
有効にできない場合は、ホストの管理者に依頼してください。linger がない場合、ログインセッションが1つも
ない間は監視が止まります。

## 日常の操作

```bash
ccd-curfew status
ccd-curfew monitor
ccd-curfew history
ccd-curfew pause
ccd-curfew resume
```

`pause` は、監視を続けたまま新しい自動送信を止めます。一時停止、再開、設定変更の操作は、
進行中の送信判断が終わってから戻ります。

`ccd-curfew status` は、実行結果を終了ステータスで表します。

| 終了ステータス | 意味 |
|---|---|
| `0` | daemon は動作中で、対応が必要な項目はない。 |
| `1` | daemon は動作中で、対応が必要な項目がある。 |
| `2` | コマンドの使い方の誤り、daemon への接続エラー、要求の失敗などで状態を確認できなかった。 |
| `3` | daemon は正常に動作しているが、自動 `SIGTERM` は一時停止中。 |

複数が当てはまる場合の優先順位は `2` > `1` > `3` > `0` です。

### ログイン時の確認

サービスは、自分が止まったことを知らせられません。`ccd-curfew status` の実行を思い出さなくても
サービスの停止や異常に気づけるように、対話的なシェルの起動ファイル（たとえば `~/.bashrc` の末尾）に
確認を加えます。

<!-- login-check:begin -->
```sh
# CCD Curfew: report a problem when an interactive shell starts.
case $- in
*i*)
    if command -v ccd-curfew >/dev/null 2>&1; then
        ccd-curfew status >/dev/null 2>&1
        ccd_curfew_exit=$?
        if [ "$ccd_curfew_exit" -eq 2 ]; then
            # Without lingering, the service may still be starting after login.
            sleep 3
            ccd-curfew status >/dev/null 2>&1
            ccd_curfew_exit=$?
        fi
        case $ccd_curfew_exit in
        0) ;;
        1) echo "CCD Curfew: something needs attention. Run: ccd-curfew status" ;;
        3) echo "CCD Curfew: automatic SIGTERM is paused. Run: ccd-curfew status" ;;
        *) echo "CCD Curfew: resident monitoring is unavailable. Run: systemctl --user status ccd-curfew.service" ;;
        esac
        unset ccd_curfew_exit
    fi
    ;;
esac
```
<!-- login-check:end -->

`case $- in *i*)` の条件は消さないでください。`scp`、`sftp`、Claude Desktop が SSH で起動する
リモートサーバーのような非対話の SSH セッションもシェルの起動ファイルを読むことがあり、そこで何かを
出力すると、それらが動かなくなることがあります。

linger がない場合は、ログインによってユーザーマネージャーとサービスが起動するため、サービスの起動中に
最初の `status` が失敗することがあります。そのため、例では3秒後にもう一度確認します。サービスが
動いているのに応答しない場合、1回の要求で最大約8秒待つため、ログインが最大約20秒遅れることがあります。

この確認は、対話的なシェルを起動したときにだけ動きます。誰もログインしない間の停止は知らせられず、
Claude Desktop からだけ接続する利用者の役には立ちません。ユーザーマネージャー自体とホストのメモリの
監視は、ホスト側の監視で行います。

## 更新

ファイルを置き換える前に、自動送信を一時停止します。

```bash
ccd-curfew pause
```

Debian パッケージの場合は、新しい `version` でダウンロードと検証の手順を繰り返してから、
次を実行します。

```bash
sudo apt install "./ccd-curfew_${version}_${arch}.deb"
systemctl --user daemon-reload
systemctl --user restart ccd-curfew.service
ccd-curfew status
```

パッケージは、利用者のサービスマネージャーに unit ファイルを読み込み直させません。`daemon-reload`
を実行しないと、再起動したサービスは、新しい実行ファイルを前の版の unit の設定で動かします。

リリースアーカイブの場合は、ダウンロード、検証、展開、配置をもう一度行ってから、次の
コマンドを実行します。

```bash
systemctl --user restart ccd-curfew.service
ccd-curfew status
```

実際に使われるポリシーを確認してから、`ccd-curfew resume` を実行してください。

## 停止と削除

ユーザーサービスを停止し、無効にします。

```bash
systemctl --user disable --now ccd-curfew.service
```

Debian パッケージでインストールした場合は、次のコマンドで削除します。

```bash
sudo apt remove ccd-curfew
```

リリースアーカイブの場合は、このガイドに記載したファイルだけを削除します。

<!-- archive-remove:begin -->
```bash
rm "$HOME/.config/systemd/user/ccd-curfew.service"
rm -f "$HOME/.config/systemd/user/ccd-curfew.service.d/10-local-bin.conf"
rm "$HOME/.local/bin/ccd-curfew"
rm -rf "$HOME/.local/share/doc/ccd-curfew"
systemctl --user daemon-reload
```
<!-- archive-remove:end -->

ユーザー設定の `~/.config/ccd-curfew/config.json` と、実行時の状態を保存する
`~/.local/state/ccd-curfew/runtime-state.json` は残ります。内容を確認し、不要なら別に
削除してください。

## タスク数の上限

カーネルは、プロセスとスレッドの1つ1つをタスクとして数えます。ユニットは、サービスのタスクを
`TasksMax=64` までに制限し、`GOMAXPROCS=4` を設定します。`GOMAXPROCS` は、Go のランタイムがコードを
並行して動かすスレッドの数を制限します。最大16の `ccd-curfew` のクライアントの同時接続と、ランタイムと
サービス自身のワーカーの予備を合わせても、サービスに必要なタスクは最大36（`GOMAXPROCS` に32を足した値）で、
普段は10前後です。

ホストの CPU 数に関係なく、どちらの値も変えないでください。`GOMAXPROCS` がなければ、Go はホストの
CPU 数と同じ数のスレッドを並行して動かそうとし、CPU が数百あるホストでは `TasksMax=64` の中で起動できません。
サービスは1つのスキャンのループと数に上限のあるワーカーで動くため、並行して動くスレッドを増やしても
メモリが増えるだけで速くなりません。`GOMAXPROCS` は変えないでください。監視するプロセスの数によっても
スレッドの数は変わらないため、CPU 数や監視するプロセスの数を理由に `TasksMax` を変えないでください。

上限はユニットのものだけではありません。ユーザーのすべてのタスクが、ユーザーのスライスの `TasksMax` と
ユーザーごとのプロセス数の上限（`ulimit -u`）を共有します。たとえば Claude Desktop を接続して普段どおりに
作業している間に、両方の上限と使用数を確かめます。

```bash
systemctl show "user-$(id -u).slice" -p TasksMax -p TasksCurrent
ulimit -u
ps -L -u "$USER" --no-headers | wc -l
```

2つの上限の小さい方から普段のタスク数を引いた値が残りです。`infinity` と `unlimited` は、その上限が
ないことを表します。ユニットの `TasksMax` を変えるのは、残りが64より小さい場合だけです。そのときは、
ほかのプロセスに必要なタスクをサービスが使い切らないように、残りより小さく、36以上の値にします。
残りが36より小さい場合は、ホストの管理者にユーザーの上限を上げてもらってください。

| ホスト | ユーザーのスライスの `TasksMax` | `ulimit -u` | 普段のタスク数 | 残り | 対応 |
|---|---|---|---|---|---|
| 既定の設定のまま | `12288` | `31000` | `500` | `11788` | 既定値のままにします。 |
| 管理者が `nproc` を小さくした共有サーバー | `12288` | `256` | `200` | `56` | `TasksMax=48` にします。 |
| 管理者がユーザーのスライスの `TasksMax` を小さくしたサーバー | `150` | `31000` | `130` | `20` | 管理者に上限を上げてもらいます。 |

値はユニットファイルを編集せず、ドロップインで変えます。たとえば次のようにします。

```bash
mkdir -p "$HOME/.config/systemd/user/ccd-curfew.service.d"
printf '[Service]\nTasksMax=48\n' > "$HOME/.config/systemd/user/ccd-curfew.service.d/20-tasks.conf"
systemctl --user daemon-reload
systemctl --user restart ccd-curfew.service
```

CCD Curfew を停止して削除するときは、作ったドロップインも削除してください。ドロップインに空の
`Environment=` の行を書かないでください。ユニットのそれまでの `Environment=` の設定がすべて消え、
`HOME`、`GOMEMLIMIT`、`GOMAXPROCS` もなくなります。

効いている値、現在のタスク数、サービスが最後に起動してからユニットの上限で新しいタスクが拒否された回数
（`pids.events` の `max`）を確かめます。

```bash
systemctl --user show ccd-curfew.service -p TasksMax -p TasksCurrent -p LimitNPROC -p Environment
cat "/sys/fs/cgroup$(systemctl --user show ccd-curfew.service -p ControlGroup --value)/pids.events"
```

サービスがスレッドを作れないときは、ジャーナルに
`runtime: failed to create new OS thread (have N already; errno=11)` を残して終了し、systemd が
起動し直します。`N` がユニットの `TasksMax` に近ければ、サービスはユニットの上限に達しています。既定値の
ままでこうなった場合は、不具合として報告してください。`N` がそれより十分小さければ、ユーザーがユーザーの
スライスの上限か `ulimit -u` に達しており、ユニットの `TasksMax` を上げても直りません。不要になった
プロセスを終了するか、管理者にユーザーの上限を上げてもらってください。

## トラブルシューティング

daemon を利用できない場合:

```bash
systemctl --user status ccd-curfew.service
systemctl --user cat ccd-curfew.service
journalctl --user -u ccd-curfew.service -n 100 --no-pager
```

サービスが失敗すると、systemd は回数の制限なしにサービスを起動し直します。systemd 254 以降では、
起動し直すまでの待ち時間が10秒から最大10分まで延びていくため、原因が取り除かれれば、操作しなくても
約10分以内にサービスが戻ります。systemd 253 以前は待ち時間を延ばす設定を無視して10秒ごとに起動し直し、
原因が取り除かれるまで、ジャーナルに10秒ごとに起動の失敗が記録されます。原因を直した後すぐに起動するには、
`systemctl --user restart ccd-curfew.service` を実行します。

サービスは、OOM（メモリ不足）のスコアの調整値 `100` で動きます。特権のないユーザーサービスが設定できる
最も低い値です。ホストのメモリが足りなくなったとき、カーネルがより大きなプロセスより先にサービスを止める
ことはあります。その場合も、systemd が上のとおりサービスを起動し直します。

リリースアーカイブでインストールした後に `ccd-curfew` が見つからない場合は、絶対パスで
実行するか、`$HOME/.local/bin` を `PATH` に加えます。

`Attention` は、安全を確認できなかった状態です。`Survived` は、自動 `SIGTERM` の
猶予時間を過ぎても、まったく同じ識別情報のプロセスが残っている状態です。CCD Curfew は、
そのプロセスへの自動送信を再試行せず、`SIGKILL` にも切り替えません。
`ccd-curfew history` とユーザーのジャーナルを確認してください。

CCD Curfew には手動でシグナルを送るコマンドがありません。残ったプロセスを終わらせるには、
モニターの `CWD` 列で該当するものを探し、Claude Desktop でそのセッションまたはリモート
接続を閉じてください。プロセスが終了すると表示から消え、結果は `ccd-curfew history` に
残ります。

`ProtectProc` やプライベートなマウント名前空間で procfs の可視性を弱めないでください。
同じ UID のプロセスについて必要な識別情報や親子関係を確認できなければ、CCD Curfew は
自動送信を行いません。

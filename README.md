# CCD Curfew

![The ccd-curfew monitor screen listing Claude Desktop SSH workers with their status, memory, swap, Claude session state, and idle time](docs/images/monitor-plain.svg)

On a Linux host that Claude Desktop reaches over SSH, `ccd-cli` worker processes
can accumulate and keep consuming memory and swap; CCD Curfew is a per-user
Linux terminal monitor that shows them and can automatically send `SIGTERM` to
the workers of a verified Claude session that has stayed idle past the
configured threshold.

Claude Desktop が SSH で接続する Linux ホストでは `ccd-cli` のワーカープロセスが
溜まってメモリと Swap を使い続けることがあり、CCD Curfew は、それらを表示し、検証済みの
Claude セッションが設定したしきい値を超えて idle のままのとき、そのワーカーへ
`SIGTERM` を自動で送ることができる、ユーザー単位の Linux 端末モニターです。

CCD Curfew is an independent open-source project and is not affiliated with or
endorsed by Anthropic. References to Claude and Claude Desktop are used solely
to identify the software whose Linux SSH worker processes CCD Curfew monitors.

CCD Curfewは独立したオープンソースプロジェクトであり、Anthropicとの提携関係はなく、
同社による承認を受けたものではありません。本書のClaudeおよびClaude Desktopへの言及は、
CCD Curfewが監視対象とするLinux SSHワーカープロセスの提供元ソフトウェアを識別する
目的に限られます。

Choose a language / 言語を選んでください:

- English: [README_EN.md](README_EN.md)
- 日本語: [README_JP.md](README_JP.md)

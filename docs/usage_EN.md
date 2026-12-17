# Using CCD Curfew

English | [日本語](usage_JP.md)

This guide explains how to read CCD Curfew's screens and use its commands after
installation. To install, update, stop, or remove CCD Curfew, see the
[installation and operation guide](installation_EN.md). For the safety
contract, see [Safety guarantees](safety_EN.md).

The screens and outputs in this guide were produced from invented example data.
The process IDs, sizes, times, and project directories below `/home/user` are
examples, not output from a real system.

## Recommended workflow

![Recommended workflow: set auto_cleanup.enabled to false, run ccd-curfew scan, enable the service, watch ccd-curfew monitor, then set enabled to true on the settings screen](images/workflow.svg)

1. Before enabling the service, set `rules.claude_desktop_ssh.auto_cleanup.enabled`
   to `false` in `~/.config/ccd-curfew/config.json`. Automatic cleanup is enabled
   by default, so this step keeps the first run monitor-only. The
   [installation guide](installation_EN.md#configure-monitor-only-mode) shows
   how.
2. Run `ccd-curfew scan` and check that it lists the processes you expect.
3. Enable the resident service with
   `systemctl --user enable --now ccd-curfew.service`.
4. Watch `ccd-curfew monitor` for a while.
5. When the monitor-only results match your expectations, open the settings
   screen with `s` and set `enabled` to `true`.

## First check: `ccd-curfew scan`

`scan` reads `/proc` once and prints a detailed report. It does not need the
resident service and never sends a signal.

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

Unlike the resident monitor, `scan` also collects PSS and Private Dirty, which
show memory that is not shared with other processes. Use `scan --json` for
machine-readable output; its `status` field holds the same names as the
`STATUS` column. `scan` exits with status `1` when a session has been idle for
at least `idle_threshold_minutes` or something else needs attention, and
with `0` when nothing does.

The title line shows the `Auto SIGTERM` setting: `ON` or `OFF`. In this example,
automatic cleanup is disabled, so it shows `OFF`. The `STATUS` column still
shows which processes automatic cleanup would act on (`Candidate`) and why it
would not act on the others (here `TTY attached`). See
[Status values](#status-values).

## The monitor: `ccd-curfew monitor`

`monitor` attaches to the running service and shows its latest results. It
needs the service to be running; if it is not, the command tells you how to
start it.

```bash
ccd-curfew monitor
```

![The ccd-curfew monitor screen with six numbered areas](images/monitor.svg)

| No. | Area | What it shows |
|---|---|---|
| 1 | Title | The version of the running service and the time of the latest scan. |
| 2 | Auto SIGTERM | The automatic `SIGTERM` setting, `ON` or `OFF`. `(Paused)` follows it while delivery is paused. |
| 3 | Summary | The number of matching processes and their total RSS and Swap, followed by `idle_threshold_minutes`, the `ccd-cli` versions, the parent PIDs, and how the processes were launched. |
| 4 | Stats | Statistics of the memory freed by automatic cleanup (see below). |
| 5 | Process table | One row per Claude Desktop SSH worker. Here the `TTY attached` process was started from a terminal, so automatic cleanup will not act on it. |
| 6 | Key help | The current view and the available keys. |

When the service has something to report, a `Notice:` line appears below the
title.

### Process table columns

| Column | Meaning |
|---|---|
| `STATUS` | The process status. See [Status values](#status-values). |
| `PID` | The process ID. |
| `AGE` | How long the process has been running. |
| `RSS` | Resident memory. The monitor shows RSS; `scan` shows PSS in this column. |
| `SWAP` | Memory swapped out. |
| `SESSION` | The Claude session status: `idle`, `busy`, `waiting`, or `unknown`. |
| `IDLE` | How long an `idle` session has been idle. Empty for other session states. |
| `CWD` | The project directory of the session. A long path is shortened from the left, keeping its end. |

### Stats

The `Stats` area shows what automatic cleanup has freed since the service
started (`Since`). Each row covers the last day (`1d`), 7 days (`7d`), or 30
days (`30d`). `Procs` is the number of processes that exited after automatic
`SIGTERM`; `PSS` and `Swap` are their sizes measured just before delivery.
A value prefixed with `≥` is a lower bound because some sizes were unavailable.
The counts reset when the service restarts. If the service cannot read its
clock, every value, including `Since`, shows `n/a` until it can. If that
happens when the service starts, counting begins when the clock can first be
read, and `Since` shows that time.

### Keys

| Key | Action |
|---|---|
| `p` | Switch between the list of all processes (`view=all`) and the view grouped by project (`view=by project`). |
| `s` | Open the [settings screen](#settings-screen). |
| `↑` / `↓` | Scroll the process table. |
| `PgUp` / `PgDn` | Scroll one page. |
| `Home` / `End` | Jump to the top or bottom of the process table. |
| `q` | Quit the monitor. The service keeps running. |

The view grouped by project shows each project directory with its own totals:

![The monitor grouped by project, with totals for each project directory](images/monitor-by-project.svg)

## Status values

![Status transitions: Below thresh and Candidate change with session idle time; Candidate leads to Confirming, then SIGTERM and Awaiting exit, which ends as Cleared, Survived, or Attention; Paused, Rate limited, and Retry wait hold Confirming](images/states.svg)

A process starts as `Below thresh` while its Claude session is active or has
been idle for less than `idle_threshold_minutes`. Once the session has been
idle for at least the threshold, the process becomes `Candidate`, or one of
`TTY attached`, `Unverifiable`, and `Not swapped`, which name what keeps it
from automatic cleanup. `Session error` means CCD Curfew has no usable session
information for the process. These names do not depend on the `Auto SIGTERM`
setting. When automatic cleanup is enabled, a `Candidate` process moves through
`Confirming` and `Awaiting exit` to an outcome.

| Status | Meaning | What to do |
|---|---|---|
| `Below thresh` | The session is busy, waiting for input, or has been idle for less than `idle_threshold_minutes`. | Nothing. |
| `Session error` | No usable session information: the session file is missing or unreadable, its contents are invalid or do not match the process, or its idle time is implausible. | Nothing, unless it persists. Automatic cleanup does not act on the process. |
| `Candidate` | The session has been idle for at least `idle_threshold_minutes`, and the process meets every automatic `SIGTERM` condition. | Nothing. With `Auto SIGTERM: ON`, automatic cleanup acts on it. |
| `TTY attached` | The session has been idle for at least `idle_threshold_minutes`, but the process has a controlling terminal. Automatic cleanup does not act on it. | Close the session yourself if you no longer need it. |
| `Unverifiable` | The session has been idle for at least `idle_threshold_minutes`, but CCD Curfew cannot verify that Claude Desktop started the process: it has no controlling terminal, and its standard input and output are not both pipes or cannot be read. Automatic cleanup does not act on it. | Close the session yourself if you no longer need it. |
| `Not swapped` | The session has been idle for at least `idle_threshold_minutes`, but `require_swap` is `true` and the process has no swapped-out memory, or its Swap is unavailable. Automatic cleanup does not act on it. | Nothing. Close the session in Claude Desktop if you no longer need it. |
| `Confirming` | The process is eligible, and CCD Curfew is checking that it stays eligible for the whole confirmation period. | Nothing. Using the session again cancels the confirmation. |
| `Paused` | Automatic `SIGTERM` is paused. | Run `ccd-curfew resume` when you want delivery to continue. |
| `Rate limited` | The hourly signal limit has been reached. Delivery waits for the limit. | Nothing. |
| `Retry wait` | A delivery check was refused before any signal; CCD Curfew waits before confirming again. | Nothing, unless it repeats. Then check the journal. |
| `Awaiting exit` | `SIGTERM` was sent, and CCD Curfew is waiting for the process to exit. | Nothing. |
| `Cleared` | The process exited after automatic `SIGTERM`. The row disappears at the next scan. | Nothing. |
| `Survived` | The exact process was still running after the grace period. CCD Curfew does not signal it again. | See [When a process needs attention](#when-a-process-needs-attention). |
| `Attention` | CCD Curfew could not prove a safe conclusion and stopped acting on the process. | See [When a process needs attention](#when-a-process-needs-attention). |

## Settings screen

Press `s` in the monitor to open the settings screen. The service applies and
saves the changes while it keeps running. Each setting is shown by its key in
the configuration file, under the section that contains it, and the screen
describes the key that is selected.

![The settings screen with idle_threshold_minutes selected](images/settings.svg)

The keys are under `rules.claude_desktop_ssh` in the configuration file.

| Key | Meaning | Range |
|---|---|---|
| `idle_threshold_minutes` | How long a session must be idle before its process leaves `Below thresh`, in minutes. The line below the value shows it in days, hours, and minutes as you type. | 5–43200 (5 minutes to 30 days) |
| `auto_cleanup.enabled` | Whether CCD Curfew sends automatic `SIGTERM` to eligible processes. | `true` or `false` |
| `auto_cleanup.require_swap` | When `true`, only processes that have memory swapped out are eligible. | `true` or `false` |
| `auto_cleanup.confirmation_seconds` | How long a process must stay eligible before delivery, in seconds. | 5–600 |
| `auto_cleanup.max_batch_size` | The most processes that receive automatic `SIGTERM` at one time. `0`, the default, means no limit. | 0–64 |
| `auto_cleanup.max_signals_per_hour` | The most automatic `SIGTERM` signals sent in any hour. `0`, the default, means no limit. When a limit is reached, the waiting processes show `Rate limited`. Signals already sent in the last hour still count after you change it. | 0–1024 |

Move between the fields with `Tab`, `↑`, or `↓`, and press `Space` to toggle a
value or start editing a number. While editing a number, type digits and press
`Enter` to accept it or `Esc` to cancel the edit. To save, move to
`Apply and save` and press `Enter`. `Esc` closes the screen; if you have unsaved
changes, it asks whether to save or discard them.

The settings screen fills the terminal. A notice, such as an input error,
appears below `Apply and save` without moving any other line; a notice too long
for the free lines ends with `…`. On a short terminal, the screen first drops
blank lines, then the description of the selected key, and then shows only the
lines around the selected one.

If the service was started with an idle threshold on its command line, the
screen shows both the saved and the effective threshold. The saved value takes
effect the next time the service starts without that option.

## Routine commands

### `ccd-curfew status`

`status` prints a short summary of the service:

```text
CCD Curfew daemon v0.2.0: running  pid=1532  uid=1000  paused=false  ready=true
Policy: enabled=true  require_swap=false  confirmation_seconds=30  max_batch_size=0 (no limit)  max_signals_per_hour=0 (no limit)
State: candidates=2  retained=14  clients=1  workers=6  scan=18ms
```

`automation` shows whether automatic cleanup is enabled, and `paused` whether it
is paused. The exit status tells whether anything needs you; the
[installation guide](installation_EN.md#routine-controls) lists the exit
statuses.

### `ccd-curfew pause` and `ccd-curfew resume`

`pause` stops new automatic `SIGTERM` delivery while monitoring continues.
`resume` allows delivery again. Pausing is useful before an update or while you
investigate something.

```bash
ccd-curfew pause
ccd-curfew resume
```

### `ccd-curfew history`

`history` lists the retained outcomes of automatic cleanup:

```text
2026-10-11T22:41:07Z  pid=39114  rule=claude-desktop-ssh  status=confirmed_exited
2026-10-12T03:15:52Z  pid=40876  rule=claude-desktop-ssh  status=confirmed_exited
2026-10-12T14:29:41Z  pid=46120  rule=claude-desktop-ssh  status=attention_required  reason=survivor
Journal: journalctl --user -u ccd-curfew.service
```

`confirmed_exited` means `Cleared`. `attention_required` with
`reason=survivor` means `Survived`. Details of each event are in the user
journal.

## When a process needs attention

When a process survives `SIGTERM`, the monitor shows `Survived` and a notice:

![The monitor showing a Survived process and a notice that one process survived SIGTERM](images/monitor-survived.svg)

`ccd-curfew status` reports the same notice and exits with status `1`:

```text
CCD Curfew daemon v0.2.0: running  pid=1532  uid=1000  paused=false  ready=true
1 process(es) survived SIGTERM; check the journal: journalctl --user -u ccd-curfew.service
Policy: enabled=true  require_swap=false  confirmation_seconds=30  max_batch_size=0 (no limit)  max_signals_per_hour=0 (no limit)
State: candidates=1  retained=14  clients=1  workers=6  scan=18ms
```

CCD Curfew never retries a surviving process and never sends `SIGKILL`. It has
no manual signal command. To end the process, find its project in the `CWD`
column, then close the corresponding session or remote connection in Claude
Desktop. When the process exits, its row disappears, and `ccd-curfew history`
keeps the outcome.

`Attention` means that CCD Curfew could not prove a safe conclusion, for
example because the evidence it needs was unavailable. Check
`ccd-curfew history` and the user journal:

```bash
journalctl --user -u ccd-curfew.service -n 100 --no-pager
```

For other problems, see the troubleshooting section of the
[installation guide](installation_EN.md#troubleshooting).

## Related documents

- [README](../README_EN.md)
- [Installation and operation guide](installation_EN.md)
- [Safety guarantees](safety_EN.md)
- [Security policy](../SECURITY_EN.md)

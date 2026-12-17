# CCD Curfew installation and operation

English | [日本語](installation_JP.md)

This guide covers a new installation for one unprivileged Linux user.
Installation does not enable, start, or restart the user service.

## Requirements

- Linux on `amd64` or `arm64`
- systemd user services for resident monitoring
- `curl` or `wget`, `sha256sum`, and `tar`
- GitHub CLI (`gh`) when verifying artifact attestations
- Debian or Ubuntu when using the `.deb` package

Run CCD Curfew as the same user that owns the Claude Desktop SSH workers. Do not
run the service as root.

Before installation, confirm that `XDG_RUNTIME_DIR` is an absolute private
directory owned by the current user:

```bash
printf '%s\n' "$XDG_RUNTIME_DIR"
stat -c '%U %a %n' "$XDG_RUNTIME_DIR"
```

## Choose an installation method

Use the Debian package when you want files tracked by the package manager. Use
the release archive on other Linux distributions, or when you cannot or do not
want to install a system package; you place its files yourself.

Neither method needs network access during installation. To install on a host
without Internet access, download and verify the files on a host that has
access, copy the verified files to the target host, and install there.

### Debian or Ubuntu package

Download the package and checksum set. `version` names the release to install:

```bash
mkdir -p "$HOME/Downloads/ccd-curfew-install"
cd "$HOME/Downloads/ccd-curfew-install"
version=0.2.0
arch=$(dpkg --print-architecture)
base_url="https://github.com/lc-tyabuta/ccd-curfew/releases/download/v${version}"
curl -fLO "$base_url/ccd-curfew_${version}_${arch}.deb"
curl -fLO "$base_url/ccd-curfew-${version}-checksums.txt"
```

Verify the publisher workflow and file checksum before installation:

```bash
gh attestation verify "ccd-curfew_${version}_${arch}.deb" --repo lc-tyabuta/ccd-curfew
gh attestation verify "ccd-curfew-${version}-checksums.txt" --repo lc-tyabuta/ccd-curfew
sha256sum --check --ignore-missing "ccd-curfew-${version}-checksums.txt"
```

Inspect and install:

```bash
dpkg-deb --info "ccd-curfew_${version}_${arch}.deb"
dpkg-deb --contents "ccd-curfew_${version}_${arch}.deb"
sudo apt install "./ccd-curfew_${version}_${arch}.deb"
```

The package installs:

- `/usr/bin/ccd-curfew`
- `/usr/lib/systemd/user/ccd-curfew.service`
- `/usr/share/doc/ccd-curfew/`

It contains no service-capable maintainer scripts and does not enable or start
the user service.

### Release archive

Download the archive and checksum set. Set `version` to the release to install
and `arch` to `amd64` on `x86_64` or to `arm64` on `aarch64`, matching
`uname -m`:

```bash
mkdir -p "$HOME/Downloads/ccd-curfew-install"
cd "$HOME/Downloads/ccd-curfew-install"
version=0.2.0
arch=amd64
base_url="https://github.com/lc-tyabuta/ccd-curfew/releases/download/v${version}"
curl -fLO "$base_url/ccd-curfew-${version}-linux-${arch}.tar.gz"
curl -fLO "$base_url/ccd-curfew-${version}-checksums.txt"
```

Verify the publisher workflow and file checksum before installation:

```bash
gh attestation verify "ccd-curfew-${version}-linux-${arch}.tar.gz" --repo lc-tyabuta/ccd-curfew
gh attestation verify "ccd-curfew-${version}-checksums.txt" --repo lc-tyabuta/ccd-curfew
sha256sum --check --ignore-missing "ccd-curfew-${version}-checksums.txt"
```

When installing on another host, copy the archive and
`ccd-curfew-<version>-checksums.txt` to it and run the `sha256sum` command again
there.

In the directory that contains the archive, set `version` and `arch` as above,
then extract the archive and place its files:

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

These commands place files only under:

- `~/.local/bin/ccd-curfew`
- `~/.config/systemd/user/ccd-curfew.service`
- `~/.config/systemd/user/ccd-curfew.service.d/10-local-bin.conf`, which points
  the unit at `~/.local/bin/ccd-curfew`
- `~/.local/share/doc/ccd-curfew/`

They do not enable, start, or restart the service.

## Configure monitor-only mode

Create the private configuration directory and copy the installed example:

```bash
install -d -m 0700 "$HOME/.config/ccd-curfew"
example="$HOME/.local/share/doc/ccd-curfew/config.example.json"
if [ -f /usr/share/doc/ccd-curfew/config.example.json ]; then
  example=/usr/share/doc/ccd-curfew/config.example.json
fi
install -m 0600 "$example" "$HOME/.config/ccd-curfew/config.json"
```

The example enables automatic cleanup, as do the defaults used when no
configuration file exists. Edit the file and set automatic cleanup to `false`
for the first run so that enabling the service does not start automatic
`SIGTERM`:

```json
"auto_cleanup": {
  "enabled": false
}
```

Keep the other keys from the example. Validate permissions and run an independent
read-only scan:

```bash
stat -c '%U %a %n' "$HOME/.config/ccd-curfew/config.json"
ccd-curfew scan
```

Review every matching executable and launch mode before continuing. A scan does
not require the daemon and never sends a signal.

## Enable resident monitoring explicitly

Inspect the effective unit first:

```bash
systemctl --user daemon-reload
systemctl --user cat ccd-curfew.service
```

For a Debian package, the final command should be `/usr/bin/ccd-curfew daemon`.
For a release archive installation it should be `%h/.local/bin/ccd-curfew daemon`.

Opt in to the service and inspect its state:

```bash
systemctl --user enable --now ccd-curfew.service
systemctl --user status ccd-curfew.service
ccd-curfew status
journalctl --user -u ccd-curfew.service -n 100 --no-pager
```

With `auto_cleanup.enabled=false`, this remains monitor-only. Use
`ccd-curfew monitor` for the terminal view. After sufficient observation, open
settings with `s` or edit the configuration if you decide to enable automatic
cleanup. Missing or uncertain safety evidence always fails closed.

### Keep monitoring after logout

The service runs under your systemd user manager. Check whether lingering is
enabled for your account:

```bash
loginctl show-user "$USER" -p Linger
```

With `Linger=no`, systemd starts the user manager when your first login session
opens and stops it, together with the service, when your last login session
closes. Every SSH connection counts as a login session, including the one that
Claude Desktop opens. Claude Desktop SSH workers stay in their login session and
can keep running after it closes, but CCD Curfew does not monitor them until you log in
again.

To keep the user manager and the service running without a login session,
enable lingering:

```bash
loginctl enable-linger "$USER"
loginctl show-user "$USER" -p Linger
```

Depending on the host's policy, this command may ask for an administrator's
authorization or be refused. If you cannot enable lingering yourself, ask the
host's administrator. Without lingering, monitoring stops whenever you have no
login session.

## Routine controls

```bash
ccd-curfew status
ccd-curfew monitor
ccd-curfew history
ccd-curfew pause
ccd-curfew resume
```

`pause` prevents new automatic delivery while monitoring continues. A pause,
resume, or settings update joins any in-progress delivery decision before it
returns.

`ccd-curfew status` reports its result through the exit status:

| Exit | Meaning |
|---|---|
| `0` | The daemon is running and nothing requires the operator. |
| `1` | The daemon is running and something requires the operator. |
| `2` | Status could not be determined: usage error, unreachable daemon, or failed request. |
| `3` | The daemon is running and healthy, but automatic `SIGTERM` is paused. |

When more than one applies, the precedence is `2` > `1` > `3` > `0`.

### Check at login

The service cannot tell you that it has stopped. To notice a stopped or
unhealthy service without remembering to run `ccd-curfew status`, add a check
to the startup file of your interactive shell, for example at the end of
`~/.bashrc`:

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

Keep the `case $- in *i*)` condition. Non-interactive SSH sessions, such as
`scp`, `sftp`, and the remote server that Claude Desktop starts over SSH, can
also read the shell startup file, and any output there can break them.

Without lingering, logging in starts your user manager and the service, so the
first `status` request can fail while the service is still starting; the
example therefore checks a second time after three seconds. When the service is
running but does not respond, each request waits up to about eight seconds, so
the check can delay a login by up to about twenty seconds.

The check runs only when you start an interactive shell. It cannot report an
outage while nobody logs in, and it does not help users who connect only
through Claude Desktop. Monitoring of the user manager itself and of host
memory belongs to the host's own monitoring.

## Update

Pause automatic delivery before replacing files:

```bash
ccd-curfew pause
```

For a Debian package, repeat the download and verification steps with the new
`version`, then run:

```bash
sudo apt install "./ccd-curfew_${version}_${arch}.deb"
systemctl --user daemon-reload
systemctl --user restart ccd-curfew.service
ccd-curfew status
```

The package does not reload your user service manager. Without
`daemon-reload`, the restart runs the new executable with the unit settings of
the previous version.

For a release archive installation, repeat the download, verification, and
extract-and-place steps, then run:

```bash
systemctl --user restart ccd-curfew.service
ccd-curfew status
```

Review the effective policy before running `ccd-curfew resume`.

## Stop and remove

Stop and disable the user service explicitly:

```bash
systemctl --user disable --now ccd-curfew.service
```

Remove a Debian installation with:

```bash
sudo apt remove ccd-curfew
```

For a release archive installation, remove only the documented files:

<!-- archive-remove:begin -->
```bash
rm "$HOME/.config/systemd/user/ccd-curfew.service"
rm -f "$HOME/.config/systemd/user/ccd-curfew.service.d/10-local-bin.conf"
rm "$HOME/.local/bin/ccd-curfew"
rm -rf "$HOME/.local/share/doc/ccd-curfew"
systemctl --user daemon-reload
```
<!-- archive-remove:end -->

User configuration at `~/.config/ccd-curfew/config.json` and runtime state at
`~/.local/state/ccd-curfew/runtime-state.json` are not automatically removed.
Inspect them and decide separately whether to retain or delete them.

## Task limits

The kernel counts each process and each thread as a task. The unit limits the
service to `TasksMax=64` tasks and sets `GOMAXPROCS=4`, which bounds the
threads the Go runtime uses to run code in parallel. Together with up to 16
concurrent `ccd-curfew` clients and a reserve for the runtime and the service's
own workers, the service needs at most 36 tasks (`GOMAXPROCS` plus 32), and it
normally uses about ten.

Keep both values unchanged regardless of how many CPUs the host has. Without
`GOMAXPROCS`, Go would start as many parallel threads as the host has CPUs and,
on a host with a few hundred CPUs, fail to start within `TasksMax=64`. The
service runs a single scan loop with a bounded number of workers, so more
parallel threads add memory without making it faster. Do not change
`GOMAXPROCS`. The number of monitored processes does not change the number of
threads either, so do not change `TasksMax` because of the CPU count or the
number of monitored processes.

The unit's limit is not the only one. All tasks of your user share the user
slice's `TasksMax` and the per-user process limit (`ulimit -u`). Check both
limits and your usage while you work as usual, for example with Claude Desktop
connected:

```bash
systemctl show "user-$(id -u).slice" -p TasksMax -p TasksCurrent
ulimit -u
ps -L -u "$USER" --no-headers | wc -l
```

The headroom is the smaller of the two limits minus your usual task count.
`infinity` and `unlimited` mean that a limit does not apply. Change the unit's
`TasksMax` only when the headroom is smaller than 64. In that case, set it below
the headroom and to at least 36, so the service cannot use up the tasks that
your other processes need. If the headroom is smaller than 36, ask the host's
administrator to raise your user's limit.

| Host | User slice `TasksMax` | `ulimit -u` | Usual tasks | Headroom | Action |
|---|---|---|---|---|---|
| Default settings | `12288` | `31000` | `500` | `11788` | Keep the defaults. |
| Shared server whose administrator lowered `nproc` | `12288` | `256` | `200` | `56` | Set `TasksMax=48`. |
| Server whose administrator lowered the user slice's `TasksMax` | `150` | `31000` | `130` | `20` | Ask the administrator to raise the limit. |

Change the value with a drop-in instead of editing the unit file, for example:

```bash
mkdir -p "$HOME/.config/systemd/user/ccd-curfew.service.d"
printf '[Service]\nTasksMax=48\n' > "$HOME/.config/systemd/user/ccd-curfew.service.d/20-tasks.conf"
systemctl --user daemon-reload
systemctl --user restart ccd-curfew.service
```

When you stop and remove CCD Curfew, also remove the drop-in you created. Do
not put an empty `Environment=` line in a drop-in: it removes every earlier
`Environment=` setting of the unit, including `HOME`, `GOMEMLIMIT`, and
`GOMAXPROCS`.

Check the effective values, the current task count, and how many times the
unit's limit refused a new task since the service last started (`max` in
`pids.events`):

```bash
systemctl --user show ccd-curfew.service -p TasksMax -p TasksCurrent -p LimitNPROC -p Environment
cat "/sys/fs/cgroup$(systemctl --user show ccd-curfew.service -p ControlGroup --value)/pids.events"
```

When the service cannot create a thread, it exits with
`runtime: failed to create new OS thread (have N already; errno=11)` in the
journal and systemd starts it again. If `N` is close to the unit's `TasksMax`,
the service reached the unit's limit; with the default values, report this as a
bug. If `N` is well below it, your user reached the user slice's limit or
`ulimit -u`, and raising the unit's `TasksMax` does not help. End processes
that you no longer need or ask the administrator to raise your user's limit.

## Troubleshooting

If the daemon is unavailable:

```bash
systemctl --user status ccd-curfew.service
systemctl --user cat ccd-curfew.service
journalctl --user -u ccd-curfew.service -n 100 --no-pager
```

When the service fails, systemd starts it again without a limit on the number
of attempts. On systemd 254 or later, the wait between attempts grows from 10
seconds to at most 10 minutes, so once the cause is removed the service returns
within about 10 minutes without any action. systemd 253 and older ignore the
growing wait and retry every 10 seconds; the journal then records a failed
start every 10 seconds until the cause is removed. To start at once after you
fix the cause, run `systemctl --user restart ccd-curfew.service`.

The service runs with an out-of-memory score adjustment of `100`, the lowest
value an unprivileged user service can set. When the host runs out of memory,
the kernel may still stop the service before larger processes; systemd starts
it again as described above.

If `ccd-curfew` is not found after a release archive installation, use its
absolute path or add `$HOME/.local/bin` to `PATH`.

`Attention` means CCD Curfew could not prove a safe conclusion. `Survived` means
an exact identity remained after the automatic `SIGTERM` grace period. CCD
Curfew does not retry that identity or escalate to `SIGKILL`; inspect
`ccd-curfew history` and the user journal.

CCD Curfew has no manual signal command. To end a surviving process, close the
corresponding session or remote connection in Claude Desktop, using the
monitor's `CWD` column to identify it. Once the process exits, its row
disappears and `ccd-curfew history` retains the outcome.

Do not weaken procfs visibility with `ProtectProc` or a private mount namespace.
CCD Curfew refuses automatic delivery when required same-UID identity or topology
evidence is unavailable.

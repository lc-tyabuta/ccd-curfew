# Changelog

All notable changes to CCD Curfew are documented in this file. Each section is
titled with the public version number only; the release date is recorded in the
corresponding GitHub Release.

## v0.2.0

- `rules.claude_desktop_ssh.idle_threshold_minutes` sets how long a Claude
  session must be idle before its processes can receive automatic `SIGTERM`, in
  minutes from 5 to 43200 (30 days). It replaces `idle_threshold_hours`, which
  is still read when `idle_threshold_minutes` is absent.
- The `--idle-threshold` option of `ccd-curfew scan` and `ccd-curfew daemon`
  requires a unit: `m`, `h`, or `d`.
- The monitor's settings screen shows each setting by its configuration key,
  under the section that contains it, and describes the selected key. It shows
  `enabled` and `require_swap` as `true` or `false`.
- The monitor's settings screen fills the terminal and shows a notice below
  `Apply and save` without moving other lines. On a short terminal it drops
  blank lines, then the key description, and then shows only the lines around
  the selected setting.
- The monitor's settings screen shows the `idle_threshold_minutes` value being
  typed as days, hours, and minutes.
- The monitor's settings screen can change
  `rules.claude_desktop_ssh.auto_cleanup.max_batch_size` and
  `rules.claude_desktop_ssh.auto_cleanup.max_signals_per_hour`.
- `max_batch_size` and `max_signals_per_hour` accept 0, which means no limit,
  and both default to 0.
- The `Policy:` line of `ccd-curfew status` shows `enabled`, `require_swap`,
  `confirmation_seconds`, `max_batch_size`, and `max_signals_per_hour` by
  their configuration keys and values, and shows a limit of 0 as
  `0 (no limit)`. Its first line no longer shows `automation=`.
- The summary of `ccd-curfew scan` and `ccd-curfew monitor` shows the idle
  threshold as `idle_threshold_minutes: <minutes> (<days, hours, minutes>)`.
- When the running service is from another version, `ccd-curfew monitor`,
  `status`, `pause`, `resume`, and `history` advise restarting it instead of
  starting it.
- The Debian package update steps in the installation guide run
  `systemctl --user daemon-reload` before restarting the service.
- The README opens with an image of the monitor and a sentence on the problem
  CCD Curfew addresses. `README.md`, shown on the repository page, has them too.
- Release files carry the version in their names:
  `ccd-curfew_<version>_<arch>.deb`, `ccd-curfew-<version>-linux-<arch>.tar.gz`,
  which unpacks into `ccd-curfew-<version>-linux-<arch>/`, and
  `ccd-curfew-<version>-checksums.txt`. `make package-local` names its Debian
  package the same way. The download commands in the README and the
  installation guide set `version` to the release they download.

## v0.1.0

Initial public release.

- Per-user Linux terminal monitor and resident systemd user service for Claude
  Desktop SSH remote workers.
- Automatic `SIGTERM` for workers of a verified idle Claude session after a
  confirmation period, with process identity revalidated through Linux pidfd
  immediately before delivery. `SIGKILL` is never sent.
- `scan`, `monitor`, `status`, `pause`, `resume`, `history`, and `daemon`
  commands.
- Process statuses name why automatic cleanup will or will not act on a
  process: `Below thresh`, `Session error`, `Candidate`, `TTY attached`,
  `Unverifiable`, and `Not swapped`. The names do not depend on whether
  automatic cleanup is enabled, and the `status` field of `scan --json` uses
  the same names.
- The `scan` and `monitor` title line shows the automatic `SIGTERM` setting as
  `Auto SIGTERM: ON` or `OFF`, followed by `(Paused)` while the service has
  paused delivery. The monitor's `Stats` pane shows `n/a` in every value while
  the statistics are unavailable.
- Reclaim statistics begin when the service can first read its boot-relative
  clock, even if the clock is unavailable at startup.
- The service starts again after a previous instance was killed before it
  could remove its socket.
- The systemd user unit keeps restarting the service after a failure. The wait
  between attempts grows from 10 seconds to at most 10 minutes on systemd 254
  or later; older systemd retries every 10 seconds.
- The systemd user unit bounds the service's resources: `GOMAXPROCS=4` within
  `TasksMax=64`, so the service starts on hosts with many CPUs;
  `GOMEMLIMIT=96MiB` below `MemoryHigh=128M`, so the Go runtime collects
  garbage before the kernel reclaims and throttles the service; and
  `OOMScoreAdjust=100`, the lowest value an unprivileged user service can set.
- Release archives and Debian packages for `amd64` and `arm64`, published with
  checksums and GitHub Artifact Attestations. The public source contains only
  what is needed to build, package, and release CCD Curfew; `make check` builds
  the executable and verifies the Debian package for the current architecture.
- Building from source requires Go 1.26.12 or later; release binaries are built
  with Go 1.26.12.
- README, security policy, installation and operation guide, and safety
  guarantees in English and Japanese, and a usage guide in both languages with
  screen images of the monitor, its statuses, and the settings screen. The
  installation guide explains lingering, task limits, and a shell startup check
  that reports a stopped, paused, or attention-requiring service when you log
  in interactively.

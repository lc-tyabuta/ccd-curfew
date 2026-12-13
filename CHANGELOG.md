# Changelog

All notable changes to CCD Curfew are documented in this file. Each section is
titled with the public version number only; the release date is recorded in the
corresponding GitHub Release.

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

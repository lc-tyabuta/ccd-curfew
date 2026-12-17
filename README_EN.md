# CCD Curfew

![The ccd-curfew monitor screen listing Claude Desktop SSH workers with their status, memory, swap, Claude session state, and idle time](docs/images/monitor-plain.svg)

English | [日本語](README_JP.md)

On a Linux host that Claude Desktop reaches over SSH, `ccd-cli` worker
processes can accumulate and keep consuming memory and swap. CCD Curfew is a
per-user Linux terminal monitor for Claude Desktop SSH remote workers. It
explains accumulated worker processes and can automatically send a carefully
revalidated `SIGTERM` when a verified Claude session has remained idle past the
configured threshold.

CCD Curfew is an independent open-source project and is not affiliated with or
endorsed by Anthropic. References to Claude and Claude Desktop are used solely
to identify the software whose Linux SSH worker processes CCD Curfew monitors.

## Supported environment

- Linux on `amd64` or `arm64`
- systemd user services for resident monitoring
- Go 1.26.12 or later when building from source
- Claude Desktop SSH workers installed directly below
  `~/.claude/remote/ccd-cli/<version>`

CCD Curfew runs without root and inspects only processes whose real, effective,
saved, and filesystem UIDs all match its own effective UID.

## Safety first

Observation is read-only. Automatic cleanup is available only for the built-in
Claude Desktop SSH rule and only after every eligibility and delivery-safety
check succeeds. CCD Curfew:

- identifies a process by PID, UID, start time, and executable path, never PID
  alone;
- sends signals only through Linux pidfd and never falls back to PID signaling;
- supports automatic `SIGTERM` only and never sends `SIGKILL`;
- persists a durable delivery intent before the signal syscall;
- fails closed when identity, ownership, topology, session, or required Swap
  evidence is unavailable;
- does not collect conversation content, environment variables, full command
  lines, or working directories in operational events.

Automatic cleanup is enabled by default: with no configuration file, or with
the installed example configuration unchanged,
`rules.claude_desktop_ssh.auto_cleanup.enabled` is `true`. Installation never
enables or starts the service, and enabling the service starts
resident monitoring and automatic `SIGTERM` together. To observe your workload
first, set `auto_cleanup.enabled` to `false` before enabling the service. See
[Safety guarantees](docs/safety_EN.md) for the high-level contract.

## Install

Debian and Ubuntu users can install the native package. `version` names the
release to install:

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

The package installs the binary and user unit but does not enable or start the
service. On other Linux distributions, or without root access, install from the
release archive by extracting it and placing its files as described in the
guide. Neither method needs network access during installation: on a host
without Internet access, download and verify the files elsewhere and copy them
over.

Read the [installation and operation guide](docs/installation_EN.md) before
enabling the service. It covers the package and archive methods, provenance checks,
monitor-only setup, service enablement, updates, stopping, removal, and
troubleshooting.

## Monitor-only first run

Because automatic cleanup is enabled by default, a monitor-only first run
requires a configuration change before the service is enabled. Copy the
installed example to `~/.config/ccd-curfew/config.json`, change
`rules.claude_desktop_ssh.auto_cleanup.enabled` from `true` to `false`, and
check the configuration permissions. Then run an independent read-only scan:

```bash
ccd-curfew scan
```

After reviewing the findings, explicitly enable the resident service:

```bash
systemctl --user enable --now ccd-curfew.service
ccd-curfew status
ccd-curfew monitor
```

Enabling the service is the explicit opt-in to resident operation. With
`auto_cleanup.enabled` set to `false`, the service only monitors. Without that
change, it also starts automatic `SIGTERM` for eligible workers. Enable
automatic cleanup from the settings screen (`s`) only after monitor-only output
matches the processes you expect.

## Commands

```text
ccd-curfew daemon     Run the supervised foreground service
ccd-curfew status     Show daemon health, policy, candidates, and counters
ccd-curfew monitor    Attach the terminal monitor to the daemon
ccd-curfew pause      Pause new automatic delivery while monitoring continues
ccd-curfew resume     Resume automatic delivery
ccd-curfew history    Show retained automatic-cleanup outcomes
ccd-curfew scan       Perform an independent read-only detailed scan
```

The resident monitor shows current RSS and Swap. An independent `scan` also
collects PSS and Private Dirty. The title line shows the automatic `SIGTERM`
setting as `Auto SIGTERM: ON` or `OFF`. Status terminology includes
`Below thresh`, `Session error`, `Candidate`, `TTY attached`, `Unverifiable`,
`Not swapped`, `Confirming`, `Paused`, `Rate limited`, `Retry wait`,
`Awaiting exit`, `Cleared`, `Survived`, and `Attention`.

The [usage guide](docs/usage_EN.md) explains the monitor screen, each status,
the settings screen, and the routine commands with screen images.

## Configuration

The default configuration path is:

```text
~/.config/ccd-curfew/config.json
```

The complete supported shape is in [config.example.json](config.example.json).
Its values are the defaults used when no configuration file exists, including
`auto_cleanup.enabled` set to `true`.
Keep the configuration directory private (`0700`) and the file private (`0600`).
The terminal settings screen, opened with `s`, shows the settings by their
configuration keys and can update them while the daemon is running:
`idle_threshold_minutes`, and under `auto_cleanup`, `enabled`, `require_swap`,
`confirmation_seconds`, and the limits on automatic `SIGTERM` per batch
(`max_batch_size`, 0–64) and per hour (`max_signals_per_hour`, 0–1024). A limit
of 0, the default, means no limit.

The idle threshold, `rules.claude_desktop_ssh.idle_threshold_minutes`, is a
whole number of minutes from 5 to 43200 (30 days). A file written by an
earlier version may still contain `idle_threshold_hours`: it is read as hours
when `idle_threshold_minutes` is absent and ignored when both are present.
Saving from the settings screen writes only `idle_threshold_minutes`.

## Build and verify

```bash
make check
```

`make check` builds `bin/ccd-curfew` and, when `dpkg-deb` is available, the
Debian package for the current architecture, and verifies that the package
version and binary match the source build. The test suite and development
checks are kept in the development repository and run before each release
snapshot is published.

## Support and security

Use [GitHub Issues](https://github.com/lc-tyabuta/ccd-curfew/issues) for bugs and
general questions. Only the latest public release is supported, on a best-effort
basis without response-time commitments.

Do not report vulnerabilities in a public Issue. Follow [SECURITY_EN.md](SECURITY_EN.md)
and use GitHub Private vulnerability reporting.

Code pull requests are not normally merged because public releases are verified
snapshots from a private development repository.

## License and development disclosure

CCD Curfew is licensed under the [MIT License](LICENSE). Bundled dependency and
data notices are in [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES).

AI coding-assistance tools were used during development; the maintainer reviews
and tests the resulting changes.

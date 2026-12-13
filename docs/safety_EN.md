# Safety guarantees

English | [日本語](safety_JP.md)

CCD Curfew begins with read-only observation. Its production signal surface is
limited to rule-authorized automatic `SIGTERM` for verified Claude Desktop SSH
workers. There is no manual signal command, PID-based fallback, or `SIGKILL`.

## Process scope and identity

- CCD Curfew inspects and acts only when all four Linux UID fields—real,
  effective, saved, and filesystem—match its own effective UID.
- A PID is never an identity by itself. The live identity includes PID, UID,
  procfs start time, and executable path.
- Process directories and required procfs evidence are read with descriptor-
  relative, no-follow operations to prevent path replacement from combining
  evidence from different process generations.
- Ownership uncertainty or incomplete topology prevents automatic delivery.

## Automatic eligibility

The built-in rule matches only a direct child executable below the normalized
current user's `~/.claude/remote/ccd-cli` installation root. Automatic cleanup
also requires:

1. a verified `idle` Claude session at or above the configured threshold;
2. a high-confidence Claude Desktop launch mode;
3. continuous eligibility for the configured confirmation interval;
4. known positive Swap at every required boundary when `require_swap=true`;
5. session metadata bound to the exact PID and procfs start time.

Busy, waiting, missing, stale, malformed, insecure, unsupported, or otherwise
unverifiable session evidence is not eligible. Missing or unknown required Swap
evidence also fails closed.

## Signal delivery

- Targets are frozen as immutable exact identities before delivery. A newly
  appearing process never joins or invalidates that batch.
- Immediately before delivery, CCD Curfew revalidates cancellation, effective
  UID, exact identity, current rule eligibility, complete topology, and the
  rule-owned descendant policy.
- The Claude Desktop SSH rule permits parent-only automatic `SIGTERM`; descendants
  are never added as separate targets.
- A durable automatic-delivery intent is persisted and synced before the signal
  syscall. Persistence failure means no signal.
- Signals are sent only through Linux pidfd. If pidfd is unavailable or exact
  identity cannot be revalidated, delivery is refused.
- An identity with a committed intent or attempted signal is never selected for
  another automatic attempt.

`SIGTERM` success is not treated as process exit. CCD Curfew observes the exact
identity afterward and records `Cleared`, `Survived`, or `Attention`. It never
escalates to `SIGKILL`.

## Private state and control

Configuration, runtime state, and the Unix socket live in private per-user
directories. Configuration and state opens reject unsafe ownership, modes,
links, file types, oversized data, unknown fields, and stale revisions. The
socket accepts only the same UID through `SO_PEERCRED` and exposes no arbitrary
signal operation.

Pause, settings updates, and shutdown establish a barrier that prevents new
delivery intent and joins any current delivery worker before completing.

## Data minimization

Operational events never include executable paths, working directories, full
command lines, environment values, conversation content, or raw terminal input.
Session inspection decodes only the identity-bound PID, process start value,
status, and status timestamp required for eligibility.

Terminal output neutralizes control and bidirectional formatting characters.
JSON output remains structurally encoded.

## Operator responsibility

Installation does not enable or start the service. Enabling the
service is the explicit opt-in to resident operation. Automatic cleanup is
enabled by default: with no configuration file, or with the example
configuration unchanged, `auto_cleanup.enabled` is `true`, so enabling the
service starts resident monitoring and automatic `SIGTERM` together. To confirm
monitor-only results first, set `auto_cleanup.enabled=false` before enabling the
service, and enable automatic cleanup only after the results match the processes
you expect.
Do not weaken procfs visibility: if CCD Curfew cannot obtain required identity or
topology evidence, automatic delivery remains blocked.

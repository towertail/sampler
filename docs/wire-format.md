# Towertail Sampler — Spec

A tiny Go binary that runs on each monitored server, reads OS metrics via `gopsutil`, and emits one JSON sample per invocation (one-shot) or one JSON line per interval (streaming). The Mac app bundles all target binaries, pushes the right one to `~/.towertail/towertail-sampler` on first connect, and invokes it over SSH.

This document replaces the earlier `probe.sh` design in [`PLAN.md`](https://github.com/towertail/towertail/blob/main/docs/PLAN.md). For the rationale behind choosing an sampler over raw-SSH command parsing, see the session summary in that file's §4 intro.

---

## 1. Goals & non-goals

**Goals.** One uniform sample schema across Linux / macOS / BSD; single round-trip per poll; sub-10MB static binary; no host-side dependencies beyond the binary itself; runs fine as the SSH-authenticated non-root user for the metrics Towertail needs (CPU, mem, disk, net, top-N processes).

**Non-goals for v1.** Root-only collectors that require kernel capabilities the SSH user doesn't have: per-process **I/O** counters across all users, per-process open-fd enumeration across all users, disk SMART, temperature. No listening socket. No plugin system. No metric aggregation on the host — the Mac app decimates and stores.

---

## 2. Binary name & location

- **Binary name:** `towertail-sampler`
- **Install path on remote:** `~/.towertail/bin/towertail-sampler`. The app or `scripts/install.sh` puts it there. The app bootstrap in §6 still uses the old path `~/.towertail/towertail-sampler` until the app changes.
- **Version/metadata file:** `~/.towertail/towertail-sampler.version` — one line, the SHA-256 of the binary the app uploaded.
- **Working dir on invocation:** `$HOME`.

The `stream`, `scan` and `push` modes write no file. The `--once` mode writes `agents-cache.json`, `nfs.state.json` and `panics-cache.json` only. The background mode (`start`, §3.5) keeps these files under `~/.towertail/`:

| File | Use |
| --- | --- |
| `bin/towertail-sampler` | The binary. |
| `sampler.lock` | `flock` while the process runs. |
| `sampler.pid` | The pid of the process. |
| `sampler.log`, `sampler.log.1` | The log. Each file has 5 MB at most, and there is one old file. |
| `sampler.json` | The saved start config. It has no token. Mode 0600. It holds `no_proc_cwd` and `no_nfs_log` (§3.5). An old file without the key sends the folders. |
| `sampler.token` | The sampler token. Mode 0600. |
| `sampler.state.json` | The result of the last push, written by the running process. Mode 0600. |
| `agents-cache.json` | The one-shot cache of agent details (§4, `agents`). Mode 0600. |
| `nfs.state.json` | The NFS activity of the `--once` mode: the ring of minute buckets, the mount set as hashes, and the time of the last kernel log read. Mode 0600. |
| `panics-cache.json` | The parsed panic reports of the `--once` mode, by file name and size. Mode 0600. |

---

## 3. Invocation modes

### 3.1 One-shot (default for v1)

```
~/.towertail/towertail-sampler --once
```

Collects one sample, prints one JSON object on stdout, exits 0. Exit non-zero on fatal collection error (unlikely — partial data is preferred over failure).

Used by the app like: `ssh host '~/.towertail/towertail-sampler --once'`. Combined with `ControlMaster` this is one TCP round-trip per poll and matches a 10-second cadence trivially.

### 3.2 Streaming (M4+ / opt-in)

```
~/.towertail/towertail-sampler --interval 1s
```

Emits one JSON object per tick as newline-delimited JSON (NDJSON) until stdin closes or the process is killed. Same schema as one-shot. Exits 0 on clean EOF.

Used over a persistent SSH channel when the user wants sub-10s updates without per-sample SSH overhead. The Mac app reads NDJSON off stdout and treats each line as an independent `Sample`.

### 3.4 Scan mode

```
~/.towertail/towertail-sampler scan [--root <dir>] [--max-depth 6] [--min-bytes 50MB] [--min-frac 0.002] [--progress-interval 1s] [--mode full|incremental] [--index]
```

Scans the disk usage below a folder. The app starts a scan only when the user asks for one. The scan is read-only: it deletes nothing and writes no file, except the size index with `--index`. It writes NDJSON lines on stdout:

1. Zero or more `progress` lines, at most one for each `--progress-interval`.
2. One last line: `result`, `error` or `cancelled`.

| Flag | Default | Purpose |
|---|---|---|
| `--root <dir>` | home folder | Folder to scan. A leading `~` is the home folder. The sampler resolves symlinks in the root. |
| `--max-depth <int>` | 6 | Depth of the tree in the result. The walk itself has no depth limit. |
| `--min-bytes <size>` | `50MB` | A node smaller than this and smaller than `--min-frac` of the root goes into the `other` node of its parent. `KB`, `MB`, `GB`, `TB` are powers of 1000. `KiB`, `MiB`, `GiB`, `TiB` are powers of 1024. |
| `--min-frac <float>` | 0.002 | See `--min-bytes`. Must be in [0, 1). `0` sets no fraction floor: the floor is `--min-bytes`. |
| `--progress-interval <dur>` | 1s | Time between progress lines. |
| `--mode <mode>` | `full` | `full` reads each folder. `incremental` reads only the folders that changed since the size index. `incremental` turns on `--index`. Another value gives exit code 2. |
| `--index` | off | Read and write the size index of the root (see below). |
| `--index-dir <dir>` | `~/.towertail/scan-index` | Hidden. Folder of the size index. |

**Stop.** The scan stops when stdin closes (EOF), or on SIGTERM or SIGINT. It then writes a `cancelled` line within 500 ms. A caller that does not want to stop the scan must keep stdin open.

**Exit codes.** `0` after a `result` or `cancelled` line. `1` after an `error` line. `2` for a bad flag, also after an `error` line.

**Load.** The scan lowers its own priority first: nice 10 and the idle I/O class on Linux, nice 10 on macOS, and the background mode on Windows. It reads folders with at most 8 goroutines. It does not follow symlinks, and it does not cross into another filesystem. On macOS with `--root /`, it enters the data volume through its firmlinks and skips `/System/Volumes/Data`, so each file counts once. A file with more than one hard link counts once.

**Folder limit.** When a folder does not answer in 30 s (to open, or to give its next entries), the scan skips it and continues. A macOS permission prompt can cause this. The result has the folder in `no_access` and names it in `errors` (50 paths at most). The scan also writes each entry of `errors` to stderr. The next incremental scan reads the folder again.

**Size index.** With `--index`, a scan that did not fail writes the full folder tree of the root to `<index-dir>/<hex of the first 16 bytes of sha256(root)>.gob.gz`. The file has folder names, sizes, file counts, the names and sizes of large files (1 MiB and more, or `--min-bytes` when smaller) and the mtime, ctime, inode and device of each folder. It has no file content. The folder has mode 0700 and the file has mode 0600. The sampler writes a temp file and renames it. It writes no index for a tree of more than 2 million folders, and then puts the reason in `errors`.

**Incremental scan.** With `--mode incremental`, the scan does an `lstat` of each folder of the index. It reads a folder again when its mtime, ctime or inode changed: this shows new, removed and renamed entries. It reads new folders in full and drops folders that are gone. It also does an `lstat` of each large file of a folder with no change, because a file that grows in place (a log, a disk image) does not change its folder. Windows has no ctime and no inode here, so the scan compares only the mtime. A folder that changed less than 2 s before the walk is read again on the next scan, because some filesystems keep coarse times. The result is the same as the result of a full scan, except for a small file that grows in place. These checks catch that:

- **Age.** When the last full walk is older than 7 days, the scan does a full walk.
- **Drift.** When the root is the mount point of `fs`, the scan compares the change of `fs.used` with the change of the scanned bytes since the index. A gap of more than 1 GiB and more than 1 % of `fs.total` makes a full walk.

A full walk in place of an incremental scan is not an error. The result then has `mode: "full"` and `incremental.fallback` gives the reason:

| `fallback` | Reason |
|---|---|
| `no_index` | There is no index of the root. |
| `index_bad` | The index does not decode, it has another index version, or it has other walk options (another sampler version or `--min-bytes`). |
| `index_old` | The last full walk is older than 7 days. |
| `root_changed` | The root is on another device than in the index. |
| `drift` | The gap between `fs.used` and the scanned bytes is too large (see above). |

**Sizes.** All sizes are allocated bytes (blocks × 512 on Unix, the size rounded up to the cluster size on Windows). A sparse file counts only its used blocks.

#### Lines

Each line has `t` (the line type) and `v` (the scan version, now `1`). The scan version is separate from the sample `v`.

```json
{"t":"progress","v":1,"files":160478,"dirs":24602,"bytes":44824354816,"no_access_dirs":0,
 "current":"/home/dev/.npm/_cacache","elapsed_ms":1003,"used_bytes":937903734784,
 "top":[{"path":"/home/dev/Downloads","b":22908510208}]}
```

| Key | Meaning |
|---|---|
| `files`, `dirs`, `bytes` | Counts so far. |
| `no_access_dirs` | Number of folders that the scan could not read so far. |
| `current` | A folder that the scan reads now. |
| `used_bytes` | Used space of the filesystem that holds the root. `0` when the sampler cannot read it. |
| `top` | The largest folders directly below the root so far, the largest first. 5 items at most. |

```json
{"t":"result","v":1,"root":"/home/dev","os":"linux","user":"dev","hostname":"web-1","home":"/home/dev",
 "started_ts":"2026-10-01T12:00:00.000Z","duration_ms":12340,"files":752559,"dirs":219464,
 "scanned_bytes":64502427648,
 "fs":{"mount":"/","total":100000000000,"used":31000000000,"free":69000000000},
 "no_access":{"dirs":["/root"],"count":1,"bytes_est":null},
 "tree":{"n":"/home/dev","b":64502427648,"cat":"other","c":[...]},
 "recs":[...],"errors":[],
 "limits":{"max_depth":6,"min_bytes":50000000},
 "mode":"incremental",
 "incremental":{"base_ts":"2026-09-30T12:00:00.000Z","source":"mtime","dirs_checked":219464,"dirs_read":310,"files_checked":4120}}
```

| Key | Meaning |
|---|---|
| `root` | The resolved root. |
| `os` | `linux`, `darwin` or `windows`. The app picks the shell of the cleanup script from it. |
| `home` | Home folder of the user. `~` in `recs[].path` is this folder. |
| `scanned_bytes` | Size of all files that the scan read. Equal to `tree.b`. |
| `fs` | Filesystem that holds the root (the mount point with the longest prefix of the root). `null` when the sampler cannot read it. On macOS `fs.used` is the used space of the whole APFS container. |
| `no_access.dirs` | Folders that the scan could not read. 50 paths at most. `count` is the full number. |
| `no_access.bytes_est` | `fs.used − scanned_bytes` when the root is a mount point, else `null`. |
| `errors` | Problems that did not stop the scan. |
| `limits` | The prune limits of this result. `max_depth` is `--max-depth`. `min_bytes` is the effective floor: the smaller of `--min-bytes` and `--min-frac` × `tree.b`, and 1 at least. Older samplers leave it out. |
| `mode` | The mode that ran: `full` or `incremental`. Only a scan with `--index` has it. Older samplers leave it out. |
| `incremental` | Only when `--mode incremental` was given, also on a full walk. `base_ts` is the time of the scan that made the index (empty with no usable index). `source` is how the scan finds changes: `mtime` (later `fsevents` and `usn`). `dirs_checked` is the number of folders that the scan compared with the index, `dirs_read` the number that it read again, and `files_checked` the number of large files that it did an `lstat` of. `fallback` is the reason for a full walk, and is not there when the incremental scan ran. On a `drift` fallback, the counts are of the incremental pass that the scan did not use. |

**Refresh of a folder.** To scan one folder again with the limits of an earlier result, the app runs:

```
scan --root <abs folder> --max-depth <limits.max_depth − depth of folder, min 1> --min-bytes <limits.min_bytes> --min-frac 0
```

The depth of the folder is its number of path segments below the earlier root. The result then has the same nodes as that folder in a full scan. The app puts the new subtree into the earlier result. Rules use absolute paths, so the scan of a folder finds the recommendations below it. The root of a scan gets the category of the closest path rule above it.

**Tree.** `tree` is the pruned tree. Each node has:

| Key | Meaning |
|---|---|
| `n` | Name. The root node has the root path. A node can have more segments joined with the path separator, when the sampler joined a chain of folders that each have one child (`a/b/c`). The root node is never joined. |
| `b` | Size. For a node with children, `b` is the sum of the children. |
| `cat` | `code`, `ai`, `cache`, `sdk`, `docs` or `other`. |
| `id` | Set only on nodes that a recommendation points to. |
| `f` | `true` for a file. Left out for a folder. |
| `o` | `true` for the node that holds the small files and folders of its parent. Its name is `other`. Left out for other nodes. |
| `c` | Children, the largest first, with the `o` node last. Left out when there are none. |

Nodes deeper than `--max-depth` have no children.

**Categories.** A path rule wins (for example `~/.cache` is `cache` and `~/.ollama` is `ai`). Then a folder with a `.git` folder or a project file (`package.json`, `go.mod`, `Cargo.toml` and others) is `code`. Then a node gets the category of its parent. A node with no category of its own whose children are more than half `code` is `code`.

**Recommendations.** `recs` holds the cleanup recommendations, `safe` ones first, the largest first in each group:

```json
{"id":"npm-cache","group":"safe","label":"npm cache","path":"~/.npm/_cacache","bytes":524288000,
 "elevated":false,"node_ids":["n6"],
 "cmd":{"sh":["rm -rf -- \"$HOME/.npm/_cacache\""],"pwsh":[]},
 "kind":"cache","regen":"download","actions":["delete_tree"],
 "items":[{"id":"npm-cache/1","action":"delete_tree","path":"/home/dev/.npm/_cacache","bytes":524288000,
           "fp":{"dev":2049,"ino":1835023,"kind":"dir","size":0,"mtime":1790000000}}]}
```

| Key | Meaning |
|---|---|
| `id` | Rule id. Unique in the result: a second hit of the same rule gets `-2`, then `-3`. |
| `group` | `safe` (the tool makes the data again) or `review` (the user must decide). |
| `path` | For display only. Starts with `~` (`%USERPROFILE%` on Windows) below the home folder. More than 3 paths show as `a, b +N`. |
| `elevated` | The commands need `sudo` (Linux, macOS) or an administrator shell (Windows). |
| `node_ids` | Ids of the tree nodes that the recommendation covers. Can be empty when the nodes were pruned. |
| `cmd.sh` | Commands for bash or zsh. Filled on Linux and macOS, `[]` on Windows. |
| `cmd.pwsh` | Commands for PowerShell. Filled on Windows, `[]` on Linux and macOS. |
| `kind` | Kind of data: `build_output`, `cache`, `packages`, `images`, `models`, `sdk`, `archive`, `installer` or `logs`. |
| `regen` | Does a tool make the data again: `yes` (from local sources), `download` (from the network) or `no`. |
| `actions` | The known actions that fit the data. The first is the action of the items. |
| `items` | The plan items (see below). An elevated rec has no items. Left out when empty. |

Older samplers leave out `kind`, `regen`, `actions` and `items`. A client must accept a rec without them. A server makes no plan from such a rec.

**Plan items.** Each item is one thing that a cleanup plan can remove. An item never holds shell text. The sampler deletes nothing in scan mode.

| Key | Meaning |
|---|---|
| `id` | `<rec id>/<n>`, with `n` from 1. Unique in the result. |
| `action` | A known action (see below). |
| `path` | Absolute path. For a tool action it is for display and size only. |
| `glob` | File name pattern. Only for `delete_glob`. Left out in other cases. |
| `bytes` | Size that the item frees. For a tool action, the size of the data folder of the tool: an upper limit. |
| `fp` | Fingerprint of the folder at scan time: `dev`, `ino`, `kind` (`dir` or `file`), `size` (0 for a folder) and `mtime` (Unix seconds). A later order compares it with the path before it removes the path. On Windows `dev` and `ino` are 0. A tool item has all values 0 and `kind` empty. |
| `params` | Typed params of the action, name to integer. Left out when the action has none. |

| Action | Removes | Params |
|---|---|---|
| `delete_tree` | The folder at `path`. | none |
| `delete_contents` | All entries in the folder at `path`, also dot files. Not the folder. | none |
| `delete_glob` | The entries in the folder at `path` whose names match `glob`. | none |
| `go_cache_trim` | The files below `path` not used for `unused_days`. | `unused_days` (7) |
| `docker_prune_images` | Runs the fixed Docker command for images not used for `until_hours`. Removes no path. | `until_hours` (168) |
| `docker_builder_prune` | Runs the fixed Docker command for the build cache not used for `until_hours`. Removes no path. | `until_hours` (168) |

`pkg/schema/cleanup.go` holds the list (`KnownActions`). A rule with a tool action is not checked against the never list, because its item removes no path. It is still checked against the root. Its copy command is the fixed tool command, for example `docker image prune -a -f --filter until=168h`.

**Plan digest.** `pkg/cleanup` gives the SHA-256 of a plan (`PlanDigest`). Go, Swift and TypeScript must make the same bytes, so the form is a list of netstrings, not JSON. A netstring is `<decimal UTF-8 byte length>:<bytes>,`. A number is its decimal text, with `-` for a negative value. The form is, in this order:

1. `towertail-cleanup-plan-v1`, the node id, the job id (lowercase UUID text), the item count.
2. Each item, sorted by `id` (byte order): `id`, `action`, `path`, `glob`, `bytes`, `fp.dev`, `fp.ino`, `fp.kind`, `fp.size`, `fp.mtime`, the param count, then the name and value of each param, sorted by name. A missing `glob` is an empty string.

The digest is the lowercase hex of the SHA-256. `testdata/cleanup-digest-v1.json` holds test vectors: the input, the bytes in hex and the digest. Each release has it as an asset.

Each command removes one path from the scan, or runs the fixed command of a tool action. The sampler quotes each path:

- **sh.** A path below the home folder starts with `"$HOME`. A path with characters other than `A–Z a–z 0–9 . _ / @ % + = : , ~ -` goes in single quotes. A glob stays outside the quotes. Folders use `rm -rf --`. Elevated commands start with `sudo `.
- **pwsh.** `Remove-Item -LiteralPath "<path>" -Recurse -Force`. A path below the home folder starts with `$env:USERPROFILE`. The sampler escapes `` ` ``, `$`, `"` and the curly double quotes with a backtick. A glob uses `-Path` and `-ErrorAction SilentlyContinue`, and then `[` and `]` in the path are escaped too. Elevated commands end with `  # admin`.

The sampler never recommends to remove a path in or above a path of the never list (trash, Docker data, database data folders, system folders), or a path outside the root. It drops recommendations below 10 MB. The rules are in `internal/scan/<os>_rules.go`.

**User folders.** They are `~/Documents`, `~/Desktop`, `~/Pictures`, `~/Movies`, `~/Music`, `~/Videos`, `~/.config`, `~/.kube`, `~/.aws`, `~/.ssh`, `~/.gnupg` and `~/.towertail`. The `node_modules` and project rules make no target in them, in a path with a `.git` part or, on macOS, in a path with a combining mark. One such target refuses the full order.

**Project folders.** On macOS, `project-build` (`.build`, `target`) and `project-output` (`dist`, `build`, `out`, `.venv`) find these folders next to a project marker file, below the home folder. All of these must be true:

- The folder is 10 MB or more.
- Git ignores the folder and tracks no file in it.
- The work tree is not the home folder or a folder above it.
- No file of the folder, of the project or of the work tree changed in the last 30 days. The sampler does not look in `.git`, `node_modules` or other project folders for the age of the work tree.
- A folder of `project-output` holds no `.git`.

The scan does not look in `node_modules`, `vendor`, `site-packages`, app bundles, `~/Library`, `~/.claude` or hidden folders, but it looks in `.wt`, `.worktrees` and the `.claude` of a project. The sampler runs Git from a fixed absolute path (Command Line Tools, Xcode, `/opt/homebrew/bin` or `/usr/local/bin`), with no shell, `core.fsmonitor` and `core.hooksPath` off, no `GIT_*` variable of the environment and a 10 s limit for each call. With no Git, there is no project rec.

```json
{"t":"error","v":1,"message":"lstat /missing: no such file or directory"}
{"t":"cancelled","v":1}
```

The fixtures `testdata/scan-linux.ndjson`, `testdata/scan-darwin.ndjson`, `testdata/scan-windows.ndjson`, `testdata/scan-incremental.ndjson` and `testdata/scan-incremental-fallback.ndjson` are the contract of the scan lines. Each release has them as assets.

### 3.3 Control flags

| Flag | Default | Purpose |
|---|---|---|
| `--once` | (mode) | Emit one sample and exit. |
| `--interval <dur>` | (mode) | Emit every `<dur>` (e.g. `1s`, `5s`, `30s`) until killed. |
| `--version`, `-V` | — | Print `towertail-sampler <semver>+<sha>` (one line) and exit 0. The `version` subcommand prints the same line. Used by the bootstrap handshake. |
| `--self-check` | — | Collect one sample, throw it away, print `ok` + exit 0. Used to verify the binary runs on the target kernel before the app commits to using it. |
| `--no-disk` / `--no-net` / `--no-proc` / `--no-ports` / `--no-health` | off | Escape hatches if a specific collector hangs on a weird host — Mac-side config disables it for that server. |
| `--no-docker` | off | Do not read Docker. `health.docker` is then omitted and `health.sampler.collectors` has `docker` with the result `off`. Valid for the root command, `once`, `stream`, `push` and `start`. |
| `--no-nfs-log` | off | Do not read the kernel log for NFS events. The `log stream` child does not run, and `health.nfs.log` is `false`. Mount counts stay. Valid for the root command, `once`, `stream`, `push` and `start`. |
| `--no-proc-cwd` | off | Do not send `cwd` and `repo` of the process rows. Valid for the root command, `once`, `stream`, `push` and `start`. |
| `--no-agents` | off | Do not attribute processes to AI sessions: no `agents` block and no `agent_pid`. Valid for the root command, `once`, `stream`, `push` and `start`. |
| `--proc-scan-max <int>` | 10000 | Skip the per-process scan when the host has more processes than this. `procs` then carries only `total` and `skipped=true`. The scan costs about 0.6 ms per process, so this keeps one sample under the client's 10 s timeout. `0` disables the limit. The `health` counts are always collected. |
| `--top-n <int>` | 40 | Cap on the process list. Returns the union of top-N by CPU%, top-N by RSS and the top 10 by I/O rate, deduped (so you get between N and 2N+10 rows). With the default, a sample has 40 to 90 rows. `0` disables the cap. |
| `--ports-interval <dur>` | 10s | How often the streaming sampler rebuilds the per-process ports table. Between refreshes the previous snapshot is re-emitted with its `collected_ts` unchanged. Ignored in `--once` mode (always one fresh scan). |
| `--ports-max <int>` | 2000 | Hard cap on connections collected per refresh. When hit, `ports.truncated=true`. |

The `scan` subcommand has its own flags (§3.4). The `agents` and `kill` subcommands have their own flags (§3.6, §3.7). The `push` and `start` subcommands have their own flags (§3.5). No other flags for v1. The `start` command saves its flags in `sampler.json` (§2). The other modes read no config file. No env vars beyond what Go reads by default.

### 3.5 Push mode (experimental)

```
towertail-sampler push --endpoint <url> --token-file <file> [--allow-disk-scan]
towertail-sampler start --endpoint <url> --token-file - [--allow-disk-scan] [--no-proc-cwd] [--no-agents] [--no-docker] [--no-nfs-log] [--boot auto|linger|launchagent|cron|none]
towertail-sampler start [--allow-disk-scan[=false]] [--no-proc-cwd[=false]] [--no-agents[=false]] [--no-docker[=false]] [--no-nfs-log[=false]]
towertail-sampler start | stop | status
```

Push mode sends samples over HTTPS to a Towertail server. The server contract is `docs/wire.md` in `towertail/towertail`. `push` runs in the foreground and stops when its session closes. `start` runs the same loop in the background (see "Background mode" below). `pkg/schema/push.go` holds the JSON shapes of this protocol. The server uses the same types.

| Flag | Default | Purpose |
|---|---|---|
| `--allow-disk-scan` | off | Do the `disk_scan` control messages. `start` saves the value as `allow_disk_scan` in `sampler.json`. |
| `--interval <dur>` | 10s | Sample cadence. `push` and `start` both use this default. The server can change it with an ingest reply. |
| `--no-proc-cwd` | off | Do not send `cwd` and `repo`. `start` saves the value as `no_proc_cwd` in `sampler.json`. |
| `--no-agents` | off | Do not send `agents` and `agent_pid`. `start` saves the value as `no_agents` in `sampler.json`. |
| `--no-docker` | off | Do not read Docker for `health.docker`. `start` saves the value as `no_docker` in `sampler.json`. |
| `--no-nfs-log` | off | Do not read the kernel log for NFS events. `start` saves the value as `no_nfs_log` in `sampler.json`. |
| `--heartbeat <dur>` | 15s | Time between polls of `GET /v1/control/next`. The sampler polls when `--allow-disk-scan` is on, when agents are on (no `--no-agents`), because `agent_detail` is on by default, and when `cleanup.yaml` was there at start. |

**Send timing.** The sampler sends each sample as soon as it has collected it. The flush period is the longest wait. After a good send, the sampler sends the rest of the buffer at once, in batches. `push` has the flags `--flush` (default 5 s) and `--batch` (default 10). `start` has no such flags, and it uses these defaults. A sample never waits for a slow tier-2 collector (§4, "Tiers"), so a sample takes about 4 s at most. A collection that takes longer than the interval writes `push: sample took …` in the log, at most once a minute.

**Ingest orders.** The reply to `POST /v1/ingest/samples` can hold orders (`docs/wire.md` §3.0). The request has the header `User-Agent: towertail-sampler/<version>`, with the version of `--version` and no `+<sha>`.

**Allowed orders.** Each `POST /v1/ingest/samples` request and each `GET /v1/control/next` request has the header `X-Towertail-Allow` (`schema.AllowHeader`). Its value is a comma list of the orders that the sampler accepts, in this sequence:

| Value | When |
|---|---|
| `disk_scan` | `--allow-disk-scan` is on. |
| `cleanup` | The sampler loaded a cleanup policy (`cleanup.yaml`) at start. |

An empty value means that the sampler accepts none of these orders. An example is `X-Towertail-Allow: disk_scan,cleanup`. A sampler older than v1.14.0 sends no header. The server then does not know the switches.

| Reply | The sampler |
|---|---|
| 202 with `interval` | Sets the sample interval to that Go duration. A value that is not a duration, or is less than 1 s, is logged and ignored. |
| 202 with no `interval` (also an empty body) | Sets the interval back to the configured value (`--interval`, default 10 s). |
| 202 with `proc_cwd` (bool) | `true` sends the working folders. `false` does not send them. When the value differs from the current one, the next sample uses it. In background mode the sampler also saves it as `no_proc_cwd` (the opposite value) in `sampler.json`. A reply with no `proc_cwd` key changes nothing. |
| 202 with `update` | Records the version in the state. The sampler does not update itself. |
| 402 `{"retry_after": N}` | Keeps the batch and sends nothing for N seconds (default 3600, at least 60, at most 24 h). It goes on to sample into the buffer. The buffer drops the oldest samples when it is full. |
| 410 | Stops. In background mode it also removes the reboot entry, `sampler.json` and `sampler.token`, writes the reason in the state (`gone`), logs `cloud asked to exit: <reason>` and exits with code 0. |
| 401, 403 | Keeps the batch and tries again with a back-off of 1 s up to 5 min. It never exits. |
| 5xx, network error | Keeps the batch and tries again with a back-off of 1 s up to 30 s. It honors `Retry-After` of a 5xx reply, up to 5 min. |
| other 4xx | Drops the batch. |

**Background mode.** `start` keeps the sampler running with no sudo and no service setup. It works on Linux and macOS. On Windows, `start`, `stop` and `boot` print `unsupported on windows` and exit with code 2.

- `start` with `--endpoint` and `--token-file` saves the config (`sampler.json`) and the token (`sampler.token`, mode 0600). `--token-file -` reads one line from stdin. The token is never in argv. `start` with no flag reads the saved files. `start --no-proc-cwd[=false]` with no `--endpoint`, `--token-file` or `--join` changes only `no_proc_cwd` in the saved config. `start --no-agents[=false]`, `start --no-docker[=false]`, `start --no-nfs-log[=false]` and `start --allow-disk-scan[=false]` work in the same way for `no_agents`, `no_docker`, `no_nfs_log` and `allow_disk_scan`. When such a flag changes a saved value and the sampler runs, `start` stops the sampler (as `stop` does) and starts it again with the saved config. It prints `restarted, pid N`. In `linger` and `launchagent` mode the service starts the sampler again. When no saved value changes, `start` prints `already running, pid N`. A new config from `--endpoint` keeps the saved `no_proc_cwd`, `no_agents`, `no_docker` and `no_nfs_log` when the flag is not set. With no saved config it exits with code 2 and the message `not set up: run start with --endpoint and --token-file`.
- `start --join <token> [--name <name>]` trades a one-use join token for a sampler token (`POST /v1/sampler/join`, `docs/wire.md` §3.0.1) and saves the token that comes back, not the join token. The request has the host name (`--name`, default: the host name) and `host.machine_id`, so that a second install on the same host makes no second node. An `endpoint` in the reply replaces `--endpoint`. A rejected join token or a full plan gives exit code 2.
- `scripts/install.sh --join <token> --name <name> [--endpoint <url>] [--version <x.y.z>]` is a release asset. It needs no sudo. It downloads `towertail-sampler-<os>-<arch>` to `~/.towertail/bin/`, checks the SHA-256 against `manifest.json` of the release, runs `start --join ... --boot auto` and prints the `status` JSON.
- `--boot` sets the entry that starts the sampler after a reboot. The default is the saved value, else `auto`. A failure prints a warning and the start goes on.
- `start` takes the lock `sampler.lock` in a new session with no stdio, and writes the pid. It prints `started, pid N`. When a process holds the lock, it prints `already running, pid N` and exits with code 0. `--foreground` runs the loop in the same process.
- The process writes `sampler.log` and `sampler.state.json`. On SIGTERM or SIGINT it does a final flush, removes the pid file and exits.
- `boot enable [--mode auto|linger|launchagent|cron]`, `boot disable` and `boot show` set, remove and show the reboot entry. Each prints one JSON line: `{"reboot":"<mode>"}`, or `{"error":"<message>"}` with exit code 1. The app runs `boot enable` over SSH and shows the result. The modes are:
  - `linger`: a systemd user unit (`~/.config/systemd/user/towertail-sampler.service`, `start --foreground`, `Restart=on-failure`) and `loginctl enable-linger $USER`. In this mode `start` runs `systemctl --user start`, so the process lives in the user manager and not in the SSH session.
  - `launchagent` (macOS): `~/Library/LaunchAgents/com.towertail.sampler.plist` and `launchctl bootstrap gui/<uid>`, or `user/<uid>` when no user is logged in. It starts at boot only after the user logs in. A Mac with no auto-login also gets the cron lines (`launchagent+cron`). The plist sets `ProcessType` to `Interactive`, so launchd does not throttle the sampler under load. In this mode `start` runs `launchctl kickstart` and writes an old plist again first. Thus the process always runs under launchd.
  - `cron`: the crontab lines `@reboot` and `*/5 * * * *` with `<bin> start`, marked with `# towertail-sampler`. The lock makes the extra starts do nothing.
  - `none`: no entry.
  - `auto`: `linger` and then `cron` on Linux. `launchagent` and then `cron` on macOS. `ErrNoBootMethod` (exit code 1) when none works.
  - The sampler removes its own entry on a 410 (`boot disable`). It does not turn off linger, because other user services can need it.
- `stop` sends SIGTERM and waits 10 s for the lock to be free. Then it sends SIGKILL. It prints `stopped` or `not running`. When the reboot entry is a cron entry, the next cron run starts the sampler again.
- `status` prints one JSON line and exits with code 0, also when the sampler does not run. `running` comes from the lock.

| Field | Meaning |
|---|---|
| `running` | `true` when a process holds the lock. |
| `pid` | The pid of the process. `0` when it does not run. |
| `version` | The version of the process (`<semver>+<sha>`). When it does not run, the version of this binary. |
| `endpoint` | The server URL. |
| `last_push` | The time (UTC) of the last accepted push. `null` when there is none. |
| `last_status` | The HTTP status of the last push. `0` for a network error. |
| `last_error` | The error of the last push. Empty when it worked. |
| `update` | The version that the server asked for. Empty when there is none. |
| `interval` | The sample interval now, for example `5s`. |
| `paused_until` | The end of a 402 pause. `null` when there is none. |
| `gone` | The reason of a 410. Empty when there is none. |
| `reboot` | The reboot entry that works: `linger`, `launchagent`, `launchagent+cron`, `cron` or `none`. |

**Disk scans.** On a `disk_scan` message, the sampler starts `towertail-sampler scan` as a subprocess of its own binary, with `--progress-interval 2s` and the `root`, `max_depth` and `min_bytes` of the message. A key with a zero value keeps the default of §3.4. When the message has `min_frac`, the sampler passes it as `--min-frac`, also when it is `0`. When the message has `mode` (`full` or `incremental`), the sampler passes it as `--mode`. No `mode` is a full scan. When the message has `"index": true`, or `mode` is `incremental`, the sampler passes `--index` and keeps the index in `~/.towertail/scan-index/` (`<home>/scan-index/` with `--home`). The subprocess lowers its own priority. The push process keeps its priority, and samples continue at the normal interval.

- The sampler runs one scan at a time. It posts an `error` line with `a scan already runs on this host` for a second job.
- Without `--allow-disk-scan`, the sampler starts no scan. It posts an `error` line with `disk scans are off on this host: run the sampler with --allow-disk-scan`.
- It posts each `progress`, `error` and `cancelled` line to `POST /v1/disk-scans/{job}/progress`. When the response has `"cancel": true`, or the status is 403 or 404, it closes the stdin of the scan. The scan then writes a `cancelled` line, and the sampler posts it.
- It gzips the `result` line in memory and sends it with `PUT /v1/disk-scans/{job}/result`. It tries again 3 times after a network error, 429 or 5xx, with 1 s, 2 s and 4 s between the attempts. When the PUT fails, or the gzip body is more than 16 MiB, it posts an `error` line.
- When the scan stops with no last line, the sampler posts an `error` line.
- The sampler writes no scan data to disk, except the size index of §3.4 when the message asks for it.

**Agent detail.** On an `agent_detail` message, the sampler reads the detail of one process and its AI agent (§3.6) and sends it. The gate is the agents feature: the message works by default and `--no-agents` turns it off. It needs no other switch.

- The payload is `{"job_id":"…","pid":N,"start_ts":"…"}`. The sampler runs the read in the push process, with a limit of 10 s. It runs one job at a time.
- It gzips the `AgentDetail` JSON and sends it with `PUT /v1/agents/{job}/detail` (no wrapper). It tries again 3 times after a network error, 429 or 5xx, as for a scan result. A read that fails (the process is gone or the start time differs) sends the body `{"v":1,"ts":"…","pid":N,"start_ts":"…","chain":[],"tree":[],"error":"…"}`.
- With `--no-agents`, the sampler sends `{"error":"agent detail is off on this host: run the sampler without --no-agents"}`. For a second job while one runs, it sends `{"error":"an agent detail job already runs"}`.
- The sampler writes no detail data to disk.

**Kill.** The sampler does no `kill_process` message. An unsigned message never stops a process. The sampler logs the unknown kind. `push` and `start` accept the `--allow-control` flag of older versions, and it has no effect. An old `allow_control` key in `sampler.json` has no effect. The `kill` subcommand (§3.7) stops processes for a user of the host.

**Signed stop.** A `signed_stop` message carries a stop order that an approver signed with a passkey:

```json
{"id":"…","kind":"signed_stop","payload":{
  "order":{"v":1,"id":"…","node_id":"…","machine_id":"…","pid":4242,"start_ts":"2026-04-20T19:01:12.000Z","tree":true,
           "issued_ts":1790000000,"expires_ts":1790000120,"nonce":"<base64url of 16 random bytes>"},
  "approval":{"credential_id":"…","authenticator_data":"…","client_data_json":"…","signature":"…"}}}
```

The approval has the form of a cleanup approval. The sampler handles the message when `~/.towertail/cleanup.yaml` was there at start. With no host file at start, it sends a `refused` report with the code `stop_off`. A sampler that runs as root accepts stops.

**Stop hash.** `pkg/cleanup.StopHash` is the SHA-256 of a list of netstrings: `towertail-stop-order-v1`, `v`, `id`, `node_id`, `machine_id`, `pid`, `start_ts`, `tree` (`1` or `0`), `issued_ts`, `expires_ts`, `nonce`. The WebAuthn challenge is the 32 hash bytes. The tag is not the tag of a cleanup order, so one signature never verifies as the other. `testdata/stop-order-v1.json` holds test vectors. Each release has it as an asset.

**Stop checks.** The first check that fails refuses the stop with its code, and no signal goes out. A stop can run while a cleanup order runs. Stops run one at a time.

| Code | Check |
|---|---|
| `unsupported_os` | The OS is macOS or Linux. |
| `stop_off`, `bad_policy` | The host file is there, is safe (§3.8) and has `stop_enabled: true`. |
| `unknown_key`, `bad_signature` | The approval verifies with a pinned key, as for a cleanup order. One approval is enough: `min_approvers` is for cleanup only. |
| `wrong_host` | `node_id` and `machine_id` are those of the host. |
| `expired` | `issued_ts` ≤ now + 2 min, now < `expires_ts`, and `expires_ts − issued_ts` is more than 0 and at most 2 min. |
| `not_allowed` | `v` is 1, `id` is set, `pid` is more than 1, and `start_ts` has the exact form `2026-04-20T19:01:12.000Z`. |
| `replay`, `bad_signature` | The nonce, the order id and the signature counter, as for a cleanup order. Stops and cleanup share `cleanup.state.json`. |
| `rate_limited` | The host accepted fewer than 5 stops in the last hour. The count includes each order that passes these checks, also when the stop then fails. It stays after a restart. |
| `bad_policy` | The sampler saves the state and writes the `accepted` line of `cleanup.log`. |
| `gone` | The process is there and has the start time of the order. |
| `protected` | The targets are not pid 0, pid 1, the sampler or an ancestor of the sampler. |

The sampler then stops the process, and with `tree` its descendants, as §3.7 does, with a grace of 5 s.

**Stop report.** The sampler sends the report with `PUT /v1/stop-orders/{id}/report` (gzip, retries as for a scan result):

```json
{"v":1,"order_id":"…","state":"done","approver":"SHA256:…","termed":[4242],"killed":[],"gone":[],"started_ts":"…"}
```

`state` is `done`, `refused` or `failed`. A refused report has `code` and `reason`. `failed` means that the checks passed and a signal gave an error. It has a `reason`.

**Signed cleanup.** A `disk_cleanup` message carries a cleanup order that an admin signed with a passkey. The sampler handles it only when `~/.towertail/cleanup.yaml` was there when the sampler started (§3.8). Then the heartbeat also runs. With no host file at start, the sampler sends a `cleanup_off` report and deletes nothing. A new host file needs a sampler restart. A change to a host file that was there at start applies to the next order, because the sampler reads the file for each order.

The message is:

```json
{"id":"…","kind":"disk_cleanup","payload":{
  "order":{"v":1,"id":"…","plan_id":"…","node_id":"…","machine_id":"…","issued_ts":1790000000,"expires_ts":1790000900,
           "nonce":"<base64url of 16 random bytes>","plan_digest":"<hex>","items":[<plan items, §3.4>]},
  "approvals":[{"credential_id":"…","authenticator_data":"…","client_data_json":"…","signature":"…"}]}}
```

Each approval value is base64url with no padding (strict: unused bits are 0, so each value has one form): the raw WebAuthn assertion (`authenticatorData`, `clientDataJSON` and the DER `signature` of `navigator.credentials.get`).

**Order hash.** `pkg/cleanup.OrderHash` is the SHA-256 of a list of netstrings, as the plan digest of §3.4: `towertail-cleanup-order-v1`, `v`, `id`, `plan_id`, `node_id`, `machine_id`, `issued_ts`, `expires_ts`, `nonce`, `plan_digest`, the item count, then each item sorted by `id` (byte order) in the item form of §3.4. The WebAuthn challenge is the 32 hash bytes. So `clientDataJSON.challenge` is the base64url (no padding) of the hash. `testdata/cleanup-order-v1.json` holds test vectors (input, bytes in hex, hash in hex, challenge). Each release has it as an asset.

**Checks.** The sampler checks the whole order in this order. The first check that fails refuses the order with its code, and nothing is deleted:

| Code | Check |
|---|---|
| `busy` | No other order runs. |
| `unsupported_os` | The OS is macOS or Linux. |
| `runs_as_root` | The effective uid is not 0. |
| `bad_policy` | The home folder is known and absolute. Without it, the never list has no home entries. |
| `cleanup_off`, `bad_policy` | The host file loads, is safe (§3.8) and has `enabled: true`. |
| `unknown_key`, `bad_signature`, `too_few_approvers` | Each approval verifies (ES256) with a pinned key that has its credential id: `clientDataJSON.type` is `webauthn.get`, `challenge` is the order hash, `origin` is an origin of the key, `crossOrigin` is not true, `authenticatorData[0:32]` is SHA-256 of the RP ID of the key, the UP (0x01) and UV (0x04) flags are set, and the signature over `authenticatorData ‖ SHA-256(clientDataJSON)` verifies. Approvals of one key count as one. `min_approvers` different keys must sign. |
| `wrong_host` | `node_id` is the `node_id` of the host file and `machine_id` is the machine id of the host. |
| `expired` | `issued_ts` ≤ now + 2 min, now < `expires_ts`, and `expires_ts − issued_ts` ≤ 15 min. |
| `replay`, `bad_signature` | The nonce is 16 bytes. The order id and the nonce were not used before (`cleanup.state.json`). The signature counter of each key is more than the last one, unless both are 0 (passkeys that sync give 0). The state keeps the counters by key fingerprint. A counter that does not go up is `bad_signature`. The sampler saves the state before it deletes. |
| `not_allowed` | `v` is 1 and `id` is set. Each item id is unique. Each action is a known action and is in `actions` of the host file. Params are only the params of the action, in range. Only `delete_glob` has a glob, with no separator. The item id names a cleanup rule of this sampler, and the path, the action and the glob are ones that the rule can give. Each delete item has a clean absolute path in an allow root, not on the never list, and a fingerprint. |
| `too_large` | The sum of the item bytes is at most `max_bytes_per_order`. The sum cannot overflow. |

Then the sampler runs the items in order. A delete item runs in an `os.Root` that is open at its allow root (symlinks resolved, and checked again against the never list), so no path can go out of the root. Before each delete:

- No part of the path below the root is a symlink.
- `dev`, `ino` and `kind` match the fingerprint, and the device is the device of the allow root.
- A file item matches `size` and `mtime`. A folder item matches `mtime`, except for the cache and build output rules, whose folders change all the time. The project rules match `mtime` too.
- For an item of a project rule, the sampler reads the disk again and checks the conditions of the project folder ("Project folders" above), except the size. A read error keeps the folder. The item id is part of the signed order, so the order selects this check.
- The sampler opens the item (a folder item as an `os.Root`, a file item through its parent folder) and checks again that the open folder or file has the `dev` and `ino` of the fingerprint. So a parent folder that changes after the checks cannot move the delete to another inode.
- The real path of the open allow root and of the open item (`F_GETPATH` on macOS, `/proc/self/fd` on Linux) is not on the never list.
- The measured size is at most `bytes × 1.5 + 1 GB`.

The delete does not use `RemoveAll`. The sampler walks the item itself and removes each entry through the open folder of that entry. It does not follow links. It does not go into an entry on another device (a mount point) or into a folder of the never list (for example a bind mount). Such an entry stays and the item is `failed` with the bytes that it freed.

A changed item is `skipped` with the reason. An I/O error is `failed`. When the measured bytes pass what is left of `max_bytes_per_order`, that item and all next items are `skipped` with the reason `budget`. `delete_tree` of the allow root itself removes its contents and keeps the folder. A tool action runs a fixed argument list with an absolute binary path (`/usr/local/bin/docker`, `/opt/homebrew/bin/docker` or `/usr/bin/docker`), no shell, a 10 min limit and 64 KiB of output.

**Report.** The sampler sends the report with `PUT /v1/cleanup-orders/{id}/report` (gzip, retries as for a scan result):

```json
{"v":1,"order_id":"…","state":"done","code":"","reason":"","approvers":["SHA256:…"],
 "items":[{"id":"npm-cache/1","state":"deleted","freed_bytes":123,"reason":""}],
 "freed_bytes":123,"started_ts":"…","duration_ms":40}
```

`state` is `done` or `refused`. A refused report has `code` and `reason`. An item `state` is `deleted`, `skipped` or `failed`. A tool item has `freed_bytes` 0.

**Policy.** When cleanup is on, the heartbeat sends the policy with `PUT /v1/sampler/cleanup-policy` at start and after each change: `{"v":1,"enabled":true,"stop_enabled":false,"os":"darwin","runs_as_root":false,"error":"","allow":["/Users/a/Library/Caches"],"actions":["delete_tree"],"max_bytes_per_order":100000000000,"min_approvers":1,"approvers":[{"name":"…","fingerprint":"SHA256:…"}]}`. It holds no key.

**Log.** Each order writes `~/.towertail/cleanup.log` (JSON lines, mode 0600, append only, one old file `cleanup.log.1` at 10 MB): one `refused` line with the code and the reason, or an `accepted` line, one `item` line for each item and a `done` line. When the `accepted` line cannot be written, the sampler refuses the order. Each stop writes a `refused` line, or an `accepted` line and a `done` line, with `pid` and `tree`.

### 3.6 Agents subcommand

```
towertail-sampler agents --pid <pid> --start <start_ts> [--no-proc-cwd]
```

Writes the detail of one process and the AI agent that owns it as one JSON line (`AgentDetail`). The apps run it over SSH. Push mode sends the same JSON for an `agent_detail` message (§3.5).

| Flag | Purpose |
|---|---|
| `--pid <int>` | The pid. Required. |
| `--start <start_ts>` | The start time of the process, as in `start_ts` of a sample. Required. It protects against a reused pid. |
| `--no-proc-cwd` | Do not send `cwd` and `repo`. |

Output keys: `v` (1), `ts`, `pid`, `start_ts`, `agent`, `chain`, `tree`, `error`.

- `chain`: the ancestors of `pid`, outer to inner (pid 1 first, the parent of `pid` last).
- `tree`: `pid` and all its descendants, `pid` first. Each row is a `procs.items[]` row (`pid, ppid, name, cmd, user, cpu_pct, rss, threads, start_ts, cwd, repo, agent_pid`). The rows of `tree` have CPU over a 500 ms window. The rows of `chain` have `cpu_pct` 0.
- `agent`: the agent that owns `pid`, as an `agents.items[]` item with fresh detail. The driver stack is in `agent.drivers`, outer to inner, with `ctx`. `cpu_pct`, `rss` and `top` count only the owned processes that are in `tree`. Omitted when no agent owns `pid`.
- `error`: set only on failure. Then `chain` and `tree` are empty arrays.

Exit codes: 0 for success, 1 when the process is gone or the pid has a new start time (the line has `pid`, `start_ts` and `error`), 2 for a bad flag (same line shape).

Cost: one table read and one 500 ms window on the tree only. The command loads and saves the one-shot cache of §4 (`~/.towertail/agents-cache.json`). The environment reads follow the allow-list of §7.

### 3.7 Kill subcommand

```
towertail-sampler kill --pid <pid> --start <start_ts> [--tree] [--grace <s>]
```

Stops a process, and with `--tree` its descendants, and writes one JSON line (`KillResult`). The Mac and Windows apps use it over SSH and on the local host to stop an agent. The old process tables keep their own kill.

| Flag | Default | Purpose |
|---|---|---|
| `--pid <int>` | | The pid. Required. |
| `--start <start_ts>` | | The start time of the process. Required. The command refuses a pid that has a new start time. |
| `--tree` | off | Stop the descendants too, deepest first. |
| `--grace <s>` | 5 | Seconds between the soft stop and the hard stop, from 0 to 60. `0` sends SIGKILL at once. |

Output keys: `pid`, `start_ts`, `termed`, `killed`, `gone`, `error`. The arrays are `[]` when empty, never `null`.

- `termed`: the pids that got SIGTERM (Windows: `taskkill` with no `/F`).
- `killed`: the pids that got SIGKILL (Windows: `taskkill /F`).
- `gone`: the pids that ended before a signal.
- A process that ends after SIGTERM is in `termed` only.

The command checks the start time before each signal. It stops the deepest processes first. It sends SIGTERM, waits for the grace, and then sends SIGKILL to each target that still runs with the same start time. It refuses pid 0, pid 1, the sampler and each target list that holds an ancestor of the sampler. A refusal sends no signal. On Windows, with a grace and `--tree`, the command runs `taskkill /PID <pid> /T` for the root, waits, and runs `taskkill /PID <pid> /F` for each survivor, deepest first.

Exit codes: 0 when the stop ran (also when some targets are in `gone`), 1 when the process is gone, has a new start time or is protected (the line has `error`), 2 for a bad flag (the line has `error`). The command ignores SIGHUP, so a closed SSH session does not end the stop between the two signals.

### 3.8 Cleanup subcommand

```
towertail-sampler cleanup init [--allow PATH]... [--action NAME]... [--max-bytes 50GB] [--enable]
towertail-sampler cleanup set [--enable[=false]] [--stop[=false]] [--allow PATH]... [--max-bytes 50GB]
towertail-sampler cleanup pair start [--name NAME]
towertail-sampler cleanup pair wait
towertail-sampler cleanup pair accept FINGERPRINT
towertail-sampler cleanup pair drop
towertail-sampler cleanup trust [--name NAME]
towertail-sampler cleanup trust --key-file FILE|- --credential-id ID --rp-id ID --origin URL... --name NAME [--node-id ID] [--yes]
towertail-sampler cleanup untrust FINGERPRINT
towertail-sampler cleanup status
```

These commands set up `~/.towertail/cleanup.yaml`, the host file of signed cleanup and signed stops (§3.5). No file means that both are off. The two switches are independent.

```yaml
enabled: true                   # signed cleanup
stop_enabled: false             # signed stops
node_id: 7f3c…                  # set by cleanup trust
approvers:
  - name: Fritz MacBook (Touch ID)
    key: MFkwEwYHKoZIzj0CAQ…     # SPKI DER, base64
    fingerprint: SHA256:Qm4x…    # SHA-256 of the SPKI, base64 with no padding
    credential_id: 3q2-7w…       # base64url
    rp_id: towertail.com
    origins: [https://app.towertail.com, https://towertail.com]
min_approvers: 1
allow:
  - ~/Library/Developer/Xcode/DerivedData
  - ~/Library/Caches
actions: [delete_tree, delete_contents, delete_glob, go_cache_trim]
max_bytes_per_order: 100GB
```

The sampler refuses a host file (`bad_policy`) when:

- It is a symlink, it is not owned by the user of the sampler, or its mode is wider than 0600.
- Its folder is a symlink, is not owned by the user, or others can write it.
- It has an unknown key, an unknown action, a fingerprint that is not the fingerprint of the key, a key that is not ECDSA P-256, an origin that is not `https` (`http` only for localhost), or no `max_bytes_per_order`.
- An allow root is not absolute, or is on, above or (with its symlinks resolved) in the never list.

**Never list.** The built-in never list wins over the file. On macOS (and Windows) the sampler compares paths with case folding. On macOS it also refuses each path with a combining mark (not NFC), because APFS gives the NFC and NFD forms of a name the same file. For a path that is there, the sampler also compares the file identity (device and inode, after symlinks) of the path and the folders above it with the entries, so another spelling of a never path is blocked. An empty or relative home folder blocks each path. On macOS and Linux it blocks `/`, the home folder and each folder above them, `/var`, `/tmp`, `/opt`, `/Users`, `/home`, `/Volumes`, `~/Library` (but not the folders below them), and all of `/System`, `/usr`, `/bin`, `/sbin`, `/etc`, `/private`, `/Library`, `/Applications`, `/boot`, `/proc`, `/sys`, `/root`, `/var/lib`, `~/Documents`, `~/Desktop`, `~/Pictures`, `~/Movies`, `~/Music`, `~/.ssh`, `~/.gnupg`, `~/.config`, `~/.towertail`, `~/Library/Keychains`, `~/Library/Mobile Documents`, the never paths of the scan rules, and each path with a `.git` part. `cleanup status` prints the full list.

| Command | Does |
|---|---|
| `init` | Writes the host file (mode 0600) when it is not there: `enabled: false` unless `--enable`, no keys, the allow roots of `--allow`, the delete actions unless `--action`. Refuses an allow root on the never list. |
| `set` | Changes only the values of the given flags, and writes a new file when there is none. `--allow` replaces the list. It prints the policy as one JSON line (the form of the policy report). With no flag it writes nothing. |
| `pair start` | Opens a pairing as `trust` does. Saves it in `~/.towertail/cleanup.pair.json` (mode 0600). Prints `{"code":"…","expires_ts":"…"}`. |
| `pair wait` | Waits up to 15 s for the key. Prints `{"state":"waiting\|ready\|expired","name":"…","user":"…","fingerprint":"…"}`. It saves the key in the pairing file and pins nothing. |
| `pair accept` | Pins the received key only when its fingerprint is `FINGERPRINT`. When there is no host file, it writes one with cleanup and stops off. It prints the policy as one JSON line. |
| `pair drop` | Removes the pairing and its key. Prints `{}`. |
| `trust` | Uses the saved endpoint and token of `start`. Opens a pairing (`POST /v1/sampler/cleanup-trust`) and prints the code. Polls `GET /v1/sampler/cleanup-trust/{id}` every 2 s for 10 min. Shows the key name, the user and the fingerprint, and asks `Trust this key? Compare the fingerprint with the app. [y/N]`. On `y` it adds the key and sets `node_id`. `--yes` is refused in this mode. A key name, user or node id with control characters (C0, C1, ESC, DEL, bidi controls or bad UTF-8) is refused with exit 1 and nothing changes. The code, the expiry and server errors are printed with these characters removed. |
| `trust --key-file` | Local mode for the Mac app. No server. Reads the SPKI key (PEM, base64 or DER) from the file or stdin. `--yes` skips the question. `--node-id` sets `node_id`. |
| `untrust` | Removes the key with the fingerprint. |
| `status` | Prints the policy, the keys with fingerprints, the never list and the last 10 lines of `cleanup.log`. |

**Limit of the pairing.** The host gets the key from the server, and the user compares it with the key that the web page shows. If an attacker controls the server and the web page at the time of a pairing, both can show the key of the attacker. After the pairing, the server cannot change the pinned keys. `trust --key-file` does not use the server.

The commands write the file through a temp file and refuse to write a bad file. Exit codes: 0 for success, 1 when the key is not trusted or not found or a pairing fails, 2 on Windows, with no known absolute home folder, with a bad host file or flag, or with no host file for a command that needs one. `init` and `set --enable` also exit with 2 when they run as root. The other commands work as root, because a sampler of root accepts stops. A new host file needs a sampler restart.

---

## 4. Output schema

One JSON object per sample. Newline-delimited in streaming mode. Fields are stable and versioned via the top-level `v` — bump on breaking changes.

```json
{
  "v": 1,
  "ts": "2026-04-20T19:42:07.103Z",
  "host": {
    "name": "db-primary",
    "os": "linux",
    "arch": "arm64",
    "kernel": "6.6.22-1-arm64",
    "uptime_s": 1048273,
    "sampler": "0.1.0+abc1234",
    "machine_id": "24c63e84-ed40-5734-bf08-72572b9bea7d"
  },
  "cpu": {
    "pct": 42.3,
    "load_1": 1.24,
    "load_5": 0.98,
    "load_15": 0.81,
    "cores": 8
  },
  "mem": {
    "used": 5814763520,
    "total": 16777216000
  },
  "swap": {
    "used": 0,
    "total": 0
  },
  "disks": [
    { "mount": "/",     "fs": "ext4", "used": 42949672960, "total": 107374182400, "inodes_used": 1546048, "inodes_total": 60923904, "volumes": ["/mnt/shared"] },
    { "mount": "/data", "fs": "xfs",  "used": 17179869184, "total": 53687091200 }
  ],
  "disk_io": {
    "read_bps":   4194304,
    "write_bps":  1048576,
    "read_cum":   2800479338496,
    "write_cum":  1525421113344
  },
  "net": {
    "rx_bps": 3355443,
    "tx_bps": 838860,
    "rx_cum": 198723849203,
    "tx_cum":  48239874321
  },
  "procs": {
    "root": false,
    "top_n": 20,
    "total": 312,
    "visible": 311,
    "items": [
      { "pid": 812, "ppid": 1, "name": "postgres", "cmd": "postgres: main", "user": "postgres", "cpu_pct": 42.7, "rss": 536870912, "threads": 6, "state": "S", "read_bytes": 58720256, "write_bytes": 12582912, "parent": "systemd", "read_bps": 1048576, "write_bps": 262144 },
      { "pid": 914, "ppid": 1, "name": "node",     "cmd": "node /app/server.js", "user": "app", "cpu_pct": 18.3, "rss": 430080000, "threads": 12, "state": "S", "cwd": "/srv/app/web", "repo": "/srv/app", "parent": "pm2", "gpu_pct": 3.4, "agent_pid": 52110 }
    ]
  },
  "ports": {
    "root": false,
    "collected_ts": "2026-04-20T19:42:05.001Z",
    "max_conn": 2000,
    "truncated": false,
    "total": 184,
    "items": [
      { "pid": 812, "name": "postgres", "user": "postgres", "listen_tcp": [5432], "est_out": 0, "est_in": 38 },
      { "pid": 914, "name": "node",     "user": "app",      "listen_tcp": [8080], "est_out": 47, "est_in": 12, "top_remote_ports": [{ "port": 443, "count": 41 }, { "port": 5432, "count": 6 }] }
    ]
  },
  "health": {
    "procs": 802,
    "zombies": 219,
    "zombie_parents": [{ "pid": 3676542, "name": "sling", "count": 208 }, { "pid": 2013753, "name": "firebolt", "count": 11 }],
    "pids_used": 6428,
    "pids_max": 232541,
    "files_used": 8928,
    "files_max": 9223372036854775807,
    "psi": { "cpu_some": 0.01, "mem_some": 0, "mem_full": 0, "io_some": 72.74, "io_full": 66.56 },
    "mem_pressure": 1,
    "mem_pressure_pct": 58,
    "mounts": { "local": 3, "network": 3, "virtual": 12, "network_by_type": { "nfs": 2, "cifs": 1 } },
    "docker": {
      "collected_ts": "2026-04-20T19:04:12.000Z",
      "volumes": 23, "volumes_unused": 4,
      "images": 34, "images_unused": 24,
      "containers": 17, "containers_stopped": 15,
      "build_cache": 126,
      "reclaimable": { "volumes": 4909358876, "images": 14433665111, "containers": 666881273, "build_cache": 6930850582, "total": 26940755742 },
      "runtime": { "name": "orbstack", "state": "running", "socket": "~/.orbstack/run/docker.sock", "answers": true }
    },
    "nfs": {
      "window_s": 600,
      "log": true,
      "sources": [
        { "source": "OrbStack", "mounts_per_h": 1408, "resets_per_h": 1402 },
        { "source": "nas01", "mounts_per_h": 0, "resets_per_h": 0, "not_responding_per_h": 6 }
      ]
    },
    "crashes": {
      "panics_7d": 1,
      "panics": [
        {
          "ts": "2026-12-14T06:28:38.000Z",
          "message": "Some one has grabbed a ref 1 state flags = 0x80004700 @nfs_vfsops.c:4912",
          "kext": "com.apple.filesystems.nfs",
          "uptime_s": 466590,
          "os_version": "macOS 15.7.3 (24G419)",
          "incident": "3D5DFC5C-7423-4A6A-9CE6-8245A1FEE2C1",
          "file": "panic-full-2026-12-14-060628.0002.panic"
        }
      ]
    },
    "sampler": {
      "sample_ms": 904,
      "timeouts_10m": 1,
      "timeout_collectors": ["ports"],
      "collectors": [
        { "name": "cpu", "tier": 1, "took_ms": 502, "result": "ok", "last_ts": "2026-04-20T19:04:13.252Z" },
        { "name": "ports", "tier": 2, "took_ms": 3000, "result": "timeout", "last_ts": "2026-04-20T19:03:58.100Z" },
        { "name": "docker", "tier": 2, "took_ms": 229, "result": "ok", "last_ts": "2026-04-20T19:04:12.000Z" },
        { "name": "nfs_mounts", "tier": 1, "took_ms": 1, "result": "ok", "last_ts": "2026-04-20T19:42:07.000Z" },
        { "name": "nfs_log", "tier": 2, "took_ms": 0, "result": "ok", "last_ts": "2026-04-20T19:42:06.800Z" },
        { "name": "panics", "tier": 2, "took_ms": 12, "result": "ok", "last_ts": "2026-04-20T19:35:00.000Z" }
      ]
    }
  },
  "agents": {
    "total": 3,
    "active": 1,
    "cpu_pct": 487.4,
    "rss": 1204224000,
    "procs": 11,
    "idle": {
      "count": 2,
      "cpu_pct": 0.3,
      "rss": 163840000,
      "items": [
        { "pid": 41107, "start_ts": "2026-04-20T08:15:02.000Z", "kind": "claude", "headless": false, "parent_pid": 41090, "session": { "id": "7c1d0e52-4b8a-4f0e-9d3a-0a5b6c7d8e9f", "title": "Fix the login test", "status": "idle" }, "driver": "tmux", "cpu_pct": 0.2, "rss": 98304000 },
        { "pid": 40220, "start_ts": "2026-04-19T17:02:44.000Z", "kind": "codex", "headless": true, "cpu_pct": 0.1, "rss": 65536000 }
      ]
    },
    "items": [
      {
        "pid": 52110, "start_ts": "2026-04-20T19:01:12.000Z", "kind": "claude", "headless": false, "parent_pid": 52101,
        "session": { "id": "3f9a1b64-2c7d-4e5f-8a90-1b2c3d4e5f60", "title": "Speed up the build", "status": "busy", "version": "2.1.0", "model": "claude-opus-4" },
        "drivers": [
          { "kind": "ssh", "pid": 52001, "start_ts": "2026-04-20T18:59:40.000Z", "ctx": { "client_ip": "203.0.113.7", "client_port": "50022", "tty": "/dev/pts/3", "user": "deploy" } },
          { "kind": "tmux", "pid": 52040, "start_ts": "2026-04-20T19:00:03.000Z", "primary": true, "ctx": { "pane": "%3", "session": "work", "socket": "/tmp/tmux-1000/default", "window": "2", "window_name": "build" } }
        ],
        "cwd": "/srv/app/service", "repo": "/srv/app", "cpu_pct": 481.2, "rss": 1073741824, "procs": 9,
        "top": { "pid": 52390, "name": "swiftpm-testing", "cpu_pct": 470.5 }
      },
      {
        "pid": 52204, "start_ts": "2026-04-20T19:03:30.000Z", "kind": "claude", "headless": true, "parent_pid": 52110,
        "session": { "id": "9d8c7b6a-5e4f-4a3b-9c2d-1e0f9a8b7c6d", "status": "busy", "version": "2.1.0" },
        "cwd": "/srv/app/service", "repo": "/srv/app", "cpu_pct": 6.2, "rss": 41943040, "procs": 2
      }
    ]
  },
  "skipped": [
    { "collector": "ports", "reason": "timeout", "last_ts": "2026-04-20T19:41:55.001Z" }
  ],
  "errors": []
}
```

### Field notes

- **`ts`**: RFC 3339 with millisecond precision, always UTC (`Z`). The host sets this; the Mac app trusts it for in-sample delta math but uses its own `Date()` for store keys (hosts can drift).
- **`cpu.pct`**: aggregate across cores, 0–100 (not 0–1). Computed as a 500 ms delta inside the sampler so one-shot mode doesn't need prior state.  On macOS the sampler adds the per-core counters for `cpu.pct` and the `*_ms` counters, because the host-wide counter updates late and gives false 0% values.
- **`cpu.load_1` / `load_5` / `load_15`**: UNIX load average. **Always `0` on Windows** — Windows has no native load-average metric (no `/proc/loadavg` equivalent, no `sysctl vm.loadavg`). The Mac/Windows clients render "—" when all three are zero AND the host is `os=windows`.
- **`mem.used`**: `total - available` on Linux, `app + wired + compressed` on Darwin. Excludes cached/inactive so the percentage matches what a human would call "memory in use."
- **`disks`**: one object per local mount. If `--no-disk` is set, omit the array entirely (not `[]`). The sampler skips these mounts:
  - Virtual mounts: `tmpfs`, `devfs`, `devtmpfs`, `overlay`, `map auto_home`, `squashfs`, `autofs` and the other synthetic types (`proc`, `sysfs`, `cgroup`, and so on).
  - Network mounts: `nfs`, `nfs4`, `smbfs`, `cifs`, `smb3`, `afpfs`, `webdav`, `davfs`, `9p`, `ceph`, `glusterfs`, `macfuse`, `osxfuse`, the FUSE types `fuse.sshfs`, `fuse.rclone` and `fuse.s3fs`, and each mount with a device that starts with `OrbStack:`. A stat on a network mount can block for a long time. On Linux, the sampler keeps `fuseblk` and `fuse.mergerfs`.
  - Mounts under `/System/Volumes/`, `/snap/` and `/var/folders/`, and read-only mounts other than `/`.

  The sampler reads each mount with a time limit. A mount with no `statfs` result in time is not in `disks`, and `errors` has a line for it. The sampler also stops after a total time limit of 2 s.
- **`disk_io`**: system-wide aggregate disk I/O summed across physical block devices (partitions are rolled up into their parent device to avoid double-counting). `read_cum` / `write_cum` are lifetime byte counters (same contract as `net.rx_cum` / `tx_cum`); the Mac app recomputes deltas across polls. `read_bps` / `write_bps` are from a short in-sampler delta window so one-shot mode produces a usable rate without prior state. Omitted when `--no-disk` is set.
- **`net.rx_bps` / `tx_bps`**: always 0. The consumer computes rates from the `rx_cum` / `tx_cum` deltas.
- **`net.rx_cum` / `tx_cum`**: lifetime counters. The Mac app can recompute deltas across polls as a cross-check, and detect counter resets (reboots) when `rx_cum` decreases.
- **Tiers**: tier 1 is in each sample and starts no child process: `cpu`, `mem`, `swap`, `disks`, `disk_io`, `net` and `host` (including `uptime_s`). `nfs_mounts` is also tier 1: it reads the mount table and starts no child process. Tier 2 is `procs` (with `agents`), `ports`, `health`, `mounts`, `docker`, `nfs_log` and `panics`. `mounts`, `docker`, `nfs_log` and `panics` fill parts of the `health` block. A tier-2 collector runs in the background. One sample waits for it for 3 s at most. When it is late, the sample has the last good block of the collector and a `skipped` entry. A collector does not start again while its last run is busy. A run of `ports` stops after 15 s. A run of `docker` stops after 30 s and one sample waits for it 2 s at most. `mounts`, `docker`, `nfs_log` and `panics` give no `skipped` entry: `health.sampler` shows their state. A late run that ends later still saves its value for the next sample. In `--once` mode there is no earlier value, so a late block is omitted.
- **`skipped`**: optional list of the tier-2 collectors that gave no fresh value in this sample. Omitted when the list is empty. `collector` is `procs`, `ports` or `health`. `reason` is `timeout` (the run of this sample did not end in 3 s) or `busy` (a run from an earlier sample is not ended). `last_ts` is the time at which the block in this sample was collected. It is omitted when the collector has no good value yet: the block is then also omitted. A client must ignore values of `reason` that it does not know.
- **`errors`**: non-fatal collector errors (e.g., "netstat returned -1 for iface veth0", "disk.Usage(/Volumes/nas): no result in 1s, mount skipped", "disk: time limit 2s reached, 12 mounts not read"). The Mac app logs these but still ingests the rest of the sample.
- **`machine_id`**: optional, read-only. `/etc/machine-id` on Linux, `IOPlatformUUID` on Darwin. Omitted when unavailable (containers without `machine-id`, hardened kernels, etc.). On Linux it is also omitted when the host has no `/etc/machine-id` and no readable `/sys/class/dmi/id/product_uuid`, because the fallback (the boot id) changes at each reboot. The app uses it as a secondary key to detect hostname renames or collisions — the primary key is still the user-configured SSH target.
- **`procs`**: optional per-process table. Omitted when `--no-proc` is set. `root=true` means the sampler ran with euid 0, so the list is comprehensive across users (Linux: full `/proc` visibility; macOS: `kinfo_proc` with other-user fields filled). `root=false` + macOS means the list only contains the SSH user's own processes. `top_n` echoes the requested cap; `total` is the full process count on the host; `visible` is how many the sampler could inspect (lower than `total` when some entries were gated). `items` is the union of top-N by `cpu_pct`, top-N by `rss` and the top 10 by I/O rate (`read_bps` + `write_bps`, only rows with a rate above 0) and the top 5 by `gpu_pct` (only rows above 0), deduped by pid, ordered CPU-desc. `cpu_pct` is computed from a 500 ms self-sampling delta (same window as aggregate CPU) so it matches `top(1)`'s aggregate-across-cores convention (0..100×cores). `rss` is resident set size in bytes. Per-proc `user`, `cmd`, `threads`, `state`, `ppid`, `start_ts`, `cwd`, `repo` and `parent` are best-effort and omitted when the kernel denies access. The sampler reads `ppid`, `user`, `cmd`, `threads`, `start_ts`, `cwd`, `repo` and `parent` only for the rows that stay after the cut, so a host with many processes costs less.
- **`procs.skipped`**: `true` when `total` is above `--proc-scan-max`. The per-process scan did not run, so `visible` is `0` and `items` is empty. Omitted when `false`.
- **`disks[].volumes`**: the other mount points of the same APFS container (macOS). The volumes of one container share the space, so the sampler reads one row for them. The row is `/`, or else the mount point with the shortest path. Omitted when the row has no other volume.
- **`disks[].inodes_used` / `inodes_total`**: inode counts from `statfs`. Omitted when the filesystem reports no inodes (btrfs, NTFS, some network mounts).
- **`health`**: cheap host-level health signals. Omitted when `--no-health` is set. The block also has the parts `mounts`, `docker`, `nfs`, `crashes` and `sampler`. When the `health` collector has no value yet, the block still has `mounts` and `sampler`, and `procs` is `0`. Every field except `procs` is optional and omitted when the OS does not expose it. Collection does one light pass over the process table (Linux: `/proc/<pid>/stat` only; macOS: one `kern.proc.all` sysctl) and reads a few kernel counters. No root needed.
  - `procs`: process count on the host.
  - `zombies`: processes in the zombie state (exited but not reaped by their parent). Linux and macOS only.
  - `zombie_parents`: up to 3 parents that hold the most zombies, most first. Omitted when `zombies` is `0`. A high count under one parent is almost always a parent that never calls `wait()`.
  - `pids_used` / `pids_max`: Linux: total tasks (threads included) from `/proc/loadavg` against `min(kernel.pid_max, kernel.threads-max)`. macOS: process count against `kern.maxproc`. At the limit, `fork()` fails with `EAGAIN`.
  - `files_used` / `files_max`: open file handles against the system limit. Linux `/proc/sys/fs/file-nr`, macOS `kern.num_files` / `kern.maxfiles`.
  - `psi`: Linux pressure stall information, `avg10` in percent: the share of the last 10 s in which some (`*_some`) or all (`*_full`) non-idle tasks waited for CPU, memory, or I/O. Omitted when `/proc/pressure` is absent (kernel < 4.20 or `psi=0`).
  - `mem_pressure`: macOS `kern.memorystatus_vm_pressure_level`: `1` normal, `2` warn, `4` critical.
  - `mem_pressure_pct`: macOS only. The share of memory in use as the kernel memory status sees it: `100 − kern.memorystatus_level`. `kern.memorystatus_level` is the "System-wide memory free percentage" that the `memory_pressure` tool shows. The value is an integer from 0 to 100. A higher value is worse. The field is omitted when the sysctl is not available. Clients compare it with the memory pressure threshold. Use `mem_pressure` only when this field is missing.
  - `mounts`: the count of mounts by class, from the mount table without a `statfs` call. `local`, `network` and `virtual` use the same classes as `disks` (§4, `disks`). `network_by_type` counts the network mounts by file system type, for example `nfs`. Omitted when there is no network mount. OrbStack makes one NFS mount for each Docker volume and image, so a high `network` count can mean unused Docker volumes.
  - `docker`: the Docker usage from `GET /system/df` of the Docker Engine API over a unix socket. The block is omitted when the host has no Docker socket, with `--no-docker`, and on Windows. The sampler uses the first socket that exists: `DOCKER_HOST` (`unix://` only), `~/.orbstack/run/docker.sock`, `~/.docker/run/docker.sock`, `~/.colima/default/docker.sock`, `/var/run/docker.sock`. It reads Docker every 60 s in push mode, and a late result stays as the last good value. Fields:
    - `collected_ts`: the time of the read.
    - `volumes`, `images`, `containers`, `build_cache`: the item counts. `build_cache` counts cache records.
    - `volumes_unused`: volumes with no container (`UsageData.RefCount` is `0`). `images_unused`: images with no container. `containers_stopped`: containers that are not `running`.
    - `reclaimable`: bytes that a clean-up frees: the size of the unused volumes and images, the write layer of the stopped containers, and the build cache that is not in use and not shared. `total` is the sum. The value for images ignores layers that images share, so it can be higher than the number of `docker system df`.
    - `error`: set when the socket exists but the read failed, for example `permission denied` or `docker api: status 500`. The counts are then `0`. Omitted when the read worked.
    - `runtime`: the program that runs the engine. The block is also there when `error` is set.
      - `name`: `orbstack`, `docker_desktop`, `colima` or `other`. The sampler takes the name from the socket path. A client must ignore names that it does not know.
      - `state`: `running`, `stopped` or `unknown`. For OrbStack the sampler runs `orb status`. For the other runtimes the state comes from the ping. A failure gives `unknown`.
      - `socket`: the socket path, with `~` in place of the home folder. Omitted when there is no socket.
      - `answers`: `true` when `GET /_ping` of the engine works.
  - `nfs`: the NFS mount activity for each source. Omitted when the host has no NFS mount, no event and no kernel log reader, and with `--no-health`. The sampler keeps a ring of 10 one-minute buckets for each source. A rate is the sum of the last 10 full minutes times 6, so it changes at most one time each minute. The sampler sends no path.
    - `window_s`: the time that the rates cover, from 0 to 600.
    - `log`: `false` when no kernel log reader ran in the window. `resets_per_h` and `not_responding_per_h` are then not counted. A reader runs when `--no-nfs-log` is off: a `log stream` child in `stream` and `push` mode (it restarts after 1 min, at most 6 starts in 1 h), and `log show` in `--once` mode (at most one time each 60 s, with a limit of 10 s).
    - `sources[]`: one row for each NFS server. `source` is `OrbStack` for a device that starts with `OrbStack:`. For `host:/path` it is `host`. Omitted when there is no row.
    - `sources[].mounts_per_h`: the NFS mounts that the mount table adds, plus the failed mirror mounts in the kernel log.
    - `sources[].resets_per_h`: the failed mirror mounts with error 54 or 32 (connection resets).
    - `sources[].not_responding_per_h`: the `nfs server <host>: not responding` events of the kernel log. Omitted when `0`.
  - `crashes`: the kernel panic reports of the last 7 days (macOS only). The sampler reads the `*.panic` files in `/Library/Logs/DiagnosticReports`. Omitted with `--no-health` and on Linux and Windows. The sampler lists the folder every 10 min in `stream` and `push` mode, and it parses only files that are new or changed.
    - `panics_7d`: the count of panics in the last 7 days, by panic time.
    - `panics[]`: at most 5 panics, newest first. Omitted when there is none.
    - `panics[].ts`: the time of the panic, in UTC with milliseconds. `message`: the panic text, at most 200 characters. `kext`: the kernel extension in the backtrace, for example `com.apple.filesystems.nfs`. `uptime_s`: the seconds between boot and panic. `os_version`, `incident`: from the report. `file`: the base name of the report file. Each key but `ts` and `message` is omitted when unknown.
    - `error`: set when the sampler cannot read the folder, for example `permission denied`. Omitted when the read worked.
  - `sampler`: the health of the sampler itself.
    - `sample_ms`: the time that this sample took to build, in milliseconds.
    - `timeouts_10m`: the count of collector timeouts in the last 10 minutes. `timeout_collectors`: the sorted names of these collectors, each name once. Omitted when there is no timeout.
    - `collectors`: the last run of each collector, tier 1 first, then by name. `name` is `cpu`, `disk_io`, `disks`, `host`, `mem`, `net`, `procs`, `ports`, `health`, `mounts`, `docker`, `nfs_mounts`, `nfs_log` or `panics`. `tier` is `1` or `2`. `took_ms` is the run time (for `timeout` and `busy`, the time that the sample waited). `result` is `ok`, `timeout` (the run did not end in time), `busy` (an earlier run is not ended), `error` (the run gave error lines, or `docker.error` is set) or `off` (a flag turned it off). `last_ts` is the time of the last good value. Omitted when there is none. A client must ignore names and results that it does not know. `docker` is not in the list when the host has no Docker socket.
- **`procs.items[].read_bytes` / `write_bytes`**: lifetime cumulative per-process disk I/O in bytes. Only present when the sampler can read the counters. **Linux** reads `/proc/<pid>/io`, which is mode 0400 and requires either owning the process or `CAP_SYS_PTRACE` (grant once via `sudo setcap cap_sys_ptrace+ep ~/.towertail/towertail-sampler`); rows without the capability omit both fields. **Windows** uses `GetProcessIoCounters`, which the owning user can call by default — per-proc I/O is populated for the sampler's own user out of the box, and for all users when the sampler runs elevated. **macOS** does not surface per-process I/O via any API gopsutil supports today, so both fields are always omitted there. Clients distinguish `null` (no visibility) from `0` (truly no I/O since start).
- **`procs.items[].read_bps` / `write_bps`**: per-process disk I/O rate in bytes per second. The sampler reads the I/O counters twice, once at each end of the ~200 ms CPU window, and divides the difference by the elapsed time. The fields are omitted when one of the two reads fails, or when a counter goes down. Visibility is the same as for `read_bytes` / `write_bytes`, so macOS always omits them. A rate of `0` means no I/O in the window. The rate is a short sample, not an average.
- **`procs.items[].gpu_pct`**: the GPU busy time of the process, in percent of wall time, over the CPU window. The source is the IORegistry: the sampler adds the `AppUsage.accumulatedGPUTime` of each GPU user client of the process, reads it twice around the CPU window, and divides the difference by the elapsed time. 100 means one GPU that is busy all the time. The field is macOS only. It is omitted on Linux and Windows, when the read fails, and when the process has no GPU client in both reads. A failed read adds one `gpu: ...` line to `errors`. A value of `0` means a GPU client with no GPU work in the window. The read needs no privilege.
- **`procs.items[].cwd`**: the working folder of the process, as an absolute path. Omitted when the OS denies the read, and when `--no-proc-cwd` is set or the server sent `proc_cwd: false`.
- **`procs.items[].repo`**: the absolute path of the nearest folder, from `cwd` upward, that holds a `.git` entry (a folder, or a file in a worktree). Omitted when there is none. The lookup has a budget of 100 ms for each scan and a cache of the folders it read. When the budget ends, the rows that remain have no `repo`. Omitted with `cwd`.
- **`procs.items[].parent`**: the name of the process with pid `ppid`. The sampler sends the raw name, also for pid 1 and for init systems. Omitted when the parent is not in the scan.
- **`procs.items[].agent_pid`**: the pid of the AI agent that owns the row. The row of the agent itself has its own pid. A process belongs to its nearest agent ancestor, so a sub-agent owns its own children. Omitted when no agent owns the row, and with `--no-agents`.
- **`agents`**: the roll-up of AI sessions. A session is one top-level agent with its sub-agents. The sampler reads the full process table of the host in one pass, so an agent shows even when it is not in `procs.items`. Omitted with `--no-proc`, with `--no-agents`, and when `procs.skipped` is `true`. The sampler sends the full context on each sample: the client keeps no state. The agent kinds are `claude`, `codex`, `opencode`, `gemini` and `generic`.
  - `total`, `active`, `idle.count`: the numbers of top-level sessions. Always `total == active + idle.count`.
  - `cpu_pct`, `rss`, `procs`: the sums over all sessions. Each process counts for one agent only. `cpu_pct` is in percent of one core (100 is one core).
  - `idle`: the sessions below both limits (CPU under 5% and RSS under 500 MB). `cpu_pct` and `rss` are the sums of these sessions.
  - `items[]`: the agents of the sessions at or above one limit (CPU 5% of one core or RSS 500 MB), most CPU first. A sub-agent has its own item with `parent_pid` set. `cpu_pct`, `rss` and `procs` count only the processes that the agent owns. `headless` is `true` for a non-interactive run.
  - `items[].session`: the session context that the agent profile reads: `id`, `title`, `status`, `version` and `model`. Each key is omitted when unknown. `model` comes from the last assistant record of the transcript. The sampler never sends a prompt or a secret.
  - `items[].drivers[]`: the stack that runs the agent, outer to inner. `kind` is, for example, `orca`, `conductor`, `trebi`, `jobi`, `github`, `gitlab`, `buildkite`, `circleci`, `jenkins`, `ci`, `cursor`, `windsurf`, `vscode`, `jetbrains`, `ssh`, `container`, `systemd`, `tmux`, `screen`, `cron`, `launchd`, `shell`, `terminal` or `detached`. `primary` marks the layer that the UI shows first. A new profile needs no schema change.
  - `items[].drivers[].ctx`: a map from string to string. The keys by kind: `orca`: `terminal`, `version`, `worktree_id`, `tab_title`, `workspace`, `orphaned`. CI kinds: `repo`, `workflow`, `job`, `run_id`, `attempt`, `runner`, `server`, `project`, `pipeline_id`, `job_id`, `url`. `ssh`: `client_ip`, `client_port`, `tty`, `user`. `tmux`: `pane`, `socket`, `session`, `window`, `window_name`. `screen`: `session`. IDE kinds: `app`, `version`. `terminal`: `app`, `version`, `session_id`. `shell`: `shell`, `tty`. `container`: `container_id`. `systemd`: `unit`. `launchd`: `label`. `conductor`: `workspace`. `trebi`: `run`, `workspace`, `agent`. `jobi`: `task`, `tool`. A client must ignore keys that it does not know.
  - `items[].cwd`, `items[].repo`: the working folder of the agent and its repo root, as for `procs.items[].cwd` and `repo`. Omitted with `--no-proc-cwd` or when the server sent `proc_cwd: false`.
  - `items[].top`: the owned process with the most CPU. Omitted when the agent owns no other process.
  - `idle.items[]`: up to 100 short rows of the idle sessions, most CPU first. A row has `pid`, `start_ts`, `kind`, `headless`, `parent_pid`, `session` (`id`, `title` and `status` only), `driver` (the kind of the primary driver), `cpu_pct` and `rss`. It has no `drivers` and no `top`. `idle.count` can be larger than the length of `items`.
  - Cost: the scan reads the environment of a process only for the keys of the profiles (§7). Detail reads (titles, tmux and Orca names) run in the background and show in a later sample. In `--once` mode the sampler waits at most 1 s for them. It then saves them in `~/.towertail/agents-cache.json` (mode 0600), and the next `--once` run shows them at once. The file holds titles and context, no environment value. Entries older than 24 h are dropped.
- **`AgentDetail`** (§3.6, the `agent_detail` result): the shape and its fixture are `pkg/schema/agents.go` and `testdata/agent-detail-v1.json`. The `v` key has its own version, `AgentDetailVersion`. A client must ignore keys that it does not know.
- **`ports`**: per-process aggregate of open sockets. Refreshed every `--ports-interval` (default 10s) in streaming mode and re-emitted unchanged in between — `collected_ts` is the wall-clock when the snapshot was actually built and lets the client render staleness. Omitted when `--no-ports` is set, and when no run has ended yet. On macOS, the sampler reads the sockets with libproc (`proc_info`, no cgo). When libproc fails as a whole, it runs `lsof -b -w -S 2` and kills it at the time limit of 15 s. The sampler never uses gopsutil's `lsof` call, because `lsof` waits for each stuck NFS mount. `root` mirrors `procs.root` (matters because non-root on Linux can see system-wide listeners but PIDs for *other users'* sockets come back as 0). `total` is the number of connections that the sampler read; `truncated=true` when `max_conn` was hit and some connections are not represented. Each `items[]` row is one PID: `listen_tcp` / `listen_udp` are sorted, deduped local ports the process is listening on, `est_out` / `est_in` count outbound vs inbound ESTABLISHED TCP connections (inbound = peer connected to one of our listeners; outbound = we connected to a peer), `udp_sockets` counts UDP sockets without a peer (UDP is connectionless — this is "how many open UDP ports this process holds"), `top_remote_ports` is the most-frequent remote ports for outbound connections capped at 5 entries (so the UI can spot "talking to a lot of :443" patterns). Listening sockets and processes with no sockets are skipped — empty `items[]` is normal on a quiet host. Aggregating server-side keeps the wire payload bounded (≤50 rows in practice) regardless of connection count.

Omitted fields for v1: per-CPU breakdown, temperature, host-wide GPU, sensors, per-process network bytes (not exposed by Linux or macOS kernels without root + eBPF / private frameworks). Per-process disk I/O **is** included but may be `null` per-row on Linux without `CAP_SYS_PTRACE` and is always `null` on macOS.

---

## 5. Build matrix

Built from one Go source tree. `go build` for each target. All binaries are pure-Go where possible (cgo off unless gopsutil forces it on a target).

| Target triple | GOOS / GOARCH | Notes |
|---|---|---|
| `linux-amd64` | linux / amd64 | x86_64 servers, EC2 |
| `linux-arm64` | linux / arm64 | Raspberry Pi 4+, Graviton, Ampere |
| `linux-armv7` | linux / arm (GOARM=7) | Raspberry Pi 3, older ARM SBCs |
| `darwin-arm64` | darwin / arm64 | Apple silicon Macs as remote hosts |
| `darwin-amd64` | darwin / amd64 | Intel Macs as remote hosts |
| `windows-amd64` | windows / amd64 | Windows 10 1809+ / Windows Server 2019+. Binary name has `.exe` extension. |
| `windows-arm64` | windows / arm64 | Windows 11 on ARM (Surface Pro X, Copilot+ PCs). `.exe` extension. |

**Seven builds.** Embedded into the Mac/Windows app bundle at `Towertail.app/Contents/Resources/samplers/<triple>/towertail-sampler[.exe]`. Total bundle bloat ≈ 42MB at `-ldflags="-s -w"`; acceptable.

**Windows notes.**
- Binary name is `towertail-sampler.exe`.
- Default deploy path on a remote Windows host is `%USERPROFILE%\.towertail\towertail-sampler.exe`.
- Bootstrap detection runs `ssh host "uname -sm || ver"`; Unix hosts return `uname`, Windows falls through to `ver` (e.g. `Microsoft Windows [Version 10.0.22000.1]`). The client parses both to pick a triple.
- `scp` to Windows uses forward slashes (OpenSSH on Windows accepts them) and targets the `%USERPROFILE%/.towertail/` path.
- `cpu.load_1/5/15` are always zero (no load-average concept on Windows — see §4).

FreeBSD / OpenBSD support is post-v1 — add `freebsd-amd64` when requested.

---

## 6. Bootstrap handshake

Runs once per host, and again whenever the Mac app's bundled sampler version differs from what's installed. Owned by `SamplerBootstrap.swift` on the Mac side.

```
┌─ Mac app ──────────────────────────┐            ┌─ Remote host ────────────┐
│                                    │            │                          │
│ 1. detect arch                     │─── ssh ───▶│ uname -sm → "Linux aarch64" │
│                                    │◀────────── │                          │
│ 2. probe existing                  │─── ssh ───▶│ ~/.towertail/towertail-sampler --version │
│                                    │◀────────── │ (or: command not found)  │
│                                    │            │                          │
│ 3. if missing OR version mismatch: │            │                          │
│    choose Resources/samplers/linux-arm64/towertail-sampler                     │
│                                    │─── scp ───▶│ ~/.towertail/towertail-sampler.new   │
│                                    │─── ssh ───▶│ mkdir -p ~/.towertail &&  │
│                                    │            │ chmod +x ~/.towertail/towertail-sampler.new && │
│                                    │            │ mv -f ~/.towertail/towertail-sampler.new ~/.towertail/towertail-sampler │
│                                    │            │                          │
│ 4. self-check                      │─── ssh ───▶│ ~/.towertail/towertail-sampler --self-check │
│                                    │◀────────── │ ok                       │
│                                    │            │                          │
│ 5. steady state: poll              │─── ssh ───▶│ ~/.towertail/towertail-sampler --once │
│                                    │◀── json ── │                          │
└────────────────────────────────────┘            └──────────────────────────┘
```

**Arch detection.** `uname -sm` → map to one of the seven triples. Unknown → fall back to `linux-amd64` and surface "Unsupported host arch — please report" in the card's offline reason.

**Atomic replace.** Write to `sampler.new` then `mv -f` so an in-flight streaming sampler invocation never sees a half-written binary. (Busy `ETXTBSY` on Linux is avoided this way too.)

**Failure modes.**
- `scp` denied (no write to `~/.towertail`): show "Home directory not writable" in the card. Don't retry in a tight loop.
- `--self-check` fails (missing glibc on Alpine, etc.): mark host as `offline(reason: "sampler incompatible")`. Don't retry the upload until user clicks refresh.
- `ETXTBSY` despite atomic replace (old kernel): kill the streaming invocation first, then upload.

---

## 7. Permissions

Running as the SSH-authenticated **non-root** user:

**Works (no privilege needed):**
- `gopsutil/cpu` — aggregate CPU %, load avg, core count (reads `/proc/stat`, `/proc/loadavg` on Linux; `host_statistics` / `sysctl` on Darwin).
- `gopsutil/mem` — total/available/used/swap (reads `/proc/meminfo`; `host_statistics64` on Darwin).
- `gopsutil/disk` — mount list and usage via `statfs`. Mounts the user can `read` on.
- `gopsutil/disk.IOCounters` — aggregate device-level read/write byte counters via `/proc/diskstats` (world-readable on Linux) or IOKit (Darwin, no elevation needed).
- `gopsutil/net` — interface counters via `/proc/net/dev` (world-readable on Linux); `getifaddrs` on Darwin.
- Hostname, uptime, kernel version, arch.
- **Per-process basics** (pid, ppid, name, cmdline, user, CPU%, RSS, threads, state) — `/proc/<pid>/stat` + `/proc/<pid>/cmdline` are world-readable on Linux. On Darwin the sampler sees **only the SSH user's own processes** via `sysctl kinfo_proc` when running non-root — the `procs.root` field in the sample signals which regime is active so the Mac app can show a "running as non-root on macOS" badge.
- **Per-process disk I/O for the SSH user's own processes** — `/proc/<pid>/io` is 0400 but owned by the process's user, so the SSH user sees their own rows without elevation. Other users' rows require `CAP_SYS_PTRACE` (see below). Always omitted on macOS.
- **Per-process GPU time** (macOS) — the sampler runs `ioreg -a -l -r -d 2 -c IOAccelerator` and reads the GPU user clients of all users, with no privilege. It reads twice for each sample (about 60 ms each) and stops each read after 1 s.

**Needs elevated access (auto-detected; sampler degrades gracefully):**
- Per-process **I/O** counters for processes owned by **other** users (`/proc/<pid>/io` is 0400). Granted by `CAP_SYS_PTRACE` on the binary — see §7 bottom. Without it, the sampler still emits the field for the SSH user's own processes and silently omits it for the rest.
- Per-process **open fd** enumeration across other users (`/proc/<pid>/fd` is 0500 user-only).
- `/proc/1/mounts` on some hardened distros — use `/proc/self/mounts` instead. gopsutil does this correctly.
- `/proc/net/sockstat` on kernels with `restricted_net_hostname` — surface in `errors[]`, keep going.
- **macOS**: per-process CPU/mem/cmdline across **other users** requires root (or a signed entitlement + taskgated trust). The sampler auto-detects this via `geteuid() == 0` and sets `procs.root` accordingly so the Mac app can display visibility honestly instead of a misleadingly short list.

**If the user later wants root-gated metrics** (per-proc I/O, cross-user visibility on macOS), the path is `sudo setcap cap_sys_ptrace,cap_dac_read_search+ep ~/.towertail/towertail-sampler` on Linux, or invoking the sampler under `sudo` via SSH. The sampler checks euid at startup and widens the `procs` payload automatically.

**AI sessions.** The sampler reads the environment of a process only for a fixed allow-list of keys. The keys come from the agent and driver profiles. It drops all other values at once and never logs a value. It never reads `~/.claude/sessions/*.key`. Detail runs only for processes of the sampler user. The detail commands (`tmux`, `orca`) run with no shell and a 2 s limit. `--no-agents` turns the whole feature off.

**Scans.** The `scan` subcommand runs as the SSH user and needs no privilege. The size index (`--index`) holds folder names, the names of large files and their sizes. It holds no file content. Its folder has mode 0700 and its files have mode 0600. Folders that the user cannot read go into `no_access`. On macOS, the app that starts the sampler needs Full Disk Access to read `~/Library/Mail`, `~/Library/Messages` and other protected folders. Without it these folders are in `no_access`. A recommendation with `elevated: true` needs `sudo` or an administrator shell. The sampler never runs these commands: the user copies them.

**Windows permissions.** `IsRoot()` on Windows maps to an **elevated token** (same thing as a process launched from an "Administrator: PowerShell" session). Non-elevated users already see per-process `read_bytes`/`write_bytes` for their own processes via `GetProcessIoCounters`; running elevated extends that to all users' processes and unlocks kernel-protected entries (PID 0, PID 4 System). Aggregate CPU/mem/disk/net need no elevation. The sampler detects elevation via `OpenProcessToken` + `TokenElevation` and surfaces it as `procs.root=true`.

---

## 8. Trust & supply chain

- **Open-source.** The sampler source is in this repo ([towertail/sampler](https://github.com/towertail/sampler)). Reproducible build: `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/towertail/sampler/internal/version.Version=<semver> -X github.com/towertail/sampler/internal/version.SHA=<sha>" ./cmd/sampler`.
- **Signing.** The sampler binary itself is unsigned (Linux doesn't care; macOS targets don't check because `scp` doesn't set `com.apple.quarantine`). The Mac **app** is Developer ID signed and notarized, so users trust the binary transitively through the app bundle.
- **Fingerprint verification.** After scp, the Mac app runs `shasum -a 256 ~/.towertail/towertail-sampler` and compares against the embedded manifest. Mismatch → abort bootstrap, flag as offline with reason "sampler integrity check failed" and log.
- **No network calls from the sampler** in the `once`, `stream`, `scan` and `self-check` modes. It reads local counters and writes stdout. It does not resolve DNS, open sockets outbound, or contact any server.
- **Exception:** the `push` and `start` modes (experimental) send samples over HTTPS to a Towertail server. `start --join` also calls the join route of the server one time.
- **Token.** `sampler.token` has mode 0600. The token comes on stdin (`--token-file -`) or from a file, never in argv.
- **Disk scans in push mode.** A scan result holds file and folder names. The sampler sends it to the server only when both opt-ins are on: the node has `allowDiskScan: true` on the server, and the sampler runs with `--allow-disk-scan`. Both are off by default.

---

## 9. Source layout

```
.
├── go.mod
├── go.sum
├── cmd/
│   └── sampler/
│       └── main.go              # CLI (urfave/cli), mode dispatch, JSON emit
├── internal/
│   ├── attrib/                  # AI session attribution: engine, env allow-list, detail cache, agent and driver profiles
│   ├── collect/                 # gopsutil wrappers: cpu, mem, disk, net, host, proc, ports (libproc on macOS), health
│   ├── proctree/                # one-pass process table (pid, ppid, name, start, uid, tty) and tree queries
│   ├── cleanup/                 # signed cleanup orders: host file, never list, checks, deletes in os.Root, log
│   ├── push/                    # push mode, disk scan jobs and cleanup orders (experimental)
│   ├── scan/                    # scan mode: walker, prune, categories, cleanup rules
│   ├── tier/                    # runner for tier-2 collectors: wait, last good value, skipped entry
│   └── version/
│       └── version.go           # ldflags-injected Version + SHA
├── pkg/
│   ├── cleanup/                 # plan digest, order hash, WebAuthn ES256 verify (standard library only; the server imports it)
│   └── schema/
│       ├── sample.go            # Sample struct + JSON marshaling (public wire contract)
│       ├── scan.go              # scan lines (public wire contract)
│       ├── cleanup.go           # known cleanup actions, plan items, fingerprints, orders, reports (public wire contract)
│       └── push.go              # push protocol shapes: join, ingest replies, control messages (public wire contract)
├── testdata/                    # sample JSON fixtures
├── docker/                      # container image for push mode
└── README.md
```

The build script iterates the seven triples, runs the Go build, and writes `<triple>/towertail-sampler[.exe]` plus a `manifest.json` with the sha256 of each binary. The app bundles these files at `Towertail.app/Contents/Resources/samplers/<triple>/`.

---

## 10. Testing

- **Go unit tests** in `internal/collect/*_test.go` — deterministic fakes for procfs/sysctl.
- **Integration** via Docker: `test/linux-amd64.dockerfile` (planned) boots Debian slim, drops a known load, runs `sampler --once`, asserts schema and plausible ranges. Same for Alpine (musl) to catch cgo surprises.
- **macOS integration** has to run on the dev machine directly (no darwin-in-docker). A simple `go test -tags=integration` with `runtime.GOOS == "darwin"` gates.
- **Schema contract test** in Go: `pkg/schema` decodes `testdata/sample-v1.json` with unknown fields disallowed, encodes it again, and checks that each JSON key of the schema types is in the fixture. `cmd/sampler` builds one live sample and checks that each key is in the fixture.
- **Agent detail contract test.** `pkg/schema` decodes `testdata/agent-detail-v1.json` with unknown fields disallowed, and checks that the fixture holds each key of `AgentDetail`. The kill tests use fake process tables and, on unix, a process tree that the test starts itself.
- **Scan contract test.** `internal/scan` makes `testdata/scan-<os>.ndjson` from fake trees (`go test ./internal/scan -run TestGoldenFixtures -update`) and fails when a fixture is out of date. The `testdata/scan-incremental*.ndjson` fixtures are written by hand. `pkg/schema` decodes each line with unknown fields disallowed and checks that the fixtures hold each key of the scan types. The scan tests check the plan items of each rec: action, absolute path, fingerprint and bytes. The scan tests also run each `sh` command in bash and each `pwsh` command in PowerShell (when it is installed) with awkward folder names.
- **Plan digest test.** `pkg/cleanup` checks each vector of `testdata/cleanup-digest-v1.json` (`go test ./pkg/cleanup -update` writes it again). The Mac app and the web app keep a copy and check the same vectors.
- **Order hash test.** `pkg/cleanup` checks each vector of `testdata/cleanup-order-v1.json` and `testdata/stop-order-v1.json` the same way. The WebAuthn tests sign assertions with a key that the test makes (`pkg/cleanup/cleanuptest`). `internal/cleanup` runs signed stops with a fake stopper, and signed orders on temp folders: each refusal code, symlink swaps, a parent folder that changes after the checks, a new inode, the budget, an overflow of the item bytes, an entry on another device, and the host file modes. The never list tests check case folding, NFD names and file identity.
- **Schema contract test** on the client side: decode the same fixture into the client `Sample` type and fail on unknown fields. Each sampler release ships `sample-v1.json`, `agent-detail-v1.json` and the `scan-<os>.ndjson` fixtures as assets for these tests.

---

## 11. Versioning & compatibility

- **Sampler version** = semver, injected via `-ldflags "-X github.com/towertail/sampler/internal/version.Version=0.1.0 -X github.com/towertail/sampler/internal/version.SHA=abc1234"`. `--version` prints `towertail-sampler 0.1.0+abc1234`. The `host.sampler` field holds `0.1.0+abc1234`.
- **Schema version** = top-level `v` integer. Bumped only on breaking changes. The app refuses to parse samples with `v > appKnownV` (future-proof) and gracefully degrades for `v < appKnownV` (backward-compat).
- **Contract rule.** `testdata/sample-v<N>.json` is the wire contract. A change to `pkg/schema` also updates `testdata/sample-v1.json`; the Go tests fail until the two agree. A breaking change bumps `SchemaVersion` and adds `testdata/sample-v<N>.json`.
- **Rollout.** When the app ships a new sampler, first-connect triggers bootstrap replace. If the user doesn't open the app for weeks, old sampler keeps running fine — samples still decode. Forced upgrades are never needed for metrics alone; only if the v bumps.

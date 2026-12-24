# towertail-sampler

`towertail-sampler` is a small Go binary that collects host metrics (CPU, memory, swap, disks, network, processes, ports, and health signals). It writes one JSON sample per run, or one NDJSON line per tick.

The [Towertail](https://github.com/towertail/towertail) desktop apps upload this binary to `~/.towertail/` on each monitored host and run it over SSH. The binary has no runtime dependencies.

Supported targets (7 triples): `linux-amd64`, `linux-arm64`, `linux-armv7`, `darwin-amd64`, `darwin-arm64`, `windows-amd64`, `windows-arm64`.

## Install

1. Download the binary for your platform and `checksums.txt` from [GitHub Releases](https://github.com/towertail/sampler/releases).
2. Check the download:

   ```bash
   shasum -a 256 -c checksums.txt --ignore-missing
   ```

3. Make the binary executable and run it:

   ```bash
   chmod +x towertail-sampler
   ./towertail-sampler --version
   ```

## CLI modes

| Mode | Command | Result |
|---|---|---|
| once | `towertail-sampler once` or `--once` | Write one JSON sample and exit. This is the default. |
| stream | `towertail-sampler stream --interval 1s` or `--interval 1s` | Write one NDJSON line per tick until stdin closes. |
| self-check | `towertail-sampler self-check` or `--self-check` | Collect one sample, discard it, and print `ok`. |
| version | `towertail-sampler version`, `--version` or `-V` | Print `towertail-sampler <version>+<sha>`. |
| agents | `towertail-sampler agents --pid <pid> --start <start_ts>` | Write the chain, the process tree and the AI agent of one process as one JSON line. It needs no flag to turn on. |
| kill | `towertail-sampler kill --pid <pid> --start <start_ts> --tree` | Stop a process and, with `--tree`, its children, deepest first. Write the result as one JSON line. |
| push (experimental) | `towertail-sampler push --endpoint <url> --token <token>` | Send samples over HTTPS to a Towertail server. |
| start (experimental) | `towertail-sampler start --endpoint <url> --token-file -` | Run push mode in the background and set a reboot entry. Use `stop` and `status` to manage it. |
| cleanup | `towertail-sampler cleanup set --allow ~/Library/Caches --enable`, then `cleanup trust` | Set up signed cleanup and stops from the web. `set` changes `~/.towertail/cleanup.yaml` (mode 0600). `--enable` turns cleanup on and `--stop` turns stops on. `trust` pins an approver passkey after you compare its fingerprint. `pair` does the same in steps, for an app. `untrust` removes a key. `status` shows the policy, the keys, the never list and the log. |

Use `--no-disk`, `--no-net`, `--no-proc`, `--no-ports`, `--no-health` and `--no-docker` to skip a collector. Use `--no-proc-cwd` to keep the working folders of processes on the host. Use `--no-agents` to skip the AI session attribution. Run `towertail-sampler --help` for all flags.

The `once`, `stream` and `self-check` modes do not make network calls.

The server cannot stop a process. A stop from the web needs `stop_enabled: true` in `cleanup.yaml` and an order that a pinned passkey signed. A host accepts 5 stops in one hour. Disk scans from the server need an opt-in flag. Agent detail (`agent_detail`) needs no flag: turn it off with `--no-agents`. `--allow-disk-scan` lets the server start a disk scan, and the sampler then sends the scan result to the server. `start` takes the same flags. On a host that is set up, `start --allow-disk-scan` (or `=false`) with no `--endpoint` changes the saved value and restarts the sampler.

Signed cleanup (`disk_cleanup`) and signed stops (`signed_stop`) need `~/.towertail/cleanup.yaml` when the sampler starts. The sampler deletes only the items of an order that a pinned passkey signed, only in the allow roots of the file, never in the built-in never list, and never as root. Each order and each stop goes to `~/.towertail/cleanup.log`. See `docs/wire-format.md` §3.5 and §3.8.

Push mode and the `start` command are experimental. Their flags and the server protocol can change in a minor release. Do not use them in production.

## Build from source

Go 1.24 or later is necessary.

```bash
scripts/build.sh                 # all 7 triples
go build ./cmd/sampler           # host platform only
go test ./...
```

## Release

GoReleaser ([`.goreleaser.yaml`](.goreleaser.yaml)) and [`.github/workflows/release.yml`](.github/workflows/release.yml) make the release.

1. Make sure that CI on `main` passes.
2. Tag the commit on `main` and push the tag:

   ```bash
   git tag v1.2.3
   git push origin v1.2.3
   ```

The workflow publishes a GitHub Release with these assets:

- 7 binaries, `towertail-sampler-<triple>` (`.exe` on Windows). The darwin binaries are signed with a Developer ID and notarized.
- `checksums.txt` (SHA-256 of the binaries).
- `manifest.json` (`version`, `sha` and the SHA-256 of each binary, after signing).
- `sample-v1.json` (the wire contract fixture).
- `agent-detail-v1.json` (the fixture of the `agents` subcommand).
- `scan-linux.ndjson`, `scan-darwin.ndjson`, `scan-windows.ndjson`, `scan-incremental.ndjson`, `scan-incremental-fallback.ndjson` (the scan contract fixtures).

A tag with a suffix (for example `v1.2.3-rc.1`) makes a pre-release.

The workflow uses the `release` environment. It needs these secrets:

| Secret | Value |
|---|---|
| `MACOS_SIGN_P12` | Base64 of the Developer ID Application `.p12`. It must hold the private key, the certificate, the Developer ID G2 CA and the Apple Root CA. |
| `MACOS_SIGN_PASSWORD` | Password of the `.p12` |
| `MACOS_NOTARY_KEY` | Base64 of the App Store Connect API key (`.p8`) |
| `MACOS_NOTARY_KEY_ID` | Key ID of the API key |
| `MACOS_NOTARY_ISSUER_ID` | Issuer ID of the API key |

Without `MACOS_SIGN_P12`, the darwin binaries are not signed. The workflow then accepts only a pre-release tag.

quill signs the binaries. It puts the certificate chain of the `.p12` into the signature. If the `.p12` has no full chain, macOS kills the signed binary at start. To add the chain, use `quill p12 attach-chain`, or `openssl pkcs12 -export -legacy` with `-certfile` (the two CA certificates).

The `verify-macos` job runs the darwin binaries of the draft on macOS. It checks the signature, the notarization and `--version`. The `publish` job then publishes the release.

To test the release locally (no signing, no upload):

```bash
goreleaser release --snapshot --clean
scripts/manifest.sh dist
```

## Wire format

The JSON schema, the flags, and the bootstrap handshake are in [`docs/wire-format.md`](docs/wire-format.md). The Go types are in [`pkg/schema`](pkg/schema).

Contract rule: [`testdata/sample-v1.json`](testdata/sample-v1.json) is the wire contract. A change to `pkg/schema` also updates the fixture. A breaking change bumps `SchemaVersion` and adds `testdata/sample-v<N>.json`.

The `testdata/agent-detail-v1.json` fixture is the contract of the `agents` subcommand and of the `agent_detail` result.

The `testdata/scan-<os>.ndjson` fixtures are the contract of the `scan` subcommand. Make them again with `go test ./internal/scan -run TestGoldenFixtures -update`. The `testdata/scan-incremental*.ndjson` fixtures show the `mode` and `incremental` keys. They are written by hand.

## License

Apache-2.0. See [LICENSE](LICENSE).

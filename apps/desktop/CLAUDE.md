# Kubetail Desktop

A Kubernetes desktop app in three parts: the React webview (`src/`), the Tauri/Rust host (`src-tauri/`, a Cargo workspace of its own) and Local-Server (`local-server/`, a module outside the root `go.work`: run its Go commands there). Each has a guide; this file holds what crosses them. A path below that starts with `local-server/` is from the repo's root.

- **`lint/`** — Kubetail's own oxlint rules, which `.oxlintrc.json` loads. See `src/CLAUDE.md`, *Lint / build*.
- **`design/`** — how the Figma design maps to `src/`. See `design/CLAUDE.md`.
- **`src-icons/`** — the icon masters. `make generate-desktop-icons` generates `src-tauri/icons/`, `public/favicon.ico` and `src/assets/icons/`; edit only the masters. `app-macos.svg` sits on Apple's grid (an 824px square on 1024). `mark-*.svg` are the heptagon that `AppMark` and the Windows and Linux tray draw; the OS icons are a rounded square. `tray-macos.svg` is full-size: tray-icon fits it to 18pt.
- **`licenses/`** — what the Linux packages carry. See `src-tauri/linux/CLAUDE.md`.
- **`scripts/build-server.go`** — `tauri dev`/`tauri build` call it with `go run` from `apps/desktop/`, never `make` or `sh`, because on Windows Tauri runs them through `cmd.exe`.

The desktop's make targets are `<verb>-desktop` and `<verb>-desktop-<what>` in the root `Makefile`; `make help` lists them. A switch that changes a dev run gets a row in [`docs/development-switches.md`](docs/development-switches.md). `pnpm tauri:dev` gives each worktree its own dev profile (→ [ADR](docs/adr/2026-12-02-each-worktree-runs-its-dev-build-under-its-own-profile.md)); `make clean-desktop-data` deletes one, and `make uninstall-desktop` an installed release and all it keeps; each refuses while its server holds its lock.

CI checks the desktop in `ci-desktop.yml` and `coverage-desktop.yml`, and Local-Server in `ci-local-server.yml` and `coverage-local-server.yml`, both on the `desktop` set of `.github/ci-config/runners.json`, and releases it with `release-desktop.yml`. `check-builds-desktop.yml` checks its Linux packages, MacPorts port, WinGet manifests and Chocolatey package daily.

The desktop's ADRs are their own sequence, in [`docs/adr/`](docs/adr/README.md).

## Host↔Local-Server transport

Host and Local-Server share one Unix socket / named pipe, served by Local-Server's `net/http` as HTTP/1.1 plus h2c (prior knowledge only), with no TLS. **GraphQL** (webview↔Local-Server) rides HTTP/1.1 (POST + SSE); **gRPC** (host↔Local-Server control: auth state, login/logout, resync poke, the notifications' unread state and OS feed) rides HTTP/2. The cluster surface is GraphQL-only. → [ADR: single-socket h2c from the standard library](docs/adr/2026-10-26-single-socket-h2c-from-the-standard-library.md).

## Read contracts

**A query or a subscription is a read, and takes its contract from [`docs/read-contracts/`](docs/read-contracts/README.md)**, which states each contract and what its consumer may assume. Its name on each surface is in the guide beside it: `go.md`, `graphql.md`, `webview.md`. → [ADR: name every read](docs/adr/2026-11-25-name-every-data-access-for-its-family-kind-and-operation.md), [ADR: write the read contracts once](docs/adr/2026-11-26-write-the-read-contracts-once-and-each-surfaces-rules-beside-them.md).

- **The webview joins client-side**: caches onto clusters by `clusterID`, kinds onto caches by `owner.id`, health values by `cacheID`.
- **A cluster's id is the `ClusterID` scalar, a beehive object's (a cache, a per-kind record) is `ObjectID`, and each `app.db` record's is a scalar of its own (`ChatID`, `MemoryID`…); the webview never builds or parses any of them.**
- Until the launch has read the keyring, a connection's phase or a provider's source is `Restoring`, and `authStateWatch` carries `restoring`. → [ADR](docs/adr/2026-11-20-a-launch-restores-keyring-credentials-in-the-background.md).

A reachable cluster whose credentials can read `kube-system` gets a cache, which mirrors each served kind (`local-server/internal/services/cluster/CLAUDE.md`).

**Local-Server never filters what it streams.** A record awaiting deletion arrives as an ordinary `Modified` carrying `deletionRequestedAt`; `Deleted` means its row is gone. `clusterDelete` returns once the row is marked. **Only the `Deleted` is promised**: a fast teardown folds the mark into it, so never gate a removal on having seen the mark.

## Security and persisted data

**Security is recorded in two places.** [`docs/security-model.md`](docs/security-model.md) is the threat model and map; [`docs/security-model/`](docs/security-model) states per subject what is protected and which tests pin it. [`docs/security/`](docs/security) holds dated review records, append-only but for a renamed path or name. Gaps are in [`docs/TODO.md`](docs/TODO.md#security); an accepted risk becomes an ADR plus a **By decision** row in the model. A change to a boundary or a new protection moves its row in the same change; `make lint-desktop` fails on a row citing a test or file that is gone. → [ADR](docs/adr/2026-11-25-the-security-model-is-a-file-per-subject-checked-against-the-code.md).

**Persisted data has a register.** [`docs/persisted-data.md`](docs/persisted-data.md) lists every format kept across a restart; a change to a persisted format updates its row in the same commit. A schema change is the next numbered migration, and a shipped migration is never edited or removed. There is no app-level data migration, so the layout under the data and cache roots only grows. **Local-Server (`server`) and host (`desktop`) each write only their own subfolder of a root, but in the flat `<logs>` and `<runtime>`** (→ [ADR](docs/adr/2026-12-14-each-component-keeps-its-files-in-a-subfolder-of-the-shared-roots.md)). → [ADR: each persisted format carries its own version stamp](docs/adr/2026-10-29-each-persisted-format-carries-its-own-version-stamp.md), [ADR: a shipped schema changes only by a new migration](docs/adr/2026-11-08-a-shipped-schema-changes-only-by-a-new-migration.md).

Each area's guide lists what an ordinary change there can break. Three invariants hold everywhere:

- **Anything running in the webview holds the full cluster surface, and the shell behind it.** `graphql_query` forwards operations unexamined, so executing code can call every mutation, `approvalDecide` included. The CSP in `src-tauri/tauri.conf.json` is the containment.
- **The approval request is the user's eye, and the eye is the whole gate.** Approve is a click on the drawn request and nothing else. Adding an approval path, a grant path, or a way for the model to make a grant is a security change, recorded under `docs/security/`.
- **Cluster data, model output and command output are attacker-controlled text.** No HTML sink, control sequences stripped, every untrusted string drawn through `VisibleText`; Local-Server redacts Secret data at write time and never logs request data.

## Tests

What the desktop adds to the root *Testing conventions*. → [ADR: test conventions](docs/adr/2026-10-17-tests-split-by-platform-take-seams-as-parameters-and-never-sleep.md)

- **How a test waits.** TypeScript: `vi.useFakeTimers()` with `advanceTimersByTimeAsync`, `await waitFor(...)`, or a `flush()`/`act` helper. Go: a channel, through `testutil.Probe`/`Signal`, `testutil.Recv`/`Wait`, or `require.Eventually`. Rust: `#[tokio::test(start_paused = true)]` (`connect_retries_until_endpoint_appears` in `src-tauri/src/services/server/ipc.rs`).
- **A negative assertion's window is a multiple of the (shrunk) cadence**, and its baseline is sampled off the same channel, never by polling a counter.
- **In Go, split a partly platform-specific test rather than skip it** (`atomicjson`'s `TestSaveCreatesMissingDirs` / `TestSaveIsOwnerOnly`). Unix paths (`/tmp`) and rename-over-open-file belong to the Unix half. Wait out a stray goroutine through the unit's test seam (`write`'s `TestWriteSetsTheStamp`).
- **`agent/chat`, `app`, `run/sandbox`, `tools/bash`, `services/cluster` and its `kubesync`, `kubestore` and `kubeconn` call `t.Parallel()` in every test**; one that must touch process state (`t.Setenv`, `syscall.Umask`, the default logger, descriptors 0 to 2) or swap a package variable stays serial and says why.
- **A Rust file with no line a test can reach is left out of coverage**, in the root `scripts/cover-changed.sh`'s `ignored` and in Codecov's `ignore` with its reason; a file with one reachable line marks the rest.

## Checks

While working, from the repo root, on what the change reaches:

```sh
make vet-desktop test-desktop   # this platform alone
```

Before you push, from the repo root:

```sh
make generate-desktop   # after a change to Local-Server's proto/ or GraphQL schema
make lint-desktop vet-desktop test-desktop
make cover-desktop      # FULL=1 runs both suites; the host's coverage needs cargo-llvm-cov
```

Local-Server has checks of its own (`local-server/CLAUDE.md`, *Checks*).

To iterate on one component, run its part: `<verb>-desktop-host` or `-webview` for `lint`, `vet` and `test`, `lint-desktop-scripts` for the desktop's Go scripts, and `lint-desktop-shared` for the checks that span them. Each part scopes to the change as the whole target does, and `FULL=1` runs it whole, to reproduce a CI failure. The host's `vet` and `test` build Local-Server first: `tauri-build` fails without the bundled binary.

Run `vet-desktop` or `test-desktop` with `FULL=1` only to reproduce a CI failure: warm, the full `test-desktop` takes minutes, and cold, far longer. → [ADR: scope the bare vet, test and cover targets, and run the full check with FULL=1](../../docs/adr/2026-11-28-scope-the-bare-vet-test-and-cover-targets-and-run-the-full-check-with-full-1.md)

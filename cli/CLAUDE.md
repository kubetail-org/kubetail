# cli — the `kubetail` command

A Go CLI built with [Cobra](https://github.com/spf13/cobra): `logs`, `serve`, `app`, `cluster` (Kubetail's Helm release, through the Helm library in `libs/go-common/helm`) and `config init`. It also installs as a kubectl plugin, where it calls itself `kubectl kubetail` (`getCommandDisplayName`).

**The binary embeds the UI through the Dashboard module.** `make` from the repo root builds the UI, copies it in and builds `bin/kubetail`. A plain `go build` or `go test` here works without a built UI; `serve` then answers 404 for every page. A change in `libs/go-common`, `dashboard/pkg/app` or `dashboard/pkg/config` changes this binary.

## Checks

The root guide's *Go modules › Checks* holds the commands every Go module shares. Keep this section in step with the one in `README.md`.

While working:

```sh
make vet-cli test-cli   # from the repo root: what the change reaches, with dashboard/
go generate ./...       # after editing config/default/cli.*: copies them to assets/; commit both
```

Before you push:

```sh
make lint-cli vet-cli test-cli cover-cli   # from the repo root, with dashboard/
```

CI also runs `make staticcheck-cli`.

## Commands

- **Each command is a package-level `var xCmd = &cobra.Command{…}` in a file of its own under `cmd/`**, wired in that file's `init()` with `AddCommand` on its parent. Keep its `Run` body thin: parse flags into a config struct, then call a function that takes the struct.
- **A command's logic is a function tests can call**: `loadLogsCmdConfig(cmd)`, `selectBackend(flag, tryKubetail)`, `loadServerConfig(cmd)`. Tests never execute `rootCmd`; they build a bare `&cobra.Command{}`, add the flags with `addLogsCmdFlags(cmd)` or `addServerCmdFlags(cmd)`, set them and call the function.
- **`headFlag` and `tailFlag` are package variables** shared by every command built with `addLogsCmdFlags`, so a value set in one subtest is still set in the next, and no test resets them. Don't add another flag that way.
- **Flag names are kebab-case.** `applyFlagNormalization` accepts `_` for `-` in any flag and `--context` for `--kube-context`. `-h` is `--head`; `--help` has no shorthand.
- **`Execute` starts the update check once cobra has resolved the command** (`cmd/update_check.go`). A subcommand's `PersistentPreRun` would replace the root's and skip it.
- **`app`'s install commands are `apps/desktop/README.md`'s**: change both.
- **A fatal error exits the process**: `cli.ExitOnError(err)` in `logs` and `cluster`, `zlog.Fatal()` in `serve` and `config init`. Neither returns, so code behind one cannot be tested: decide in a function that returns an error and exit in `Run`.

## Config

- **Files go in `kubetail-cli` in the platform's directories** (`config.Default*Dir`); the desktop owns `kubetail`. → [ADR](../docs/adr/2026-12-13-keep-the-clis-files-in-the-platforms-directories.md)
- **Precedence is flag, then file, then `DefaultCLIConfig()`.** The file is `--config`, else `config.yaml` in the config directory, else `~/.kubetail/config.yaml`. No environment variable is read by name; the file's text goes through `os.ExpandEnv`, so a literal `$` in a value is consumed.
- **`config/default/cli.{yaml,toml,json}` are the source and `assets/config.*` are copies**, which `config init` writes out. After editing one, run `go generate ./...` here and commit both. Nothing checks they match.
- **`general.update-check: false` turns the update check off**; so does a config that does not load, or a stderr that is no terminal.
- **`cluster` commands read `--kubeconfig` from the flag alone**, not the config file.

## logs

- **`--backend auto|kubetail|kubernetes`** picks the reader in `selectBackend`. `kubetail` is `internal/clusterapi`: GraphQL through the kube-apiserver, a POST to fetch and a `graphql-transport-ws` WebSocket to follow. `kubernetes` is `logs.NewStream` from `libs/go-common`. In `auto` a 404 from the probe means the Cluster API is not installed and falls back with a warning; any other error is fatal.
- **The Cluster API client uses client-go's transports** (`rest.TransportFor` and its WebSocket round-tripper), so the kubeconfig's credentials and TLS apply. A plain `http.Client` or dialer would drop them.
- **`--grep` runs on the server with the Cluster API and in the client without it**, with a warning.
- **Records go to `cmd.OutOrStdout()`; warnings and paging cursors go to stderr.** `cli.ExitOnError` prints its error to stdout.
- **Which records**: `--head`, else `--tail`, else `--all`, else head when `--since` is set, else tail. The three are mutually exclusive.

## serve

`loadServerConfig` starts from the Dashboard's `DefaultConfig()` and sets the environment (`desktop`, or `cluster` with `--in-cluster`), the address, the kubeconfig and the local storage directory. If the port is taken it listens on a free one. `--test` loads the config, prints `ok` and exits without starting a server; CI's Alpine build uses it as a smoke test.

## Updates

- **`internal/updatecheck.InstallChannel` names the package manager that owns the install, or `direct`**: the id in the marker `<prefix>/lib/kubetail/install-channel` for `<prefix>/bin/kubetail` (empty: `unknown`), else a path rule in `install_channel_{unix,windows}.go`. A failed lookup or a bad marker is an error, never `direct`. A new channel installs the marker or adds a rule. `kubetail version` prints it; scripts parse `--version`: keep it. → [ADR](../docs/adr/2026-12-13-know-a-managed-install-by-a-marker-or-its-path.md)
- **`internal/updatecheck.Verify` reads the DSSE envelope's payload only once both keys of one listed pair have signed it**: ML-DSA-87 and ECDSA P-384. It then requires the CLI's payload type, the `stable` channel and a final version. It reads an envelope as the desktop's `manifest::verify` does: change both together.
- **The pairs are `pairs` in the embedded `internal/updatecheck/update-keys.json`**; [`update-keys.md`](../apps/desktop/docs/update-keys.md) says how to make and change them. A placeholder, an empty key, verifies nothing, and `release-cli.yml` refuses it (`scripts/check-update-keys.sh`). → [ADR](../docs/adr/2026-12-12-give-the-cli-update-key-pairs-of-its-own.md)
- **`updatecheck.Check`'s cache file holds the last verified envelope, its ETag and its time, and its state file the tried and announced times, never a decision**: binaries of other versions and keys share it, so each reader runs `Verify` with its own pairs. → [ADR](../docs/adr/2026-12-13-check-a-signed-manifest-in-the-background-and-only-notify.md)
- **`publish-cli-updates.yml` signs and uploads the envelope**, dispatched on `main` for each final; its `verify` job runs `cmd/verify-update-envelope`. `check-channels-cli.yml`'s `updates-envelope` checks the live one daily (`cmd/check-update-envelope`) with `updatecheck.Fetch`, the fetch every install makes.
- **`internal/updatecheck/testdata` is written by the desktop's `src/updater/testdata/make-fixtures.sh`**; rerun it, never edit one. The manifest's schema is the desktop's `schemas/cli-update.v1.schema.json`.

## Tests

- **Seams are fields and interfaces.** `internal/clusterapi` has `newClientForTest` and `newStreamForTest`, and `Stream` talks to an unexported `clientIface` a test fakes. `updatecheck.Check`'s clock, endpoint, cache writer and waits are fields.
- **A test that loads config or uses a platform directory calls `setHome(t, t.TempDir())`**.

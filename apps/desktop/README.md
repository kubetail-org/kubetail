# Kubetail Desktop

_A desktop app for monitoring and troubleshooting Kubernetes clusters with the help of AI agents._

<a href="https://www.loom.com/share/41ea1133c96b4dcebc10600ec75d8277">
  <img width="350" alt="video-thumbnail" src="https://github.com/user-attachments/assets/6d7f056f-fe8f-40d7-98f4-c345eb77d0aa" />
</a>

Kubetail Desktop is a command center for monitoring, troubleshooting and auditing your clusters. AI agents in several tabs manage clusters, read logs and debug issues in a sandbox that redacts secrets and withholds credentials from the models. It works with every popular AI provider, local models included, and you decide what the agents may do on your cluster.

> [!IMPORTANT]
> Kubetail Desktop is under development, and this is a developer-only preview.

Its releases are tagged `desktop/v<semver>`; the [CHANGELOG](../../CHANGELOG.md#desktop) links them.

## Install

Each [release](https://github.com/kubetail-org/kubetail/releases) attaches the app for macOS, Windows and Linux. A package manager also installs it and keeps it up to date. `kubetail app` in the CLI starts the app, or lists those that suit the machine and runs the one chosen:

```sh
# macOS (MacPorts), built from source, updated by port rather than in the app
sudo port install kubetail-desktop

# Ubuntu 24.04 or newer (apt)
sudo add-apt-repository ppa:kubetail/kubetail
sudo apt update && sudo apt install kubetail-desktop

# Arch Linux (AUR)
yay -S kubetail-desktop-bin   # or kubetail-desktop, built from source

# Gentoo (GURU)
ACCEPT_KEYWORDS="~$(portageq envvar ARCH)" emerge dev-util/kubetail-desktop-bin   # or dev-util/kubetail-desktop, built from source

# Windows (WinGet), the release's MSI, which also updates in the app
winget install Kubetail.KubetailDesktop

# Windows (Chocolatey), which installs the release's MSI; the app updates itself
choco install kubetail-desktop
```

A package that updates the app itself installs a one-line file at `<prefix>/lib/kubetail-desktop/install-channel`, beside `<prefix>/bin/kubetail-desktop`, holding its id: a service and what it serves there, as `ppa:kubetail/kubetail`. The app then makes no update check. Linux alone reads it.

## Requirements

- [Rust](https://rustup.rs/), through rustup: `src-tauri/rust-toolchain.toml` pins the version
- [Go](https://go.dev/dl/) 1.27
- [Node](https://nodejs.org/en/download) 26
- [pnpm](https://pnpm.io/installation) 12.17.0
- [protoc](https://github.com/protocolbuffers/protobuf/releases) 33.1, for `make generate-desktop`
- [cargo-llvm-cov](https://github.com/taiki-e/cargo-llvm-cov), for `make cover-desktop` when the host changed

On Linux:

```console
sudo apt-get install -y build-essential libwebkit2gtk-4.1-dev \
  libayatana-appindicator3-dev librsvg2-dev
```

For the agent's command sandbox and its tests:

```console
sudo apt-get install -y bubblewrap passt
```

## Run

In `apps/desktop/`:

```console
pnpm install
pnpm tauri:dev
```

`pnpm tauri:dev` runs `tauri dev` under this worktree's own dev profile, so the dev builds of
several worktrees and an installed release run side by side. Each profile has its own folders,
keychain entry and dev server port. A bare `pnpm tauri dev` uses the plain `dev` profile, which
every such build shares.

`make clean-desktop-data`, from the repo root, wipes this worktree's dev profile, and `ALL=1` every
dev profile. Quit the dev apps first: it does not check for one that is running.
`make uninstall-desktop` removes an installed release and everything it keeps, keyring entries
included, for testing a first run, an install or an upgrade. It lists what it deletes and asks
first; `YES=1` skips the question.

## Checks

While working, from the repo root, on what the change reaches:

```sh
make vet-desktop test-desktop   # this platform alone; a host-only change runs no Go test
```

Before you push, from the repo root:

```sh
make generate-desktop   # after a change to proto/ or the GraphQL schema
make lint-desktop vet-desktop test-desktop
make cover-desktop      # FULL=1 runs every suite; the host's coverage needs cargo-llvm-cov
```

CI also runs `staticcheck-desktop-sidecar`.

To iterate on one component, run its part: `<verb>-desktop-sidecar`, `-host` or `-webview` for `lint`, `vet` and `test`, and `lint-desktop-shared` for the checks that span them. Each part scopes to the change as the whole target does, and `FULL=1` runs it whole, to reproduce a CI failure. The host's `vet` and `test` build the sidecar first: `tauri-build` fails without the bundled binary.

Run `vet-desktop` or `test-desktop` with `FULL=1` only to reproduce a CI failure: warm, the full `test-desktop` takes minutes, and cold, far longer. → [ADR: scope the bare vet, test and cover targets, and run the full check with FULL=1](../../docs/adr/2026-11-28-scope-the-bare-vet-test-and-cover-targets-and-run-the-full-check-with-full-1.md)

## Read next

- [`CLAUDE.md`](CLAUDE.md), and the guide in each area: conventions
- [`docs/adr/`](docs/adr/README.md): design decisions
- [`docs/security-model.md`](docs/security-model.md)

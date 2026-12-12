# Step 1b: Install channel

How the CLI knows whether a package manager owns its install. Step 2b makes no check on an install that one does.

Needs: step 0, landed on `wip/cli-updates`, so `cli/internal/updatecheck` starts empty.

## Design

`updatecheck.InstallChannel()` returns the channel that owns the install, or `direct`. It resolves the program's own path through its symlinks, then:

1. **A marker.** `<prefix>/lib/kubetail/install-channel` for `<prefix>/bin/kubetail`: one line, newline-terminated, mode 0644, holding the channel's id. Its first line is the channel.
2. **A path rule.** The program sits under a directory a package manager owns.
3. **Otherwise `direct`.**

A lookup that fails has not shown the install direct, so it is reported as an error and step 2b makes no check.

The marker is the desktop's ([ADR](../../../apps/desktop/docs/adr/2026-12-11-an-install-a-package-manager-owns-makes-no-update-check.md)), in a file of the CLI's own. The two are separate packages, installed and removed apart and often from different channels, so they share no file.

There is no link-time stamp. The AUR's `kubetail-bin` installs the release's own binary to `/usr/bin`, where neither a stamp nor a path rule reaches it and a marker does. A marker also covers every channel that builds from source.

| Channel | How it is known | Id |
|---|---|---|
| Launchpad PPA | marker | `ppa:kubetail/kubetail` |
| COPR | marker | `copr:kubetail/kubetail` |
| OBS | marker | `obs:home:kubetail` |
| AUR (`kubetail-cli`, `kubetail-bin`) | marker | `aur:<package>` |
| GURU | marker | `guru:<category>/<package>` |
| Alpine | marker | `alpine:kubetail` |
| MacPorts | marker | `macports:kubetail` |
| The CLI's Docker image | marker | `docker` |
| Homebrew | a `Cellar` directory in the path | `homebrew` |
| Nix | under `/nix/store/` | `nix` |
| Snap | under `/snap/` | `snap` |
| krew | under `$KREW_ROOT`, default `~/.krew` | `krew` |
| asdf | under `$ASDF_DATA_DIR`, default `~/.asdf` | `asdf` |
| WinGet | under a `WinGet\Packages` directory | `winget` |
| Chocolatey | under `%ChocolateyInstall%`, default `C:\ProgramData\chocolatey` | `chocolatey` |
| Scoop | under `%SCOOP%`, default `~\scoop`, or `%SCOOP_GLOBAL%`, default `%ProgramData%\scoop` | `scoop` |

`scripts/install.sh` and a binary downloaded by hand are direct.

### What checks it, and when

`check-channels-cli.yml` installs what each channel has published, so it cannot run this branch's binary. The step is gated before release by what builds from the branch:

- **Unit tests** hold each path rule to the layout its manager documents, on the OS it runs on.
- **`check-builds-cli.yml`** builds and installs each channel's package from the branch, and asserts what the installed `kubetail version` names. What else it asserts depends on how the channel is known:
  - **A marker channel** (COPR, OBS, GURU, Launchpad, AUR, Alpine, MacPorts, Docker): the package installs the marker, with the channel's id.
  - **A path channel it installs** (Snap, Nix): the package installs no marker, and the path names the channel. These installs are read-only, so the assertion runs on the package as built.
  - **A path channel it installs from a candidate binary** (krew, WinGet, Chocolatey): the install has no marker, and the channel is asserted through what the manager puts on the path: `kubectl kubetail version`, WinGet's link and Chocolatey's shim.
- **The AUR's `kubetail-bin`**, which the workflow does not build today: a job packages it from the workflow's candidate binary, installs it and asserts the marker and the channel.
- **A candidate binary placed in a writable layout**, for the managers `check-builds-cli.yml` does not install: a job installs the published package with Homebrew, asdf and Scoop (per-user and global), replaces its binary with the branch's build, and asserts the channel. Correct the table from what it finds.

The live assertion comes after release, one channel at a time. `check-channels-cli.yml` names the first version that has the `version` command; it is unset until that final exists, and a maintainer sets it then. A job whose channel installed that version or a later one must name its channel, and fails if the command is missing. A job whose channel installed an older one keeps its `--version` check and says the assertion was skipped; while the first version is unset, every job does. A channel maintained elsewhere may lag for a while.

Each job asserts on the executable the channel installed, run as a user runs it. The asdf jobs read the plugin's latest version without running the binary today, so they gain a step that does. A job that reads only a channel's metadata, such as `nix-version`, asserts nothing here.

`kubetail version` prints the version and the install channel, one per line, as `kubectl version` and `helm version` are commands. `kubetail --version` is unchanged, since the channel checks and users' scripts parse it.

## Tasks

1. `InstallChannel()`, taking the program's path and the environment as parameters so each rule is a table-driven test.
2. `kubetail version`.
3. The marker in each template under `.github/ci-config/` and in `cli/Dockerfile`.
4. The `check-builds-cli.yml` assertions, split by how each channel is known, and the `kubetail-bin` job. The release's own files carry no marker.
5. The candidate-binary job for Homebrew, asdf and Scoop.
6. Each `check-channels-cli.yml` job that installs the CLI asserts what `kubetail version` names, from the first version on.

Tasks 3 to 6 may be a second PR if the first grows large.

## Acceptance

- An install with a marker reports the marker's first line.
- An install under each path rule's directory reports that channel, on the OS the manager runs on.
- An install with neither reports `direct`.
- A program path that cannot be resolved, or a marker that cannot be read, is an error and never `direct`.
- `kubetail --version` prints what it printed before.
- A per-user and a global Scoop install both report `scoop`.
- A marker channel's package built from the branch without the marker fails `check-builds-cli.yml`, and one with it names its channel. `kubetail-bin` is among them.
- A path channel's package passes without a marker, and fails with one.
- The Snap and the Nix package built from the branch name `snap` and `nix` as installed, with no file changed after the install.
- The krew, WinGet and Chocolatey candidate installs name their channel through `kubectl kubetail`, the WinGet link and the Chocolatey shim.
- The branch's binary, placed where Homebrew, asdf and Scoop install it, names that channel; placed where `scripts/install.sh` puts it, it names `direct`.
- A live job at or past the first version fails when `kubetail version` is missing or names another channel; one before it is skipped by name.
- A `check-channels-cli.yml` job whose installed binary has no `version` command passes on its `--version` check and reports the assertion skipped.

## When it lands

- **`cli/CLAUDE.md`**: the marker, the path rules, and that a new channel adds one or the other.
- **`.github/CLAUDE.md`**: a CLI channel's package installs the marker, and its checks assert the channel.
- **ADR** in `docs/adr/`: an install a package manager owns is known to the CLI by a marker or by its path.
- Delete this spec and its row in the README.

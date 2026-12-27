# Supply chain, release and updates

[← Security model](../security-model.md)

What our jobs run, what a build installs and what a release signs are each pinned, audited or kept apart. Every action is pinned to a commit, dependencies are audited and arrive after a cooldown, and a person merges every update. The Linux packages' and the Windows MSI's binaries are built with the exploit mitigations their toolchains give, and the Windows ones import only the API sets and DLLs on a list of Windows' own. A release's secrets stay in our own steps and, where they can, off any runner that installs dependencies. These rows defend against someone who can move a tag, publish a hostile package version, poison a cache or steer the text an agent reads. Several are held by review alone, some risks are accepted by decision, and a release is not yet gated on the checks for its own commit. The in-app updater is built and waits on its end-to-end check and its keys.

## Protections

| ID | Protection | Status | Residual |
| --- | --- | --- | --- |
| SUPPLY-1 | Every action in `.github/`, first-party ones included, is pinned to a full commit SHA, so no one who can move a tag or branch changes what our jobs run. | **Enforced** | A `docker://` step's image is not checked. |
| SUPPLY-2 | Workflows and composite actions are audited on every pull request: no expression expanded into a `run:` block, no checkout leaving its token on disk, no workflow-wide write permission, no dangerous trigger. | **Enforced** | `release-desktop.yml`'s workflow-wide `contents: write` is ignored until R-08 lands. |
| SUPPLY-3 | Go, Rust and npm advisories are audited over the whole tree daily and on every push to `main`. | **Enforced** | Releases do not depend on these jobs (R-08). |
| SUPPLY-4 | A failed advisory audit on `main` opens an issue labelled `security`. | **Enforced** | — |
| SUPPLY-5 | A pull request that changes a Go or Rust dependency fails on a moderate-or-higher advisory it brings in, and only on those. | **Enforced** | A Go call newly reaching a vulnerable function, and a RustSec-only advisory, wait for `audit.yml`'s full audits. |
| SUPPLY-6 | A pull request that changes an npm dependency fails on a moderate-or-higher advisory it brings in, and only on those. | **Enforced** | — |
| SUPPLY-7 | Go, Rust, npm and Actions dependencies are proposed weekly, a week after release. | **Enforced** by Dependabot | — |
| SUPPLY-8 | Security fixes are proposed as soon as an alert opens. | **Enforced** by Dependabot | — |
| SUPPLY-9 | An npm package installs only once it is a week old. | **Enforced** by pnpm on every install | — |
| SUPPLY-10 | An npm package never installs from a git URL or tarball deep in the tree. | **Enforced** by pnpm on every install | — |
| SUPPLY-11 | An npm package never installs with weaker publish trust than an earlier version of it. | **Enforced** by pnpm on every install | — |
| SUPPLY-12 | Every dependency update merges by a maintainer's review. None merges automatically. | **By decision** | CI's jobs are not required checks, so nothing short of a review stops a red update. |
| SUPPLY-13 | Toolchains are bumped by hand. | **By decision** | — |
| SUPPLY-14 | Tauri's minor and major versions are bumped by hand. | **By decision** | — |
| SUPPLY-15 | Coverage reports leave for Codecov as file paths and line hit counts, never source or a secret. | **By decision** | — |
| SUPPLY-16 | No Codecov token is stored. | **By decision** | — |
| SUPPLY-17 | The release keys, the GPG signing key and the token that creates the release are used by `openssl`, `gpg` and `gh` in our own steps, never handed to a third-party action, and no third-party action runs in the job before the keys are used. | **Held by review** | — |
| SUPPLY-19 | A release job restores no GitHub Actions cache, so nothing a `main` run of a `ci-*.yml`, a `coverage-*.yml` or `audit.yml` saves reaches a release build. | **Held by review** | zizmor's `cache-poisoning` audit does not see inside the composite action. |
| SUPPLY-20 | The SignPath token never shares a runner with installed dependencies. | **Held by review** | — |
| SUPPLY-21 | The update pairs' private keys never share a runner with installed dependencies or the AWS role, and sign only at publication, with `main`'s code. | **Held by review** | Who can use the keys is who can run a job in `desktop-update-signing`: `main` and, by decision, `staging`, which only admins can push. Restricting the environment to `main` closes it. |
| SUPPLY-22 | The Apple signing certificate and App Store Connect key sit in the job that runs `pnpm install` and `pnpm tauri build`. | **By decision** | A dependency's install or build script can read them. |
| SUPPLY-23 | A dispatched release version cannot reach a shell as source. | **Held by review** | Nothing exercises `scripts/check-release-version.sh`. |
| SUPPLY-24 | The agent writing a release's notes builds no link: the check fails prose holding a link, HTML, a mention or `#N` outside a code span. | **Enforced** for the links | — |
| SUPPLY-25 | Every link in a release's notes is built by `render`. | **Enforced** for the links | — |
| SUPPLY-26 | `publish` writes a draft's notes only on a yes read from the terminal, never standard input, so an agent's shell cannot answer it. | **Enforced** for `publish`'s write | — |
| SUPPLY-27 | Pull request text reaches the agent writing a release's notes as data. | **Held by review** for the agent | The agent runs with the releaser's shell while it reads the text, so a steered agent can still run commands in that session or write a false claim the releaser must catch. |
| SUPPLY-28 | The agent writes to GitHub only a draft's notes, only when the user asks. | **Held by review** for the agent's own write | — |
| SUPPLY-29 | The twenty-one advisories Tauri's Linux stack, `urlpattern`, the Tauri plugins' zbus 5 and `tauri-utils`' `serde_with` pin are left unresolved. | **By decision** | — |
| SUPPLY-30 | picomatch's ReDoS advisory, unpatched upstream, is left unresolved in build and test tooling. | **By decision** | — |
| SUPPLY-31 | The app tells the user a newer release exists only from a manifest both keys of one of its pairs signed, a final newer than the app, and an install a package manager owns asks `updates.kubetail.com` nothing. | **Built**, not yet checked end to end | As SUPPLY-32. A package manager's install learns of a release only from its package manager. A channel that drops the marker makes its users' apps check. |
| SUPPLY-32 | Signed in-app updates on macOS and Windows: the app installs only a bundle whose size and SHA-512 a manifest names that both keys of one pair in its list signed, an ML-DSA-87 and an ECDSA P-384 key. | **Built**, not yet checked end to end | The source's status is "Built, not yet checked end to end". The manual check waits on the real keys. A signed manifest carries no expiry, so whoever answers for `updates.kubetail.com` can replay a withdrawn release's to an app older than it. Linux installs no update; a direct install opens the release page. |
| SUPPLY-33 | An in-app update is a final on the stable channel, newer than the app, in a manifest of the updater's format. | **Built**, not yet checked end to end | As SUPPLY-32. |
| SUPPLY-34 | An update's envelope is accepted only when both keys of one pair in the list the app was built with signed it; no other pair's signatures stand in. | **Built**, not yet checked end to end | As SUPPLY-32. |
| SUPPLY-35 | A release is gated on the checks for its own commit. | **Not built** | `release-desktop.yml` grants write permissions to every job, and audits run only per pull request. |
| SUPPLY-36 | The macOS bundle grants only the hardened-runtime exceptions it needs. | **Not built** | Three exceptions ship whose necessity has never been tested against a signed build. |
| SUPPLY-37 | A tagged release signs its MSIs with SignPath's release certificate, and fails on an MSI whose Authenticode signature is not `Valid` before the update manifest names it. | **Built**, not yet run on a tag | No `desktop/v*` tag has run it. |
| SUPPLY-38 | A release comes only from a tag push: a dispatch of `release-desktop.yml` is a dry run on SignPath's test certificate. | **Held by review** | — |
| SUPPLY-39 | `updates.kubetail.com` holds the envelope publication signed with the pairs in service, over a manifest the release key pair vouched for at its final's tag, and the channel moves back only by a dispatch with `force`. | **Held by review** | Who can write to the bucket is who can run a job in the `updates` environment, or an administrator of the AWS account. |
| SUPPLY-40 | Only the `release` jobs read the release keys and the release-time copy of the GPG key, from the `release-signing` environment, and a dry run reads neither. | **Held by review** | Who can use the keys is who can run a job in `release-signing`. |
| SUPPLY-41 | Every ELF file in the `.deb` and `.rpm` is a PIE with full RELRO and a non-executable stack, and has no `RPATH` or `RUNPATH`. No file in either package's listing is setuid or setgid, the `.rpm` gives none a capability, and no maintainer script names `setcap`, `chmod` or `chown`. | **Enforced** | A maintainer script can still change a mode by another command, such as `dpkg-statoverride`: the installed modes are not checked. Stack protectors, `_FORTIFY_SOURCE` and CET or BTI are not checked. The packages the Arch, Gentoo, COPR, OBS and Launchpad farms build from source are not checked. The check runs daily and at release, not on a pull request. |
| SUPPLY-42 | Each PE file the Windows MSI installs has ASLR with a 64-bit range (`DYNAMIC_BASE`, `HIGH_ENTROPY_VA`), DEP (`NX_COMPAT`) and a base relocation table, and imports or delay-loads only the API sets and DLLs on the check's list of Windows' own. | **Enforced** | The check matches the names a file imports, not where Windows finds them. One list serves both programs and architectures. On Windows 11, seven of the host's imports are not `KnownDLLs`, so they are safe only while the install folder is writable by administrators alone: a folder the user picks, or one `HKCU` names, is not. What either program loads at run time with `LoadLibrary` is not checked. The installer's own custom-action DLL, WiX's 32-bit `WixUIWixca`, is not checked. The WinGet and Chocolatey packages are not checked. The check runs daily and at release, not on a pull request. |
| SUPPLY-43 | The Windows binaries are built without Control Flow Guard. Go has none. Stable Rust's guards the code we compile but not the prebuilt standard library; #2508 turns it on for the host. | **By decision** | — |

## Evidence

### SUPPLY-1

- **Where:** `.github/workflows/`, `.github/actions/`, `.github/ci-config/zizmor.yml`
- `.github/ci-config/zizmor.yml` — zizmor's `unpinned-uses` audit fails `Lint · YAML` (and `make lint-repo-yaml`) on a tag or branch reference.
- Note: in CI the audit checks each SHA and its version comment against the action's repository.
- Note: `.github/dependabot.yml` moves the pins and their version comments.
- Note: a `docker://` step's image is not checked. zizmor flags it only under `--persona pedantic`, and no step uses one.

### SUPPLY-2

- **Where:** `.github/workflows/`, `.github/actions/`, `.github/ci-config/zizmor.yml`
- `.github/ci-config/zizmor.yml` — the `Lint · YAML` job runs zizmor, which fails on any finding this file does not ignore with a reason.
- Note: `release-desktop.yml`'s workflow-wide `contents: write` is ignored until R-08 lands.

### SUPPLY-3

- **Where:** `.github/workflows/audit.yml`, `src-tauri/.cargo/audit.toml`, `pnpm-workspace.yaml`
- **Records:** [the advisories Tauri's dependency graph pins](../adr/2026-09-05-tauri-pinned-transitive-advisories.md)
- `.github/workflows/audit.yml` — the `audit / Go`, `audit / Rust` and `audit / TypeScript` jobs.
- Note: npm fails at moderate against a reasoned ignore list in `pnpm-workspace.yaml`.
- Note: Rust denies unsound and unmaintained against a reasoned ignore list.
- Note: releases do not depend on these jobs (R-08).

### SUPPLY-4

- **Where:** `.github/workflows/audit.yml`
- `.github/workflows/audit.yml` — the `Report · Failures` job.

### SUPPLY-5

- **Where:** `.github/workflows/audit.yml`
- **Records:** [by decision](../../../../docs/adr/2026-10-26-a-pull-request-fails-only-for-the-advisories-it-brings-in.md)
- `.github/workflows/audit.yml` — `Review dependencies · Go + Rust` compares the base and head dependency graphs (Go and Cargo, by version, against GitHub's advisory database).
- Note: a Go call newly reaching a vulnerable function, and a RustSec-only advisory, wait for `audit.yml`'s full audits.

### SUPPLY-6

- **Where:** `.github/workflows/audit.yml`, `scripts/check-npm-advisories.sh`
- **Records:** [by decision](../../../../docs/adr/2026-10-26-a-pull-request-fails-only-for-the-advisories-it-brings-in.md)
- `scripts/check-npm-advisories.sh` — `Review dependencies · TypeScript` compares `pnpm audit` on the base and the head, with the head's ignore list.

### SUPPLY-7

- **Where:** `.github/dependabot.yml`
- `.github/dependabot.yml` — minor and patch updates grouped per ecosystem, each major alone.

### SUPPLY-8

- **Where:** `.github/dependabot.yml`
- `.github/dependabot.yml` — security updates grouped and not delayed.
- Note: alerts and security updates read GitHub's dependency graph, which reads only `pnpm-lock.yaml`'s first YAML document (pnpm itself).
- Note: `audit.yml` submits the pnpm tree to the dependency graph on every push to `main` (`scripts/snapshot-npm-dependencies.sh`).

### SUPPLY-9

- **Where:** `pnpm-workspace.yaml`
- `pnpm-workspace.yaml` — `minimumReleaseAge`, matching Dependabot's cooldown.
- Note: `minimumReleaseAge`, `blockExoticSubdeps` and `trustPolicy: no-downgrade` are each set explicitly, so a change in pnpm's defaults cannot loosen one.
- Note: a frozen install fails on a lockfile entry they reject.
- Note: `minimumReleaseAgeExclude` and `trustPolicyExclude` hold the exceptions, each with its reason.

### SUPPLY-10

- **Where:** `pnpm-workspace.yaml`
- `pnpm-workspace.yaml` — `blockExoticSubdeps`.

### SUPPLY-11

- **Where:** `pnpm-workspace.yaml`
- `pnpm-workspace.yaml` — `trustPolicy: no-downgrade`.

### SUPPLY-12

- **Where:** `.github/dependabot.yml`
- **Records:** [Dependabot moves dependencies, and a person merges every update](../../../../docs/adr/2026-11-09-dependabot-moves-dependencies-and-a-person-merges-every-update.md)
- Note: the source also places this in `main`'s ruleset.
- Note: CI's jobs are not required checks, so nothing short of a review stops a red update.

### SUPPLY-13

- **Where:** `local-server/go.mod`, `tools/go.mod`, `.github/actions/setup-environment`, `src-tauri/rust-toolchain.toml`, `package.json`
- **Records:** [the same ADR](../../../../docs/adr/2026-11-09-dependabot-moves-dependencies-and-a-person-merges-every-update.md)
- Note: the versions are `local-server/go.mod` and `tools/go.mod` (`go`), `.github/actions/setup-environment` (`go-version`, `node-version`, `kubectl-version`), `src-tauri/rust-toolchain.toml`, and `package.json` (`packageManager`, and `@types/node`'s major, which tracks Node's).
- Note: Dependabot moves none of these.
- Note: Dependabot moves the audit tools. `govulncheck` is a `tool` in `tools/go.mod`, and `cargo-audit` comes from the pinned `taiki-e/install-action`, whose release fixes its version and checksums.

### SUPPLY-14

- **Where:** `src-tauri/Cargo.toml`, `package.json`
- **Records:** [the same ADR](../../../../docs/adr/2026-11-09-dependabot-moves-dependencies-and-a-person-merges-every-update.md)
- Note: Tauri and its plugins are in `src-tauri/Cargo.toml`, Tauri in `package.json`.
- Note: a Tauri advisory reaches us through `audit / Rust` and `audit / TypeScript`, since the ignore holds back security updates too.

### SUPPLY-15

- **Where:** `.github/workflows/coverage-desktop.yml`, `.github/workflows/coverage-local-server.yml`, `.github/codecov.yml`
- **Records:** [Gate PRs on changed lines with Codecov's merged result](../../../../docs/adr/2026-11-09-gate-prs-on-changed-lines-with-codecovs-merged-result.md), [review](../security/2026-10-30-coverage-reports-go-to-codecov.md)
- Note: each upload names its report file with `disable_search`, so nothing else on the runner is sent.
- Note: `codecov/codecov-action` is pinned by SHA (zizmor's `unpinned-uses`) and every checkout sets `persist-credentials: false`.
- Note: Codecov posts no status or check (`.github/codecov.yml`). `coverage / desktop / Gate` and `coverage / local-server / Gate` read its public API with `contents: read` alone.
- Note: Codecov's GitHub app changes no code. What it reads is public already.

### SUPPLY-16

- **Where:** `.github/workflows/coverage-desktop.yml`, `.github/workflows/coverage-local-server.yml`, `.github/codecov.yml`
- **Records:** [Gate PRs on changed lines with Codecov's merged result](../../../../docs/adr/2026-11-09-gate-prs-on-changed-lines-with-codecovs-merged-result.md), [review](../security/2026-10-30-coverage-reports-go-to-codecov.md)
- Note: an upload authenticates with a short-lived OIDC token from a job granted `id-token: write`, or tokenless from a fork.

### SUPPLY-17

- **Where:** `.github/workflows/release-desktop.yml`
- Note: the workflow's `release` job signs the checksums with `scripts/write-release-checksums.sh` and `scripts/sign-release-gpg.sh`, and runs `gh release create`, as plain steps.
- Note: `anchore/sbom-action` runs in the `sbom` job, on a runner of its own, so neither it nor the Syft it downloads can change what `release` runs before it reads the keys; `release` downloads the SBOM as data.
- Note: each script holds its key in a temporary file or GNUPGHOME it removes when it ends, before `actions/attest`, GitHub's own action, reads the job's token to store the build provenance.
- Note: zizmor's `superfluous-actions` audit in `Lint · YAML` fails a third-party action that duplicates what the runner already does.

### SUPPLY-19

- **Where:** `.github/workflows/release-desktop.yml`, `.github/actions/setup-environment/action.yml`
- Note: `setup-environment` caches nothing unless asked.
- Note: no step in the release workflow passes it a `node-cache`, `go-cache-key` or `rust-cache-key`.
- Note: zizmor's `cache-poisoning` audit does not see inside the composite action.

### SUPPLY-20

- **Where:** `.github/workflows/release-desktop.yml`
- Note: `build-bundle-windows` builds the unsigned MSI with no secret.
- Note: `sign-bundle-windows` submits it to SignPath, checks out nothing and installs nothing, and alone runs in the `production` environment.

### SUPPLY-21

- **Where:** `.github/workflows/publish-desktop-updates.yml`, `.github/workflows/publish.yml`, `scripts/sign-update-manifest.sh`, `scripts/check-signing-policy-current.sh`
- Note: only `publish-desktop-updates.yml`'s `sign` job reads the numbered slots `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_<n>` and `DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_<n>`, from `desktop-update-signing`. It installs nothing and holds no AWS role; `upload` holds the role and no key.
- Note: the workflow runs only by dispatch from `main`; `publish.yml`'s `desktop-updates` job dispatches it when a final is published, and holds no secret.
- Note: `scripts/check-signing-policy-current.sh` fails a rerun whose commit's keys, signing code or upload verifier (`verify`'s Rust sources and their Cargo inputs) `main` has since changed, and `upload` refuses an envelope `sign` did not write in the same attempt.
- Note: an offline pair is listed in `update-keys.json`, and its private keys are never secrets. `release-desktop.yml` holds no update key: its manifest is unsigned.
- Note: `desktop-update-signing` also admits any workflow on `staging`, which only admins can push: accepted, and closed by restricting the environment to `main`.

### SUPPLY-22

- **Where:** `.github/workflows/release-desktop.yml`
- **Records:** [Tauri signs the macOS bundle beside its dependencies](../adr/2026-10-28-tauri-signs-the-macos-bundle-beside-its-dependencies.md)
- Note: a dependency's install or build script can read them.
- Note: Tauri signs, notarizes and staples during the build.

### SUPPLY-23

- **Where:** `.github/workflows/release-desktop.yml`
- **Records:** [TODO](../TODO.md#security)
- Note: the version reaches every script as an environment value, which zizmor in `Lint · YAML` enforces.
- Note: the version must pass `scripts/check-release-version.sh`, which the workflow's `config` job runs: `major.minor.patch` with an optional `-rc.<n>`.
- Note: nothing exercises the script.

### SUPPLY-24

- **Where:** `tools/releasenotes`, `.claude/skills/release-notes/SKILL.md`
- **Records:** [release notes from pull request text](../security/2026-11-06-release-notes-from-pull-request-text.md), [the agent posts approved release notes](../security/2026-11-07-the-agent-posts-approved-release-notes.md), [ADR](../../../../docs/adr/2026-11-10-write-release-notes-with-a-skill-over-deterministic-tooling.md)
- `TestCheckFails` — `check` fails prose holding a link, HTML, a mention or `#N` outside a code span.

### SUPPLY-25

- **Where:** `tools/releasenotes`
- **Records:** [release notes from pull request text](../security/2026-11-06-release-notes-from-pull-request-text.md)
- `TestRender`, `TestEscape` — `render` builds every link.

### SUPPLY-26

- **Where:** `tools/releasenotes`
- **Records:** [the agent posts approved release notes](../security/2026-11-07-the-agent-posts-approved-release-notes.md), [ADR](../../../../docs/adr/2026-11-10-write-release-notes-with-a-skill-over-deterministic-tooling.md)
- `TestPublishWritesNothingOtherwise` — `publish` reads its yes from the terminal, never standard input, so an agent's shell cannot answer it.

### SUPPLY-27

- **Where:** `tools/releasenotes`, `.claude/skills/release-notes/SKILL.md`
- **Records:** [release notes from pull request text](../security/2026-11-06-release-notes-from-pull-request-text.md)
- Note: only `collect` reads PR text, under a field marked `untrusted`.
- Note: the agent runs with the releaser's shell while it reads the text, so a steered agent can still run commands in that session or write a false claim the releaser must catch.

### SUPPLY-28

- **Where:** `tools/releasenotes`, `.claude/skills/release-notes/SKILL.md`
- **Records:** [the agent posts approved release notes](../security/2026-11-07-the-agent-posts-approved-release-notes.md), [ADR](../../../../docs/adr/2026-11-10-write-release-notes-with-a-skill-over-deterministic-tooling.md)
- Note: when the user asks in a later message, the skill lets the agent run `gh release view` to confirm the release is a draft and `gh release edit --notes-file` with the rendered notes, and nothing else.
- Note: it never publishes the draft.

### SUPPLY-29

- **Where:** `src-tauri/.cargo/audit.toml`
- **Records:** [the advisories Tauri's dependency graph pins](../adr/2026-09-05-tauri-pinned-transitive-advisories.md)
- Note: `glib`'s unsoundness is unreachable and the patched line belongs to gtk4.
- Note: none of the twenty unmaintained notices has an upgrade we can take.
- Note: chrono is locked but never compiled.
- Note: zbus 5's dropped-connection advisory reaches only the plugins' session-bus connections; our own system-bus zbus is patched.
- Note: each is ignored with a reason, and the deny flags of SUPPLY-3 fail a new one.

### SUPPLY-30

- **Where:** `pnpm-workspace.yaml`
- **Records:** [accept picomatch's ReDoS advisory in dev tooling](../adr/2026-11-18-accept-picomatchs-redos-advisory-in-dev-tooling.md)
- Note: nothing in the production tree depends on picomatch, and the tools compile only globs we write.
- Note: it is ignored by advisory ID, so a new picomatch advisory fails the audit.

### SUPPLY-31

- **Where:** `src-tauri/src/updater/`, `.github/ci-config/` (each channel's package)
- **Records:** [the host checks for updates on every platform](../adr/2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md), [an install a package manager owns makes no update check](../adr/2026-12-11-an-install-a-package-manager-owns-makes-no-update-check.md), [TODO](../TODO.md#security)
- `a_package_manager_install_makes_no_update_request` — with the marker present, no request reaches the server.
- `a_release_check_refuses_a_manifest_with_a_bad_signature` — Linux's check refuses a manifest its pairs did not sign.
- `a_release_check_refuses_a_prerelease` — a pre-release offers nothing.
- `a_release_check_offers_nothing_not_newer` — the installed version and an older one offer nothing.
- `only_a_newer_version_is_offered` — the comparison every platform shares.
- `the_release_packages_carry_no_package_manager_marker` — the release's .deb and .rpm do not silence the check.
- `the_release_page_is_the_offered_versions` — Download opens the offered version's release page, a URL the host builds.
- Note: the notice's commands take no argument from the webview.
- Note: `check-builds-desktop.yml` fails on a channel's package without the marker and on a release package with it.
- Note: the source's status is **Built, not yet checked end to end**, as SUPPLY-32.

### SUPPLY-32

- **Where:** `src-tauri/src/updater/`, `src-tauri/update-keys.json`, `scripts/sign-update-manifest.sh`
- **Records:** [the updater trusts ML-DSA-87 and ECDSA P-384 pairs](../adr/2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md), [a list of pairs](../adr/2026-12-13-the-updater-trusts-a-list-of-update-key-pairs.md), [records](../security/2026-11-08-in-app-updater.md), [2026-12-06](../security/2026-12-06-updater-keys-become-ml-dsa-87-and-ecdsa-p384-pairs.md), [2026-12-13](../security/2026-12-13-update-keys-become-a-list.md), [the update keys](../update-keys.md), [TODO](../TODO.md#security)
- `update_refuses_manifest_not_signed_by_a_pinned_key` — a third pair, a signature cut by a byte and changed signed bytes are refused.
- `update_refuses_manifest_missing_either_signature` — each signature alone is refused.
- `update_refuses_signatures_from_two_pairs` — both signatures must be one pair's.
- `verify_refuses_an_envelope_a_trusted_key_did_not_sign` — every trusted key must have signed, and one key's signature counts once.
- `keyid_is_a_hint` — `keyid` only narrows the keys a signature is tried against; a trusted name on another key's signature verifies nothing.
- `a_signature_no_trusted_key_made_is_skipped` — a signature by an unknown key adds nothing and refuses nothing.
- `pae_encodes_the_specifications_example` — the signed bytes are DSSE's, by the specification's own vector.
- `update_reads_nothing_before_the_signature_verifies` — the signed bytes are parsed only after both signatures verify.
- `update_refuses_manifest_over_the_size_limit` — the app reads at most 64 KiB of an envelope.
- `update_refuses_bundle_whose_hash_differs_from_signed_manifest` — the bundle's SHA-512 is the signed one.
- `download_refuses_more_bytes_than_the_signed_size` — the download stops once the signed size is passed.
- `download_refuses_fewer_bytes_than_the_signed_size` — a short bundle is refused.
- `a_verified_manifest_builds_restores_and_verifies_an_update` — the plugin installs the verified bundle through its `Update`.
- Note: the source gives this row the status **Built, not yet checked end to end**.
- Note: the plugin's minisign check, by a throwaway key the signed manifest names, is no part of the trust.
- Note: a release lists at least two pairs, so losing one need not strand the apps built with it.
- Note: the release fails on a placeholder, a malformed `update-keys.json`, fewer than two pairs or a key in two pairs (`check_update_keys_refuses_placeholders`, `check_update_keys_refuses_a_key_shared_between_pairs`); publication fails on a slot with one secret, a slot holding one key of a listed pair but not the other, or no signing pair in `main`'s list (`sign_update_manifest_refuses_a_slot_holding_one_key_of_a_listed_pair`, `sign_update_manifest_refuses_when_no_signing_pair_is_listed`).
- Note: Linux installs no update; a direct install opens the release page (SUPPLY-31).
- Note: the manual check (an update installs, a changed bundle is refused) waits on the real keys.

### SUPPLY-33

- **Where:** `src-tauri/src/updater/`
- **Records:** [the updater trusts ML-DSA-87 and ECDSA P-384 pairs](../adr/2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md), [TODO](../TODO.md#security)
- `update_refuses_version_not_newer_than_installed` — the installed version and an older one offer nothing.
- `update_refuses_a_prerelease_or_another_channel` — a pre-release or another channel offers nothing.
- `update_refuses_another_payload_type` — bytes signed for another purpose, the CLI's manifest among them, are refused; the type is matched exactly.
- `update_refuses_a_payload_type_changed_after_signing` — the signatures cover the payload type.
- `prepare_refuses_a_release_not_newer_than_the_app` — the plugin's comparison holds too.
- Note: publication signs only a final, the tag's version (`scripts/sign-update-manifest.sh`).
- Note: the source's status is **Built, not yet checked end to end**, as SUPPLY-32.

### SUPPLY-34

- **Where:** `src-tauri/src/updater/`, `src-tauri/update-keys.json`
- **Records:** [the updater trusts a list of update key pairs](../adr/2026-12-13-the-updater-trusts-a-list-of-update-key-pairs.md), [TODO](../TODO.md#security)
- `the_updater_pins_its_keys_and_manifests` — the app lists at least two pairs, no key in two of them, and it reads one fixed endpoint.
- `an_envelope_any_listed_pair_signed_verifies` — any listed pair's signatures verify, whatever its place, and an unlisted pair's do not.
- `update_refuses_another_pairs_manifest` — one pair's envelope does not pass for another's.
- `an_envelope_another_listed_pair_signed_offers_its_bundle` — an envelope a later pair in the list signed updates the app.
- `a_key_id_is_the_sha256_of_its_der` — the id is the one the scripts compute.
- `the_daily_check_refuses_a_payload_that_changes_the_release_manifest` — the live payload matches the release's unsigned manifest only with `channel` added and nothing else changed.
- `without_a_verified_release_manifest_the_check_downloads_nothing`, `a_payload_the_release_did_not_vouch_for_downloads_nothing` — the daily check fetches no bundle on the update signer's word alone.
- Note: every app reads one envelope, which carries the signatures of each pair that signs.
- Note: `check-channels-desktop.yml` checks daily that the live payload, less `channel`, is the latest final's unsigned manifest, which the release key pair vouches for, so a forgery it misses needs the release key pair too.
- Note: the source's status is **Built, not yet checked end to end**, as SUPPLY-32.

### SUPPLY-35

- **Records:** [TODO](../TODO.md#security)
- Note: no spec yet.
- Note: `release-desktop.yml` grants write permissions to every job, and audits run only per pull request.

### SUPPLY-36

- **Where:** `src-tauri/entitlements.plist`
- **Records:** [TODO](../TODO.md#security)
- Note: no spec yet.
- Note: three exceptions ship whose necessity has never been tested against a signed build.

### SUPPLY-37

- **Where:** `.github/workflows/release-desktop.yml`
- **Records:** [TODO](../TODO.md#security)
- Note: a tag push sets `signing_policy` to `release-signing`; `check-bundle-windows` runs `Get-AuthenticodeSignature` on both MSIs, and `write-updater-manifest` and `release` wait for it.

### SUPPLY-38

- **Where:** `.github/workflows/release-desktop.yml`
- Note: the `Plan` job sets `dry_run` and `test-signing` for every dispatch, and the dispatch takes a version alone.
- Note: a dispatch attests nothing, and a tag push's attestation names the tag, which `publish-desktop-updates.yml` and `SECURITY.md` verify.

### SUPPLY-39

- **Where:** `.github/workflows/publish-desktop-updates.yml`, `scripts/check-update-upload.sh`, `scripts/download-live-update-envelope.sh`, `scripts/check-release-published.sh`, `scripts/verify-release-checksums.sh`
- Note: `sign` requires the release key pair's signatures over `SHA512SUMS` for `desktop/v<version>` and the manifest's line in it, against `main`'s `release-keys.json`, and the manifest's attestation by `release-desktop.yml` at the tag.
- Note: `upload` checks with `scripts/check-update-upload.sh` before it writes: it refuses a rollback of the live envelope without `force`, and anything but `latest.json` for the version, of the desktop's payload type, with a signature under each key id of at least one listed pair (`scripts/check-update-upload.bats`). It needs `verify` first, which checks the envelope with the app's own `manifest::verify` against `main`'s list and requires the version (`examples/verify_update_envelope.rs`), so an envelope every app would refuse never replaces the live one.
- Note: the check reads the live envelope; a listing or a download that fails fails the job, so none read means none live. Only the key `<prefix>/latest.json` is read, so a longer key cannot stand in for it (`scripts/download-live-update-envelope.bats`).
- Note: the release must be a published final when the run plans, when `sign` starts after its approval, and before `upload` writes (`scripts/check-release-published.bats`).
- Note: the AWS role, the bucket and the distribution are made by hand; the role trusts only the `updates` environment, which holds no secrets.

### SUPPLY-40

- **Where:** `.github/workflows/release-desktop.yml`, `.github/workflows/release-cli.yml`
- Note: each `release` job names `release-signing` only when it is not a dry run; a dry run signs with keys `write-release-checksums.sh --throwaway-keys` and `sign-release-gpg.sh --throwaway-key` make.
- Note: `scripts/sign-release.sh` signs only with the pair `release-keys.json` names `current`, so a previous key never signs, and `scripts/sign-release-gpg.sh` only with a signing key of the primary its `gpg` names.

### SUPPLY-41

- **Where:** `scripts/check-linux-hardening.sh`, `scripts/build-server.go`, `.github/workflows/check-builds-desktop.yml`, `.github/workflows/release-desktop.yml`
- **Records:** [exploit mitigations of the Linux packages](../security/2026-12-15-exploit-mitigations-of-the-linux-packages.md)
- `scripts/check-linux-hardening.bats` — the check fails an ELF file that is not a PIE, binds lazily, lacks a `GNU_RELRO` segment, has an executable or unstated stack or has a library search path. It checks every ELF file, not only the four programs. It also fails a package missing a program, a file set-id in either package, a capability in the `.rpm`, and a maintainer script that can change a mode, owner or capability. A tool that cannot read what it checks fails it too.
- Note: Local-Server was a static executable that was not position-independent; `build-server.go` builds a Linux target with `-buildmode=pie` and `-bindnow`. The daily `build-linux` job checks each architecture's packages as it builds them, and the release's `check-bundle-linux` checks the packages that ship. The check looks for a regression in our own build, not a package crafted to fool it.

### SUPPLY-42

- **Where:** `scripts/check-windows-hardening.sh`, `.github/workflows/check-builds-desktop.yml`, `.github/workflows/release-desktop.yml`
- **Records:** [exploit mitigations of the Windows binaries](../security/2026-12-17-exploit-mitigations-of-the-windows-binaries.md)
- `scripts/check-windows-hardening.bats` — the check fails a PE file that is not a PE32+ image or lacks `LARGE_ADDRESS_AWARE`, `DYNAMIC_BASE`, `HIGH_ENTROPY_VA` or `NX_COMPAT`, that has no base relocation directory or no usable relocation (`DIR64`) `llvm-readobj` can read in it, or that imports or delay-loads a DLL or API set that is not on its list, whatever the case. It checks every PE file the MSI installs, not only the two programs. It also fails an MSI missing a program, and a tool that cannot read what it checks.
- Note: every binary already had these properties; the check pins them. The daily `build-windows` job checks each architecture's MSI as it builds it, and the release's `check-bundle-windows` checks both signed MSIs before the updater manifest is written. The check looks for a regression in our own build, not an MSI crafted to fool it.

### SUPPLY-43

- **Records:** [build the Windows binaries without Control Flow Guard](../adr/2026-12-17-build-the-windows-binaries-without-control-flow-guard.md), [exploit mitigations of the Windows binaries](../security/2026-12-17-exploit-mitigations-of-the-windows-binaries.md)
- Note: the Go toolchain has no CFG option. ASLR and DEP still apply (SUPPLY-42).

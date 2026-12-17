---
title: Each worktree runs its dev build under its own profile
date: 2026-12-02
scope: cross-cutting
status: Accepted
amends:
  - [Local-Server places Kubetail's folders itself](2026-11-23-the-local-server-places-kubetails-folders-itself.md)
---

# Each worktree runs its dev build under its own profile

## Context

Every dev build shared one dev profile: the `Kubetail-dev` folders, the `Kubetail-dev` keyring
entry, the bundle identifier that names the single-instance lock, and Vite's fixed port 1420. A
second dev build exited at launch, so two branches could not be tried side by side, and a dev build
could not run beside an installed release.

## Decision

`pnpm tauri:dev` runs `tauri dev` through `local-server/scripts/run-tauri-dev.go`, which gives the
worktree a profile of its own, `dev-<id>`.

- **The ID** is the first seven hex digits of the SHA-256 of the worktree's root, links resolved
  (`scripts/internal/devprofile`). The main checkout hashes like any other worktree. A sandbox that
  mounts a worktree at the host's path takes the host's ID.
- **The host** bakes the ID in: `src-tauri/build.rs` reads `KUBETAIL_DEV_ID` and sets
  `KUBETAIL_DEV_PROFILE`, which names the folders' leaf (`paths.rs` `PROFILE`) and the keyring
  service (`Kubetail-dev-<id>`). A debug build made without the wrapper, such as a bare
  `cargo test` or `pnpm tauri dev`, takes the plain `dev` profile.
- **Local-Server** takes the ID as `--dev-id`, beside `--dev`, and refuses one that is not seven
  lowercase hex digits. Its keyring service defaults to the profile's.
- **Tauri** takes a `--config` overlay file: the identifier `com.kubetail.desktop.dev-<id>`, which
  names the single-instance lock, and the dev server's address in `devUrl` and `devCsp`. The dev
  CSP names that one port, since it is the webview's containment.
- **Vite** listens on `KUBETAIL_DEV_PORT` and serves HMR on the same port, the one the dev CSP
  names. The port is derived from the ID, in 20000–29999, so the webview's origin, and the
  `localStorage` it keys, stays the same across launches. The wrapper refuses to start while
  something answers on the port: Tauri opens whatever answers at `devUrl`, so it would load another
  worktree's dev server under this profile. `is_app_origin` already admits any localhost port in a
  debug build.
- **A worktree's build is a debug build.** A build without debug assertions ignores the dev profile
  and would open an installed release's folders and keyring entries under the worktree's
  single-instance lock. The host crate fails to compile with a worktree ID and debug assertions
  off, by the same `cfg` that picks its folders and keyring service, whatever Cargo profile or
  `RUSTFLAGS` turned them off; the wrapper refuses `--release` before anything compiles.
- **The wrapper owns the overlay's fields** and refuses a caller's `--config`: Tauri merges configs
  in order, so a later one could take back the identifier or the dev server, and a runner argument
  before `--` takes every flag after it, so the overlay cannot be placed last. It refuses grouped
  short options too, since one may carry `-c`.
- **An absolute `CARGO_TARGET_DIR` becomes the profile's own folder in it** (`<target>/dev-<id>`),
  since worktrees may share it, as the Linux sandbox's does: a build of one worktree would
  otherwise overwrite the host and Local-Server binaries another worktree's running app starts again.
  A target folder or a build folder set in a Cargo config file is left as it is, and so shared.
- **The Unix runtime folder stays `kubetail-dev`**, shared by every dev profile. Its sockets and run
  folders are named for their pid. Under macOS's `$TMPDIR` a leaf holding the ID would leave no room
  for a sandboxed run's socket in `sun_path`. The shell folder, which a Local-Server empties at start, is
  `shell-<id>` for a worktree's, a sibling of the plain profile's `shell`.
- **Each worktree has its own keyring entry**, so two Local-Server processes never rotate one refresh token.
- `make clean-desktop-data` cleans this worktree's profile, and `ALL=1` every dev profile. It finds
  and deletes folders, and links to them, never a file that only has a profile's name. It does not
  check for a running dev app.
- **Each build fences its own profile's folders alone.** A dev build's sandboxed commands can read
  another dev profile's folders and the installed release's, by decision (FOLD-29 in the security
  model).

## Alternatives considered

- **A readable name from the worktree's folder.** Folder names are unbounded and may hold any
  character; a hash has a fixed length and is safe in a path and an identifier.
- **Compute the ID in `build.rs`.** The port and the Tauri overlay still need a wrapper, and two
  copies of the hash would have to agree.
- **Wrap `pnpm tauri` itself.** The release jobs run `pnpm tauri build` with JSON arguments, which a
  wrapper would pass through `tauri.cmd` on Windows, where the quoting breaks. For the same reason
  the wrapper runs the Tauri CLI's script with `node`, not through pnpm's shim.
- **A free port for each run.** The webview's origin would change at every launch, and with it
  the `localStorage` that holds the profile's layout and confirmations.
- **Refuse to clean a running profile.** Every dev profile shares one runtime folder, so a socket
  names no profile; telling which one runs takes a lock in each profile's own data folder, which a
  moved data folder leaves behind. A command only developers run is not worth that.
- **Clean the profiles whose worktree is gone.** The profile's folders name only a hash, so the
  Local-Server would have to record each worktree in its profile and the cleanup trust the record.
  `ALL=1` cleans them, with the profiles still in use.

## Consequences

- A worktree's first `pnpm tauri:dev` starts from an empty profile: sign-ins, clusters and chats do
  not carry over from another worktree or from the plain `dev` profile.
- Keyring entries accumulate, one per worktree; `make clean-desktop-data` leaves them.
- A shell folder of a worktree's that is gone stays in the runtime folder until the OS clears it.
- Two worktrees whose IDs give one port cannot run at once, and neither can a worktree whose port
  another program holds. `KUBETAIL_DEV_PORT` cannot move it, since the wrapper sets it. Another
  program that takes the port between the wrapper's check and Vite's start is still loaded.
- On macOS such two worktrees also share `localStorage` from one run to the next: every dev build's
  WKWebView uses one data store, which only the origin, and so the port, divides. The other
  platforms give each profile its own webview folder. A WebKit data store per profile
  (`data_store_identifier`) would divide it, but `make clean-desktop-data` could not delete it.
  This may be overcautious, and is unchecked: Tauri embeds an `Info.plist` with the overlay's
  identifier in a macOS debug binary, and if WebKit keys its default store by that identifier, each
  worktree already has its own.
- Under the Linux sandbox's shared `CARGO_TARGET_DIR`, each worktree's
  first `pnpm tauri:dev` compiles every dependency into its own target folder, which takes minutes
  and gigabytes. Other Cargo runs, tests and clippy among them, keep the shared folder.
- A cleanup while a dev app runs leaves that app on files no longer on disk, and it may write some
  back as it quits. On Windows the app's open files cannot be deleted, so the cleanup fails partway
  until the app quits.
- A worktree that is removed leaves its profile until `ALL=1`, or a cleanup run in it beforehand.

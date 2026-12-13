---
title: Keep the CLI's files in the platform's directories
date: 2026-12-13
scope: cli
status: Accepted
---

# Keep the CLI's files in the platform's directories

## Context

Until #2338 the CLI kept every file under `~/.kubetail/` on every OS: `config.yaml`, the update check's `cache/update-check.json`, and the `preferences.json` and `session-keys.json` that `kubetail serve` writes through the Dashboard's `local-storage-dir`. Each platform has directories for each kind of file: the XDG base directories on Linux and the BSDs, `~/Library/Application Support` and `~/Library/Caches` on macOS, `%AppData%` and `%LocalAppData%` on Windows. Backup, sync and cache-cleaning tools act on them by kind. A cache cleaner that empties `~/.cache` should cost a refetch; the old single file would have lost the update check's announced times with it.

The desktop app already keeps its files in these directories, in a folder named `kubetail` on Linux and `Kubetail` on macOS and Windows, whose file systems fold case. Its data cleanup deletes each of its folders by path.

## Decision

The CLI keeps its files in a folder named `kubetail-cli` under the platform's directory for each kind (`cli/pkg/config`):

| Kind | Linux, BSDs | macOS | Windows | Files |
|---|---|---|---|---|
| config (`DefaultConfigDir`) | `$XDG_CONFIG_HOME`, `~/.config` | `~/Library/Application Support` | `%AppData%` | `config.yaml` |
| cache (`DefaultCacheDir`) | `$XDG_CACHE_HOME`, `~/.cache` | `~/Library/Caches` | `%LocalAppData%` | `update-envelope.json` |
| state (`DefaultStateDir`) | `$XDG_STATE_HOME`, `~/.local/state` | `~/Library/Application Support` | `%LocalAppData%` | `update-check.json`, and `serve`'s `preferences.json` and `session-keys.json` |

macOS and Windows have no state directory, so state goes where each keeps data that is not a cache. Go has no state-directory function, so `DefaultStateDir` follows the XDG spec itself, ignoring a relative `$XDG_STATE_HOME`.

- **The update check splits its file.** The cache file holds the envelope, its entity tag and when the fetch that wrote it completed: deleting it costs a refetch, no sooner than an hour after the last try. The state file holds when a fetch was last tried and when each version was announced, so a cleaner repeats no notice and no failed fetch early.
- **`~/.kubetail/config.yaml` is read as a fallback**, when the new `config.yaml` is missing and `--config` names none. Nothing migrates it or writes beside it. `config init` writes the new path.
- **The update check starts over.** The first check removes the old `~/.kubetail/cache/update-check.json`, the files of the check before it, and the folder once it is empty.
- **`kubetail serve` keeps `local-storage-dir` working.** It points it beside `--config` as before, else at `~/.kubetail` when that already holds `preferences.json` or `session-keys.json`, else at the state directory. Nothing is moved.
- **A config directory that cannot be resolved**, such as with a relative `$XDG_CONFIG_HOME`, reads as a missing file: the legacy file if there is one, else the defaults.

This changes one part of [check a signed manifest in the background and only notify](2026-12-13-check-a-signed-manifest-in-the-background-and-only-notify.md): where its cache lives and what each file holds.

## Alternatives considered

- **A folder named `kubetail`, as users of other CLIs would guess.** It is the desktop app's folder in every one of these directories, on macOS and Windows whatever its case. The CLI's config would sit beside `host.json`, and the app's cleanup would delete it.
- **Migrate `~/.kubetail` once.** A move can fail halfway or race another command, and an older CLI on the same machine would then lose its files. Reading in place costs a `stat` and leaves it where every version finds it.
- **Carry the update check's schedule over.** The old file mixes the two kinds; splitting it on read is code that runs once per machine, for a notice that at worst repeats a day early.
- **Keep everything in one place and document it.** It leaves the cache-cleaner problem that started this, and a fresh install keeps writing to `~/.kubetail`.

## Consequences

- A fresh install writes nothing under `~/.kubetail`.
- A user with a `~/.kubetail/config.yaml` keeps their settings until they write the new file, which then wins. `kubetail config init` does not see the legacy file: it writes the defaults to the new path, and they then win.
- An existing `kubetail serve` user keeps writing to `~/.kubetail` until that folder loses both files.
- On macOS the config and state folders are one, as on Windows the cache and state folders are, so the files keep distinct names.

## Revisit when

The desktop app and the CLI share settings, or `kubetail serve` is removed and the state directory holds the update check alone.

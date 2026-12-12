# Step 2b: The check

Replaces `cli/internal/updatecheck`'s check with one that reads a verified manifest, runs only on a direct install, never holds a command and prints one quiet line. Removes the CLI's chart check.

Needs: steps 1a and 1b, landed on `wip/cli-updates`: `Verify`, the keys and `InstallChannel()`, as `cli/CLAUDE.md` and the code state them.

## What it promises

The notice is a courtesy, and the design is sized to that.

- **It never names a version no trusted pair signed.** The version printed comes from an envelope the printing binary has just verified.
- **It follows the channel within one fetch.** The cache holds the answer of the last fetch to finish. A process that loses a race, or a cache write that fails, can leave it one answer behind until the next fetch completes: one is due 12 hours after the last, and runs at the next eligible command after that. That includes a release the channel has moved back.
- **It goes quiet when it cannot confirm.** An offer that no completed fetch has confirmed in 7 days is not announced.
- **There is no lock.** Commands that run at the same moment may each fetch, and may each print the notice once.
- **The network can delay it, as it can the desktop's.** Whoever controls the network and holds no key can block the fetch or replay an older signed envelope, and so keep a client on an older answer for as long as they do. They cannot make it announce anything else.

## Design

### When a check runs

Only when all of these hold:

- the version is not `dev`;
- `InstallChannel()` returns `direct`, without an error;
- the config loads and `general.update-check` is not `false`. A config that cannot be read or parsed has not said the check is on, so no check runs;
- the command is not `version`, not `completion` or any command under it (`kubetail completion bash` runs the `bash` child), and not cobra's hidden `__complete` or `__completeNoDesc`. The AUR and GURU builds run `kubetail completion bash` from a build directory, where the binary has no marker and no managed path.

A check that does not run makes no request, prints nothing and writes nothing.

### The cache

`~/.kubetail/cache/update-check.json`, in a directory the check creates, written by atomic replacement, the last writer's copy standing. It holds:

- `schemaVersion`;
- the envelope the last completed fetch verified, as fetched, or none;
- when a fetch last completed, and when one was last tried;
- when each version was last announced, entries over 24 hours old dropped.

**The cache holds what the channel said, never a decision.** Binaries of different versions, and with different keys, can share a home. Each reader verifies the cached envelope against its own pairs with `Verify`, then compares the manifest's version with its own.

- **An envelope the reader cannot verify offers nothing.** It makes a fetch due, an hour after the last one tried at the earliest. The times beside it stay valid.
- **A record with times and no envelope is valid.** It is what a failed first fetch, or a channel with nothing published, leaves.
- **A cache that is missing, corrupt or of another schema is none**, and a fetch is due.

The check deletes `cli-update-check.json` and `cluster-update-check.json` beside the cache.

### The fetch

A fetch is due 12 hours after the last one that completed and no sooner than an hour after the last one tried. A due fetch starts in the background when the command starts.

It reads the current pair's envelope, then the standby's. Each request has a deadline of its own, a parameter, reads at most 64 KiB and one byte of the body, and carries a User-Agent of `kubetail-cli/<version>` and nothing else. Each endpoint gives one of three answers:

| Answer | Meaning |
|---|---|
| A verified manifest | What that pair publishes |
| 404 or 403 | That pair publishes nothing |
| Anything else: an error, a deadline, a refused manifest | Unknown |

The first verified manifest, in that order, is the fetch's answer:

| Current | Standby | Outcome |
|---|---|---|
| verified | not read | Completed. The cache takes the current pair's envelope. |
| absent or unknown | verified | Completed. The cache takes the standby's envelope. |
| absent | absent | Completed. The cache takes no envelope: nothing is published. |
| anything else | | Tried. The cache keeps its envelope, and the next fetch is due in an hour. |

A completed fetch replaces the cached envelope whatever its version, so a release moved back replaces the one it withdraws.

### Writes and what follows them

Each side effect follows its own write, and each write can fail alone:

| Write | When | If it fails |
|---|---|---|
| The time a fetch is tried | Before the request, in the background | No request is made. |
| The fetch's result | When it finishes | The tried time stands, so the next fetch is due in an hour. This invocation prints no notice, where the failure is seen before `Execute` stops waiting. |
| The time a version is announced | Before the notice | The notice is not printed. |

### Starting and finishing

A value that `Execute` owns holds the check for one invocation; no package variable carries it.

- The check starts once cobra has resolved the command, so the exclusions above apply.
- When the command returns without an error, `Execute` waits at most one second for the fetch, a parameter, then cancels a request still running. It then reads the cache and prints the notice if one is due: an offer cached earlier still prints, and a cold cache prints nothing. A result write still running when the wait ends is treated as a request still running: the cache is read as it stands.
- When the command returns an error, `Execute` cancels the fetch and prints no notice.
- A command that ends the process itself (`cli.ExitOnError`, `zlog.Fatal`) abandons the fetch. Where the tried time was written, the next is due in an hour; where the process ended first, no request was made.
- A command that runs long, such as `logs --follow`, lets the fetch finish and write its result while it runs. It makes no second fetch.

### The notice

After the command, on stderr, only when stderr is a terminal:

```
kubetail 0.13.0 is available (this is 0.12.1): https://github.com/kubetail-org/kubetail/releases/tag/cli/v0.13.0
```

The version is the cached, verified manifest's, when it is newer than the binary and a fetch completed within 7 days. A pre-release build is offered the final it precedes. The CLI builds the URL from the version.

A version is announced at most once in 24 hours. The process picks the version, writes its announced time and prints that same version; the 24 hours start at that write. Each version has its own time, so one that returns the same day after another was announced stays quiet.

### The switch

`general.update-check`, `true` by default, in `DefaultCLIConfig()` and `config/default/cli.*`.

### `kubetail serve`

`serve` is a command like any other here: the check runs around it and the Dashboard shows nothing of it. Step 3 removes the Dashboard's own notice.

### The chart check

`RefreshHelmCache`, the Helm cache file and the "Kubetail API" warning leave the CLI, and the CLI imports `libs/go-common/versioncheck` no more.

## Tasks

1. The cache: its read, which verifies, and its three writes.
2. The fetch, with the clock, the HTTP client, the pairs and the deadlines as parameters.
3. The notice.
4. `general.update-check` in the config and its three default files, then `go generate ./...` in `cli`.
5. The owner in `Execute` and the exclusions.
6. Remove the chart check and the old cache files.

## Acceptance

Each a test, named for the property, with a supplied clock and injected write results.

**Who checks**

- An install whose channel is not `direct` makes no request, prints nothing and writes no cache.
- An install whose channel lookup fails makes no request.
- `dev`, `general.update-check: false` and `version` make no request.
- A config file that cannot be read, and one that does not parse, make no request.
- `kubetail completion bash`, run as the package builds run it, and cobra's `__complete` make no request.

**The cache**

- Two binaries of different versions sharing a home each see the offer their own version calls for: the newer one's fetch does not clear the older one's offer.
- A cached envelope that the reader's pairs do not verify offers nothing, and a fetch is due an hour after the last one tried, not before.
- A cached version edited by hand is never printed.
- A record with times and no envelope keeps its schedule.
- A missing cache directory is created; a missing, corrupt or other-schema cache is read as none.

**The fetch**

- Each row of the outcome table, in both orders where the two pairs differ.
- A verified standby completes the fetch when the current endpoint times out, and when it is absent.
- A stalled current endpoint fails at its deadline and the standby is still read.
- A tried fetch is tried again after an hour, not before, and keeps the cached envelope.
- A completed fetch is not repeated within 12 hours, where the cached envelope is absent or verifies with the reader's pairs.
- A completed fetch that names an older version than the cached one replaces it, and the notice stops naming the withdrawn version.
- A body over 64 KiB is refused, and at most 64 KiB and one byte of it are read.
- Two absent endpoints clear an offer cached before.
- An rc build is offered its final; a final is never offered a pre-release or an older version.
- The request carries no header that names the user, the machine or a cluster.

**Writes**

- A tried-time write that fails makes no request.
- A result write that fails before the wait ends leaves the tried time, prints no notice in that invocation, and the next fetch is due in an hour.
- A result write held past the wait leaves the notice to the cache as it stood, by a writer held on a channel and released on either side of the wait's end.
- An announced-time write that fails prints nothing.

**Starting and finishing**

- A command whose fetch does not answer returns within the one-second wait, and the request is cancelled.
- With an offer cached and the fetch stalled, the cached offer prints after the wait.
- With a cold cache and the fetch stalled, nothing prints.
- A command that returns an error cancels its request and prints nothing.

**The notice**

- The notice prints once for a version, then not again for 24 hours.
- A newer version prints at once.
- After 1.2, then 1.3, are announced, a return to 1.2 the same day prints nothing.
- The version printed is the version whose announced time was written.
- An offer whose last completed fetch is over 7 days old is not announced, and is again once a completed fetch verifies an offer newer than the binary.
- Nothing prints, and no announced time is written, when stderr is not a terminal.

**The chart**

- The update check never lists Helm releases.

## When it lands

- **`cli/CLAUDE.md`**: the update check's line in *Commands*, the config key in *Config*, and the seams line in *Tests*.
- **Root `CLAUDE.md`**: the release-tag bullet. Binaries released before this read `releases/latest` and parse `cli/v<semver>`, so the tag scheme and the repo's latest release stay a contract.
- **ADR** in `docs/adr/`: the CLI checks a signed manifest in the background and only notifies, with what the notice promises and what it leaves to the next fetch. It says which part of [release each component by its own tag](../../adr/2026-11-09-release-each-component-by-its-own-tag.md) it changes, the CLI's lookup of the latest release, and that the tag contract stands.
- Delete this spec and its row in the README.

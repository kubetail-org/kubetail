# Identify skipped shell startup files on Linux and macOS

## Goal

Find out whether Kubetail can tell the user which folder to grant when a login shell silently skips a startup script. For example, a profile can skip `~/work/shell/setup.sh`, continue setting PATH, and exit successfully. The prototype must preserve the returned PATH and identify the folder when a grant would help. [Issue #1928](https://github.com/kubetail-org/kubetail/issues/1928)

## Lookups to report

Warn only about a failed read or existence check that an eligible read-only folder grant could fix. Observe the shell and its descendants. Resolve relative lookups against the calling process’s working directory or directory handle. Apply these exclusions before checking the host filesystem or showing any path:

- Ignore protected paths under `Never` and Kubetail’s private directories, including accesses through aliases. A Docker init script under `~/.docker`, a guard for `~/.kube/config`, and protected history files are expected denials.
- Ignore checks of PATH directories and executable candidates looked up directly in them during command search. Use the search path in effect at lookup time, including changes made by the profile. A PATH entry does not exempt a whole subtree of sourced scripts.
- Ignore writes and shell-maintained caches. For Zsh, ignore lookup of a basename matching `.zcompdump*` directly in the home or effective ZDOTDIR. This suppresses a warning without granting cache access.

For the remaining lookups, warn only when the policy hid the target and the current user can actually access it outside the sandbox. A missing optional file, an OS permission failure, or a path the grant checker would refuse cannot produce an Add folder suggestion. Deduplicate eligible directories, cap their number, and show them only to the local user. Never log paths, file contents, environment values or raw shell output. Observing a lookup grants nothing.

## Tasks

1. **Done** (#1943). Build a fixture that runs the login shell under a restricted read policy. Record its PATH and the directories the prototype would report to Settings. The classifier is `loginshell.SkippedFolders`; the Linux fixture is `loginshell/observe_linux_test.go`.
2. **In progress** (#1943). Exercise the same fixture on stock Linux and macOS using the mechanisms below. Linux is done: seccomp user notification passes every acceptance case. macOS is not yet run.
3. **In progress** (#1943). Compare the results against the acceptance cases and record the limitations for review. Linux is compared; macOS waits on task 2.

There is no denied-lookup observer in the current command interface. On macOS, evaluate whether Seatbelt violation reports are available to an ordinary desktop process and can be attributed to this shell and its children in time. On Linux, a file omitted by bubblewrap can return ENOENT without a denial event. Evaluate whether seccomp user notification for open and stat lookups can coexist with the existing filter and supply the missing information. These are candidates to measure.

Deliver a per-platform result with the mechanism tried, required privileges, lookup and child-process coverage, how PATH probes were distinguished from source reads, and impact on the existing shell timeout.

## Acceptance cases

1. A shell suppresses stderr, skips an existing ungranted startup script, changes PATH elsewhere, and exits zero. The prototype returns the new PATH and the script’s folder together. A subsequent clean refresh clears the warning.
2. A profile touches Docker’s init script, kubeconfig, history, a private Kubetail path, a PATH search candidate, an absent optional file and a Zsh dump cache. The new PATH is accepted with no folder warning. Add the ungranted startup script to the same fixture and only its folder is reported.
3. Repeat a relevant lookup in a child process and relative to a directory handle. Record missing or ambiguous events as limitations. If either platform needs elevated privileges, misses actionable reads, or cannot distinguish routine probes reliably, report the limitation and bring a revised rollout proposal to review.

## When it lands

Record both platform results on the issue, including the exact fixtures, outcomes, and timing. The rollout spec uses those results to propose the behavior that can ship. Close out the prototype step on the work branch once its findings are recorded.

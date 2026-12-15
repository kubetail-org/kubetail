---
title: Start every process outside the sandbox disclaimed on macOS
date: 2026-12-10
scope: local-server
status: Accepted
---

# Start every process outside the sandbox disclaimed on macOS

## Context

macOS gates some of the user's data behind privacy permissions (TCC): Documents, Desktop,
Downloads, removable and network volumes, Full Disk Access, Automation. It charges a process to
its *responsible process*, which for anything the Local Server starts is the Kubetail app. A process
the Local Server starts outside the sandbox therefore holds every grant Kubetail holds, and its prompts
carry Kubetail's name. The login shell runs outside the sandbox at every launch
([ADR](2026-12-10-the-login-shell-runs-outside-the-sandbox.md)), so a line in `~/.zshrc` read
`~/Documents` with no prompt once the user had let Kubetail read it.

A parent can give that responsibility up when it starts a child: the private
`responsibility_spawnattrs_setdisclaim`, an attribute of `posix_spawn`. A disclaimed child is its
own responsible process, and its children are charged to it. Chromium and LLDB start helpers this
way. Go's `os/exec` cannot set it: it forks and execs.

Every start outside the sandbox but two already goes through `outside.Command`, which runs the
program under the forwarder, `kubetail-local-server outside-init`
([ADR](2026-12-10-start-every-process-outside-the-sandbox-through-one-function.md),
[ADR](2026-12-10-the-forwarder-of-a-command-outside-the-sandbox-lives-in-outside.md)). The two are
`open` in the browser opener and a kubeconfig's `exec` plugin, which client-go starts itself. The
Local Server calls C on macOS since #2229 ([ADR](2026-12-10-the-macos-local-server-calls-system-apis-through-cgo.md)).

## Decision

**The forwarder spawns a command outside the sandbox disclaimed.** On macOS `outside-init` starts
the command, and the holder that leads its group, with `posix_spawn` and the disclaim attribute
(`forkExecOutside` in `run/outside/disclaim_darwin.go`). The forwarder stays the parent and stays
charged to Kubetail, so its process group, pipes, wait and kill are unchanged. The spawn sets the
group and keeps only the descriptors it names (`POSIX_SPAWN_CLOEXEC_DEFAULT`). It leaves signal
dispositions as exec does, a caught signal at its default and an ignored one ignored, and sets the
mask the process started with, which a C constructor reads before the Go runtime changes it: what
Go's fork and exec give a child. A sandboxed run's forwarder, `sandbox-init`, still
forks and execs, so a sandboxed command stays charged to Kubetail and a folder granted in Kubetail
is read under Kubetail's grant.

**A kubeconfig's `exec` plugin runs through the Local Server's `outside-disclaim` subcommand.**
`restConfigFrom` rewrites the resolved config's `ExecProvider` to run the Local Server with
`outside-disclaim --carried <prefix> -- <command> <args…>` (`outside.WrapExecPlugin`), after
`fingerprint` has hashed the user's own values. The kubeconfig file is never touched, and
`restConfigFrom` is the one place the Local Server builds a client config. The command is cleaned with
`filepath.Clean`, as client-go cleans it, and looked up only when client-go runs it, as client-go
looks it up. client-go starts the Local Server with the plugin's `env` set, and the Local Server is
still charged to Kubetail, so no variable of it may act there: a `DYLD_` variable would load code
into a build without the hardened runtime, and a `PATH` would change the lookup. The rewrite
prefixes each name with the Local Server's carrier prefix, `KUBETAIL_DISCLAIM_<random>_`: random, so no
variable the Local Server inherits or a kubeconfig names is a carrier, and one per process, since
client-go keys its exec authenticators, and their cached credentials, on the config. The subcommand
looks the program up on its own `PATH`, the Local Server's, as client-go did, then decodes every
carrier at once and gives the program each under its own name, as client-go would have set it,
leaving every other variable as it is. Names are read as `os/exec` reads them, so one with `=`
reaches the plugin as client-go would write it. client-go sets `KUBERNETES_EXEC_INFO` for each run,
after the plugin's `env`, so the rewrite drops a kubeconfig's, and the subcommand never restores
one. It keeps the program's `argv[0]`, then calls `posix_spawn` with the disclaim attribute and
`POSIX_SPAWN_SETEXEC`, which replaces the Local Server with the program. The pid, descriptors and
directory stay, so client-go waits for and reads the plugin as before. `outside.Main` dispatches
it, before the environment scrub in `main`, and it does nothing but the spawn: no config, no
keyring, no logging of its arguments.

**The browser opener is spawned disclaimed by the Local Server itself.** On macOS `outside.OpenURL`
starts `/usr/bin/open`, by path since the Local Server's `PATH` is the login shell's, with the same
spawn, its standard streams on `/dev/null`, and reaps it once it exits. The connectors and the
app's URL opener call it; on Linux and Windows it is `browser.Open`. Not through `outside.Command`:
`open` hands the URL to LaunchServices and exits, and nothing of it needs to end with the Local Server.
`OpenURL` returns the spawn's own result and never waits for the opener, so one that could not
start is the sign-in's error, and one that stalls holds up nothing.

**The functions are weak imports from libSystem**, declared in the cgo file since they have no
header. A macOS without `responsibility_spawnattrs_setdisclaim` still loads the Local Server, and
refuses every start outside the sandbox rather than start one undisclaimed. macOS has had it
since 10.14, and the minimum is 15; CI's macOS tests fail on one without it. A darwin build
without cgo, which cannot make the call, refuses the same way.

**Tests read the answer from macOS.** `outsidetest.ResponsibleFor` calls the private
`responsibility_get_pid_responsible_for_pid`. Each site's test starts a program that writes its
pid, and requires that the program is its own responsible process, started by the forwarder,
and that the forwarder is charged as its starter is (`outsidetest.RequireDisclaimed`).
An unsigned test binary can read responsibility and triggers no prompt. A signed
build is checked by hand, since only it shows the prompt and the effect on a grant Kubetail holds.

**The app does not explain a prompt that names a program.** A disclaimed `zsh` that reads
`~/Documents` prompts as "zsh would like to access…". That is the prompt the user's terminal
shows, and the security model records it.

## Alternatives considered

- **A trampoline for every start**: a subcommand that each `outside.Command` start runs and that
  replaces itself with the program. It adds a process image between the forwarder and the program
  for no gain: the forwarder is already that process. The plugin path needs it only because
  client-go starts the process.
- **`posix_spawn` at each call site.** Each would rebuild the pipes, group, wait and kill that
  `exec.Cmd` and the forwarder give it.
- **Start the process undisclaimed when the call is missing, and log it.** It keeps the app
  working on a macOS that drops the call, but silently restores the risk this closes.
- **Leave `open` charged to Kubetail**, since LaunchServices starts the browser under its own
  responsibility. Whatever runs as `open` before it hands the URL over, a program of that name on
  the login shell's `PATH` included, would hold Kubetail's grants.

## Consequences

- A process outside the sandbox holds no grant of Kubetail's: a startup file, a command the user
  approved, an `az` or a credential plugin that touches a protected folder prompts under its own
  name.
- `posix_spawn` reports a program that cannot run as its error, as `ForkExec` did, so the
  forwarder's "cannot start" line is unchanged.
- A missing plugin is `outside-disclaim`'s line on stderr and exit 125, where client-go would have
  reported the command not found with the kubeconfig's install hint.
- The disclaim rests on private API. A macOS that changes it fails the macOS tests before a
  release ships.
- A new process outside the sandbox must start through `outside.Command`, or for a start the
  Local Server does not make, through `outside.WrapExecPlugin`, or a URL through `outside.OpenURL`.

## Revisit when

Apple offers a public way to start a process as its own responsible process, or Go's `os/exec`
gains one.

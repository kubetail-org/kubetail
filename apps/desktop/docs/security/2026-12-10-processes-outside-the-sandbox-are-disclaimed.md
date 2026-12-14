# Security record — Processes outside the sandbox are disclaimed, 10 December 2026

**Subject:** on macOS every process the Local Server starts outside the sandbox becomes its own
responsible process for privacy permissions (TCC), rather than one charged to Kubetail. The
decision is [ADR: start every process outside the sandbox disclaimed on
macOS](../../../../local-server/docs/adr/2026-12-10-start-every-process-outside-the-sandbox-disclaimed.md). It closes the
risk the [record of the login shell outside the
sandbox](2026-12-10-the-login-shell-runs-outside-the-sandbox.md) accepted. The living model is
[security-model.md](../security-model.md) (PROC-43).

## What changes

- **A process outside the sandbox holds none of Kubetail's grants.** The forwarder spawns the
  command with `posix_spawn` and the disclaim attribute, and stays charged to Kubetail itself
  (`TestTheForwardersCommandIsDisclaimed`). That covers the login shell, a command or background
  task outside the sandbox, `bash --version`, `az`, `gh`, `gcloud`, a `credential_process` and
  the account lookup, each pinned by its own test (`outsidetest.RequireDisclaimed`).
- **A kubeconfig `exec` plugin runs through the Local Server's `outside-disclaim` subcommand**, which
  replaces itself with the plugin, disclaimed, keeping its pid, environment, directory and
  descriptors (`TestAnExecPluginIsDisclaimed`,
  `TestTheDisclaimSubcommandBecomesTheProgramDisclaimed`). Its env rides inert through the
  Local Server, which is still Kubetail's, so a `DYLD_` variable loads nothing there
  (`TestAnExecPluginsEnvTakesNoEffectInTheServer`). They ride under a prefix random to each
  Local Server, so a variable it inherits or a kubeconfig names reaches the plugin as it was, and
  `KUBERNETES_EXEC_INFO` is the one client-go sets for each run, never the kubeconfig's
  (`TestTheCarrierPrefixIsRandomAndStable`,
  `TestTheDisclaimSubcommandGivesTheProgramItsOwnVariables`,
  `TestTheDisclaimSubcommandRefusesWhatItCannotStart`). It is looked up on the Local Server's `PATH`,
  after `filepath.Clean`, and runs with the variables its env sets, as client-go ran it
  (`TestAnExecPluginIsLookedUpOnTheServersPath`, `TestAnExecPluginsPathIsCleanedAsClientGoCleansIt`),
  and a signal its starter ignores stays ignored
  (`TestTheDisclaimSubcommandKeepsAnIgnoredSignal`). The connection key still hashes the user's
  own plugin (`TestRESTConfigKeysTheUsersOwnExecPlugin`).
- **The browser opener is spawned disclaimed**, as `/usr/bin/open` by path, never a program of
  that name on the login shell's `PATH` (`TestTheBrowserOpenerIsDisclaimed`). One that cannot
  start is the sign-in's error, and `OpenURL` never waits for it, so a stalled opener holds up no
  request (`TestABrowserOpenerThatCannotStartIsAnError`).
- **Its prompts name it.** A startup file that reads `~/Documents` prompts as the shell, not as
  Kubetail.

## What holds it

- A sandboxed command still forks and execs under its own forwarder, so it stays charged to
  Kubetail, and a folder the user grants in Kubetail is read under Kubetail's grant
  (`TestASandboxedCommandIsNotDisclaimed`).
- The disclaim call is a weak import. A macOS without it, and a darwin build without cgo, refuse
  every start outside the sandbox rather than start one undisclaimed.
- `outside-disclaim` is dispatched in `main` before the environment scrub, reads no config and logs nothing of its
  arguments.

## What remains

- A prompt names the program (`zsh`, `az`), and the app does not explain why a user who approved
  a command in Kubetail sees it.
- The functions are private API. CI's macOS tests read the answer from macOS on each run.

## Checked by hand

Pending, on macOS 15, 26 and 27:

- A command outside the sandbox and an `exec` plugin are each their own responsible process,
  `launchctl procinfo <pid>` showing it, so the forwarder's spawn and the subcommand's
  `POSIX_SPAWN_SETEXEC` both disclaim.
- On a signed build with Documents granted to Kubetail, a command run outside the sandbox that
  lists `~/Documents` prompts under the shell's name, not Kubetail's, and a sandboxed command with
  a grant on `~/Documents` reads it with no prompt.

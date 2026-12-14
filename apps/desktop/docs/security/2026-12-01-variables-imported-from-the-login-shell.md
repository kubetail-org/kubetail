# Security record — variables imported from the login shell, 1 December 2026

**Subject:** the Sandbox pane's *Import from shell* offers variables the user's login shell
exports, and adds the ones the user ticks to every cluster's variables for sandboxed commands
([the user's variables](2026-11-20-the-users-variables.md)). It is a new read of the login
shell: the launch's reads `PATH`, an allowlist and the provider keys alone
([the login shell in the sandbox](2026-10-04-the-login-shell-in-the-sandbox.md)). The living
model is [security-model.md](../security-model.md).

## What it widens

**The Local Server reads the shell's whole environment.** `loginshell.Environ` runs the account's
login shell with `/usr/bin/env -0` between two markers, each entry ended by a NUL, so a value
holding a newline cannot pass for another entry. A shell exports tokens as readily as editors
(`VAULT_TOKEN`, `OPENAI_API_KEY`), so the answer can hold secrets. They reach the Local Server's
memory for the request.

**What a sandboxed command may have reaches the webview, and what the user ticks reaches
`app.db`.** A credential among them too: the user decides what a command may have, as they do
when they type a variable. An imported variable is stored in the clear, as every variable is: any
sandboxed command can print it, and the model can read it unless `safe.Redact` knows its shape.

## What holds

- **The read is confined as the launch's is.** It runs in the sandbox, with the denied-always list
  read at each call, Kubetail's directories shut, its scratch the one place it writes and no
  network (`TestTheShellImportReadsInTheSandbox`). It is wired only in an app `main` starts
  (`RunLoginShell`), so no test runs its developer's shell. A home it cannot resolve to an
  absolute path, or a denied-always list it cannot build before the deadline, starts no shell:
  either would leave the home's own denials out, and the launch's read and Refresh PATH's
  refuse alike (`shellStart`: `TestShellStartNeedsAHome`,
  `TestShellStartGivesUpOnAStalledDenyList`, `TestTheShellImportNeedsAStart`,
  `TestTheLaunchNeedsAStart`, `TestRefreshPathNeedsAStart`). With no sandbox it does not run: on
  Linux and macOS without one, and on Windows, the query and the mutation are refused in the
  user's words (`TestTheShellImportNeedsASandbox`, `TestAnImportIsRefusedWithoutAShell`). Nushell
  is refused, since it runs no posix command, with a refusal that says so
  (`TestEnvironRefusesNushell`, `TestShellEnvErrNamesAnUnsupportedShell`).
- **Only what a sandboxed command may have is offered.** A name `envvars.Check` refuses for a
  sandboxed command (`LD_PRELOAD`, `BASH_ENV`, `AWS_*`, `GITHUB_TOKEN`, …) is never offered, nor
  a value that is not UTF-8, which the webview would show as other text than the one stored
  (`TestImportableOffersWhatCheckPasses`).
- **Every value is masked in the webview, and read only to be shown** (`MaskedValue`): in the
  dialog, the Sandbox pane and the Environment tab, one row at a time. No test tells a
  credential's value from another, so none is drawn in the clear by default. The mask has a fixed
  length. No list carries a value (`EnvVar` has none): the eye button reads one through
  `envVarValueGet` or `envVarShellValueGet`, on a client of its own with no cache (`uncachedQuery`), so no
  read joins another in flight, and Hide drops it, so the webview holds a value only while it is shown. The edit form reads its value
  when it opens and drops it when it closes. Each variable carries `updatedAt`, which every
  write moves: a value changed in another window reopens an open edit with the new value, so a
  save never sends a stale one, and hides a shown one (`TestAValueChangeMovesUpdatedAt`). A save
  is sent through the client, never `useMutation`, whose state would keep the value it sent.
- **The mutation takes names, never values.** It reads the shell again and writes a picked name
  only with the value the shell exports now, and only if it is still offered; any other name
  refuses the whole import and writes nothing (`TestImportWritesNothingCheckRefuses`). The value
  written is the one the shell exports at the import, never the preview's
  (`TestImportRereadsTheShellAfterThePreview`). A name given twice
  is written once, and a list longer than a scope can hold is refused before the shell runs
  (`TestImportTakesEachNameOnceAndBoundsTheList`). Code in the webview can call
  `envVarSet` with any value, as before; the import adds no way to write a value the shell does
  not hold.
- **A held name keeps its value.** A name every cluster's list holds is not offered, and an
  import that names it skips it (`TestAnImportedNameTheScopeHoldsKeepsItsValue`). An import is
  one transaction and stops at the scope's 100 variables, writing nothing
  (`TestAnImportPastAFullScopeWritesNothing`).
- **Stalled lookups are bounded.** Finding the account's shell stats files a dead network mount
  can hang past any cancel. The lookup runs through `sandbox.Bounded`, which leaves it behind at
  the deadline but holds one of its slots until it returns, so the user showing values or
  reopening the dialog cannot pile up blocked threads (`TestAStalledShellLookupHoldsItsSlot`).
- **A read that fails is no answer.** The closing marker follows `env -0` only when `env`
  succeeds, so an `env` that fails, or knows no `-0`, leaves the read unfinished and refused,
  never an empty or partial environment (`TestEnvironFailsWhenEnvFails`).
- **A committed import says so.** One whose list cannot be read back answers
  `KUBETAIL_SAVED_UNREAD`, which the dialog takes as done
  (`TestAnImportThatTookSaysSoWhenTheListFails`).
- **Values live for the request alone.** The Local Server stores, caches and logs no candidate. A shell
  that does not answer is refused with one of `loginshell`'s fixed reasons, which carry no value.
  The webview keeps no value in urql's cache and never writes one to disk. Each shell value shown
  runs the shell once more. Once an import is sent the dialog's read is paused, so the import's
  answer does not run the shell again.
- What Kubetail handed the shell (`HOME`, `LANG`, the agent sockets, `PATH`, …) and what a shell
  sets for itself (`PWD`, `SHLVL`, `_`) are left out (`TestEnvironLeavesOutWhatKubetailGaveTheShell`).

## Residual risk

A dropped value is not erased: JavaScript cannot overwrite a string, so its bytes stay in the
webview's memory until the engine reuses them. What reads that memory can read `app.db` too.

A credential the user ticks reaches every cluster's sandboxed commands, and through them the
model. Kubetail cannot tell a credential from another value, so it leaves the choice to the user,
as the Environment tab does. None is ticked by default, every value is masked until shown, and the
dialog says any command can print a variable. `safe.Redact` blanks command output that holds a
credential of a known shape, which an opaque one passes.

The read relies on `env -0`, which GNU coreutils and the BSD `env` of current macOS both print.
An `env` without it fails the read; nothing is offered.

The app's tests read through a stand-in for `Environ`, so they never run the account's own
shell; `loginshell`'s tests run `Environ` against fake shells.

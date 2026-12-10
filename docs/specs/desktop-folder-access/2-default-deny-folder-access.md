# Default-deny folder access in Kubetail Desktop

## Prototype result

[Step 1](https://github.com/kubetail-org/kubetail/issues/1928#issuecomment-7375110965) tested whether Kubetail could watch the login shell and name the startup files it failed to read.

- **Linux: it works, and Kubetail does not ship it.** A seccomp user-notification observer can name the folder holding a startup file the shell quietly skipped. Shipping it would put a seccomp supervisor in the sidecar.
- **macOS: not measured.** The only candidate is Seatbelt’s violation reports in the system log. It was never measured and may need an admin account.

**Decision: startup reads are static instead.** Kubetail decides the list of readable places before the shell starts. A read the policy hides is ignored, and the user grants the folder.

For example, a profile loads `~/work/shell/setup.sh` and that folder is not on the list. The shell skips the script as if it were missing. Kubetail does not detect this. The user adds `~/work/shell` in Settings and refreshes PATH.

## Goal

A sandboxed command can use its workspace and installed tools. To read a personal folder, it needs a grant from the user. A grant is the user’s permission for commands to use one folder.

The same starting rule applies when Kubetail runs a shell to discover its environment. Kubetail can enforce this without knowing who else has an account on the machine. [Issue #1928](https://github.com/kubetail-org/kubetail/issues/1928)

For example, Andres grants read access to `/Users/Shared/specs` for one chat.

| What a command in that chat tries to read | Result |
| --- | --- |
| A spec in `/Users/Shared/specs` that his Mac account can read | Allowed |
| `/Users/Shared/budgets` | Refused: selecting the specs folder gives no access to it |
| Bo’s home | Refused |
| Andres’s own notes | Refused |

A new chat needs its own grant unless Andres selected **Always**.

## Design

### Terms

| Term | Meaning |
| --- | --- |
| Login shell | The user’s shell, which Kubetail runs to discover PATH and the environment. It runs at Launch, on Refresh PATH and on Import from shell. |
| Startup files | The files a shell runs as it starts, such as `~/.zshrc` or `~/.bash_profile`. |
| Startup reads | The extra places the login shell may read so that its startup files load. |
| Chat grant | A folder grant that applies to one chat. |
| Always grant | A folder grant that applies to every chat. |
| Read-only, read-write | The two kinds of access a grant gives. |
| `System` | The policy every sandboxed run starts from. |
| System reads | The folders every run may read: the system folders such as `/usr`, the user’s toolchains and the shell’s folders. |
| `Never` | The denied-always list: paths no run may read, whatever is granted. Known credential files are on it. |
| `NoWrite` | The paths no write grant may reach. |
| Homes parent | The folder that holds the users’ homes: `/Users` on macOS, `/home` on Linux. |
| Resolved home | The user’s home folder after links are followed. |
| Canonical path | A path after links are followed, so two spellings of one folder compare equal. |

### The command policy

**Start with the existing command policy.** Keep what a command reads today:

- the workspace,
- the run’s private files,
- the system files needed to run programs,
- the specific toolchain and shell locations Kubetail already recognizes.

PATH follows these rules:

- A PATH entry imported from the shell can search a folder that is already readable. It opens nothing by itself: where its folder is not readable, a command finds no tool there.
- A folder the user explicitly adds to PATH goes through the existing grant checks.
- Linuxbrew needs its installation prefix, `/home/linuxbrew/.linuxbrew`.

`/Users/Shared` has no default read of its own. Today it is skipped when enumerating homes. Its contents continue to require a grant. For example, with no grant a command cannot read `/Users/Shared/specs/api.md`.

### Startup reads

Launch, Refresh PATH, and Import from shell run the shell through `app/userenv`, whose runs `shellexec`'s `confinedStart` confines. Today that shell can read `/` recursively. Replace that read with three things:

1. the command’s system and toolchain reads,
2. the startup inputs listed below,
3. eligible read-only Always grants.

Keep the denied-always list, Kubetail’s private files, the private scratch directory, and the network restrictions.

#### Which grants the login shell may read

| Grant | Read by the login shell? |
| --- | --- |
| Chat grant, read-only or read-write | Never. A chat grant never applies and cannot supply additional startup reads. |
| Read-write Always grant | No. It cannot supply additional startup reads. |
| Read-only Always grant | Yes, when it is eligible. |

A read-only Always grant is eligible only when it is safe against an overlapping write grant. A command that can write into the folder could rewrite the scripts the shell runs.

- Compare canonical paths in both directions against the effective writable grants. One folder containing the other is an overlap, whichever is the outer one.
- The effective writable grants include chat grants and write access retained by running commands.
- An overlap makes the read-only Always grant ineligible for startup.
- Explain the conflict in Settings.
- Coordinate shell startup and new writable runs so they cannot use the overlapping grants concurrently.
- Recheck eligibility on refresh.

For example, Andres has a read-only Always grant on `~/work/shell`.

| Other grant | Is `~/work/shell` read at startup? |
| --- | --- |
| None | Yes |
| Read-write chat grant on `~/work`, which contains it | No |
| Read-write Always grant on `~/work/shell/bin`, which is inside it | No |
| Read-write chat grant on `~/projects/api`, which does not overlap | Yes |
| A running command that still holds write access to `~/work` | No |

Changing a writable folder to read-only does not undo earlier edits. The user must trust the scripts they choose to load.

#### Launch order

Today the launch shell runs before the app opens `app.db`. The saved grants are in that database, so the order changes. In `build`'s stages (`internal/app/build.go`):

1. Keep the data-directory lock first.
2. Open the database.
3. Read and check the saved grants.
4. Launch the shell.
5. Apply the shell’s environment before initializing any environment consumer. Cloud settings, credential plugins and HTTP proxy clients are environment consumers.

Rules for step 3:

- Read the grants from that database with `foldergrants.StartupFolders`. The folder grants service is not built yet, so this is a function of its package.
- Check each grant as a stored grant (`foldercheck.CheckStored`) when the shell’s policy is built. A grant that fails, for example one that has become a link, is left out.
- These checks must work with an empty store.
- These checks must work without the PATH the shell is about to produce.

Keep database ownership and cleanup on startup failure.

#### Where the list of startup files comes from

- Use the startup entries in `sharedLists.NoWrite` as the source for the new policy.
- Factor them into named startup locations. Both the startup reader and write protection use them.
- Keep other write protections, including service definitions, separate.
- Only the shell performing startup gets these extra reads.
- Resolve existing files before launch.
- Preserve the shell’s own order and optional-file semantics.

#### A startup file that is a link

A startup file that is a link opens its target alone, file for file. The target’s folder stays closed.

For example, `~/.zshrc` links to `~/dotfiles/zshrc`:

| Path | Result |
| --- | --- |
| `~/dotfiles/zshrc` | Opens |
| Anything else in `~/dotfiles`, such as `~/dotfiles/aliases.zsh` | Stays closed |

The target passes the same checks as a grant. A link opens nothing when its target is:

- under `Never`,
- in Kubetail’s directories, or
- refused by the grant checker.

#### Startup inputs for each shell

| Shell | User startup inputs |
| --- | --- |
| Bash | Allow `~/.bash_profile`, `~/.bash_login`, and `~/.profile`. Interactive login Bash selects the first existing readable file in that order. Also allow `~/.bashrc` and `~/.bashrc.d/` for profiles that source them. |
| sh | Allow `~/.profile`. |
| Zsh | Under the effective `ZDOTDIR` (home by default), allow `.zshenv`, `.zprofile`, `.zshrc`, `.zlogin`, and `.zlogout`. Include those same named files under `~/.config/zsh` so a home `.zshenv` can select that directory itself. Keep the home’s `.zsh` and `.oh-my-zsh` startup helpers. |
| fish | Under the effective fish config directory, allow `config.fish`, `conf.d/`, `functions/`, `completions/`, `fish_variables`, and `fish_plugins`. Keep the existing write protection on the fish config directory. |
| Nushell | Under the effective nushell config directory, allow `env.nu`, `config.nu`, `login.nu`, `autoload/`, and `vendor/autoload/`. Keep the existing write protection on the nushell config directory. |

#### A config directory that has moved

`ZDOTDIR` moves Zsh’s startup files. `XDG_CONFIG_HOME` moves the config directories of fish and Nushell.

Where each config directory is:

| Shell | Config directory |
| --- | --- |
| fish | Under the login environment’s absolute `XDG_CONFIG_HOME`, when the installed shell supports it. Default: `~/.config/fish`. |
| Nushell | Under the login environment’s absolute `XDG_CONFIG_HOME`, when the installed shell supports it. Default: `~/.config/nushell` on Linux and `~/Library/Application Support/nushell` on macOS. |

Pass validated incoming `ZDOTDIR` and `XDG_CONFIG_HOME` to the launch, refresh and import shells. Today the scrubbed environment omits both.

Apply write protection to relocated startup code as well.

A redirect is a variable that points startup at another directory. What it opens depends on where it points and where it was set:

| Redirect | What opens |
| --- | --- |
| Inside the user’s resolved home | Only the named entries. |
| Outside the user’s resolved home, such as into another person’s home | Nothing new. The files load only where a System read or an explicit read-only Always grant already covers them. |
| Computed inside a profile | Only what fits an existing read or a read-only Always grant. |

Never grant an entire config root from an environment value.

Examples:

| Setting | Result |
| --- | --- |
| `ZDOTDIR=~/.zsh-config` in the incoming environment | `~/.zsh-config/.zshrc` and the other four named files open. Other files in `~/.zsh-config` stay closed. |
| `XDG_CONFIG_HOME=~/.config` | `~/.config/fish/config.fish` opens for fish. `~/.config` as a whole does not open. |
| `XDG_CONFIG_HOME=/home/company/bo/config` for Alice | Nothing opens until Alice adds a read-only Always grant. |
| `ZDOTDIR=/opt/zsh` | The files load with no grant: `/opt` is a System read. |
| A home `.zshenv` sets `ZDOTDIR=~/.config/zsh` | It fits an existing read: the named files under `~/.config/zsh` are startup inputs. |
| A home `.zshenv` sets `ZDOTDIR=~/dotfiles/zsh` | The files there load only after a read-only Always grant covers them. |

#### Files that load toolchains

The toolchain locations every run reads already hold nvm, asdf, pyenv, mise and SDKMAN’s candidates. The startup reads add only the files that load them.

- **direnv**: allow the existing direnv config location.
- **Cargo**: allow the specific startup file `~/.cargo/env`.
- **SDKMAN**: include its initialization script and the SDKMAN helper scripts it loads under `~/.sdkman/bin`, `src`, and `ext`. Exercise a real initialization fixture to establish any additional required files.

Anything else needs a read-only Always grant:

- a custom conda installation such as `~/miniconda3`,
- a project’s direnv source,
- another indirectly sourced folder.

For example, a profile can load `~/work/shell/setup.sh` after the user grants `~/work/shell`.

A grant to load scripts does not authorize a run to rewrite startup code that the host executes.

### When startup needs another folder

Kubetail does not watch what the shell looks up.

- A read the policy hides fails as a missing optional file does.
- The shell’s result is accepted as before, with the usual PATH filtering.
- A skipped read alone never triggers fallback.
- A timeout, a failed launch and invalid shell output keep their existing handling.

For example, `~/.zshrc` runs `source ~/work/shell/setup.sh` and `~/work/shell` is not granted. Zsh reports the script as missing and carries on. Kubetail accepts the PATH the shell prints. It lacks whatever `setup.sh` would have added.

#### The Settings group and note

Settings draws the startup reads as a group of their own, beside the system, toolchain and shell reads.

Under the group it says: “Shell startup reads only these places. If your startup files load scripts from another folder, add it read-only for Always, then refresh PATH.”

Its Add folder action makes a read-only Always grant through the existing grant checks. Import from shell shows the same note.

#### Suggested folders

Before launch, Kubetail knows where each startup file links. When a target lies outside the startup reads, Settings suggests the target’s folder, such as `~/dotfiles`, with Add folder.

- A suggestion is checked as a read-only Always grant before it is shown.
- It is never granted without the user’s click.
- It is shown only to the local user.
- A suggestion already granted is not shown.
- Nothing logs a path, a file’s contents, an environment value or shell output.

| Case | Suggestion |
| --- | --- |
| `~/.zshrc` links to `~/dotfiles/zshrc` | `~/dotfiles`, with Add folder |
| The same link, after the user has granted `~/dotfiles` | None |
| `~/.zshrc` links to a target under `Never` or in Kubetail’s directories | None |
| A profile sources `~/work/shell/setup.sh` and no startup file links there | None: only the note |

#### The read contract

The startup reads and the suggestions are two new fields of an existing read: state family, value kind, state watch.

In the sidecar they are `Sandbox.HomeReads` and `Sandbox.LinkFolders` over `shellfiles.ForShell`, beside `Sandbox.System`: `System.Reads` adds up to what every run reads, and only the login shell reads its startup files.

In GraphQL they are `SandboxReads.startup` and `SandboxReads.startupSuggestions` on `sandboxReadsStateWatch`.

In the webview they are in `useSandboxReads`.

A grant or revocation changes both fields. So the watch sends again on `appdb.FolderGrantsKey("")` as well as on the PATH.

### Profile snapshot

The profile snapshot is the bash tool’s capture of the user’s shell profile, taken by running the login shell. Only commands outside the sandbox consume it.

Keep the deliberate SBX-27 exception for this snapshot. It has a read policy of its own:

- It can include the user’s resolved home, including credential files there.
- It can include the system and toolchain inputs.
- It can include eligible read-only Always grants.
- Kubetail’s private files stay closed.
- Writes stay in scratch.
- The network stays closed.

Remove the recursive read of `/`.

Never reuse the snapshot or its broader home read for PATH discovery, imports, probes, or sandboxed chat commands.

**The unusual-home exception.** If the resolved home is the homes parent itself or an ancestor of it, omit that recursive home read and use the named startup inputs. Reading every account through that exception would defeat isolation. For example, an account whose home is `/home` or `/` gets no recursive home read: the snapshot would otherwise read `/home/bo` too. Record this unusual-home compatibility change.

### Folder grants and automatic paths

#### Paths Kubetail discovers by itself

These rules cover each automatically discovered toolchain, shell, startup or imported PATH location.

- Resolve the target and compare it as a file.
- Under the homes parent, accept only two kinds of location:
  - an approved location inside the user’s resolved home,
  - an explicitly named platform tool prefix (Linuxbrew’s installation).
- Reject a discovered directory that contains the homes parent.
- Reject a discovered directory that is the user’s home or contains it.
- When the home equals the homes parent, allow only the named startup and tool entries there. A link into another subtree cannot qualify by sharing that parent.
- Apply the checks to the final directory the policy would expose, including any parent inferred from a shell binary.
- Apply them again on refresh.
- User-typed PATH additions use the explicit grant path.
- Cover system reads that can reach the same files by another mount or spelling.

Examples for Alice, whose home is `/home/company/alice`:

| Discovered location | Result |
| --- | --- |
| A recognized tool location inside `/home/company/alice` | Accepted |
| `/home/linuxbrew/.linuxbrew` | Accepted: the named platform tool prefix |
| A recognized tool location that is a link to a folder in `/home/company/bo` | Rejected: the target is compared, not the link |
| `/home`, or any folder that contains it | Rejected: it contains the homes parent |
| `/home/company` | Rejected: it contains her home |
| `/home/company/alice` | Rejected: it is her whole home |

An example of another spelling: on macOS `/Users/bo` and `/System/Volumes/Data/Users/bo` are the same folder. macOS calls this link a firmlink. The system read of `/System` must not open Bo’s files through the second spelling.

#### Folders the user grants

Refuse explicit grants of:

- the homes parent,
- any proper ancestor of the user’s resolved home inside that parent.

For Alice at `/home/company/alice`:

| Folder she selects | Result |
| --- | --- |
| `/home` | Refused: the homes parent |
| `/home/company` | Refused: an ancestor of her home inside the homes parent |
| `/home/company/bo/specs` | Allowed |

A grant to any other permitted directory is recursive, even if it contains another person’s files. Without enumerating accounts, Kubetail cannot tell whether an arbitrary shared directory contains a home. The OS checks every read. So in `/home/company/bo/specs`, a file that Alice’s account has no permission to read stays unreadable.

Recheck saved grants, including chat and PATH grants, with the same rules as new ones, and let users remove rejected entries. A saved grant for the homes parent must stop applying and remain removable.

For example, an existing install has a saved Always grant on `/Users`. After the update, commands no longer read through it. Settings still lists it so the user can remove it.

#### The wide-folder warning

**Keep the wide-folder warning.**

- A user can explicitly grant read access to their home.
- Known credential files stay protected, but a secret at another location could become readable.
- Settings should still explain that consequence before the grant.
- Keep the existing restrictions on writes to the home.
- Keep the existing restrictions on writes to code that runs outside the sandbox.
- Saved grants get the same warning and restrictions when they are rechecked.

## Build order

1. **In progress** ([#1945](https://github.com/kubetail-org/kubetail/pull/1945), [#1946](https://github.com/kubetail-org/kubetail/pull/1946), [#1947](https://github.com/kubetail-org/kubetail/pull/1947)). The narrower shell policy.
   - Implement the startup reads, link targets, eligible grants, launch order, and the Settings group, note and suggestions.
   - Verify the startup table with the actual shells.
   - Test first launch, an empty store, refresh after revocation, and startup failure cleanup.
   - Give the snapshot its SBX-27 policy and check probes against the command defaults.
   - Run the macOS firmlink case on the base revision and against the narrower policy before removing home exclusions.
2. **Planned** ([#1948](https://github.com/kubetail-org/kubetail/pull/1948)). Remove home enumeration.
   - Do it after the narrower shell policy passes on Linux and macOS, in a subsequent implementation PR.
   - Revalidate saved grants and check Settings, file tools and sandboxed commands against the same rules.
   - Retain timeouts for disk operations that can stall.
   - [PR #1892](https://github.com/kubetail-org/kubetail/pull/1892) closed without merging.
3. **Planned** ([#1949](https://github.com/kubetail-org/kubetail/pull/1949)). Run the full acceptance cases with bubblewrap and Seatbelt, including grants to a shared folder on a machine whose homes parent cannot be listed.

## Proposed rollout acceptance cases

**No grants**

- An ordinary command and a startup script run by `confinedStart` can use a recognized tool.
- Neither can read a test file in the user’s project, which is a folder outside the workspace, or in a sibling home, even when the OS permits the read.

**A chat grant for the specs folder**

- The command and file tools can read a spec.
- A sibling folder stays closed.
- An OS-denied file stays unreadable.
- A second chat and the login shell gain no access from that grant.

**Grants at startup**

- A standard startup file can load a custom script under a read-only Always grant on first launch.
- A read-write Always grant alone cannot load it.
- An overlapping writable chat grant makes that startup read ineligible in either grant order, including while an earlier command retains write access.
- Confirm an environment consumer sees the value produced by the launch shell.
- After revocation, the next refresh cannot read it.
- Launch, refresh, and import cannot read a known credential through a parent grant.
- The snapshot can read a fixture at `~/.kube/config` for an ordinary home.
- Prove that only an outside-sandbox command consumes its result.

**A homes parent that cannot be listed**

- On Linux, take a user who can traverse `/home` but cannot list it (mode `0711`). The user can start a command, run the probe, and use a known, explicitly granted path.
- A sibling home created after Settings opens stays closed without a restart.

**Unusual homes**

- Check nested homes such as `/home/company/alice`, homes outside the usual parent, linked homes, and a home equal to the homes parent.
- Check a link from a recognized tool location into an unrelated home.
- Only the intended files and tool locations open.

**Refused and wide grants**

- Refuse both a new and a previously saved grant of the homes parent.
- A grant of the user’s own home still draws the wide warning when permitted.
- Existing credential, private-data, closed-folder, and write protections still apply.

**Bash and the toolchain loaders**

- Bash with all three login files present sees the first one.
- Remove each in turn and verify the fallback order.
- Confirm that a login profile can source Cargo, SDKMAN, and a fragment under `~/.bashrc.d`.
- Exercise Oh My Zsh, direnv, and the conda grant with fixtures that contribute a recognizable PATH entry.

**Moved config directories**

- Set `ZDOTDIR` before startup.
- Test a relocation to `~/.config/zsh` from inside `.zshenv` without a grant.
- Set `XDG_CONFIG_HOME` for fish and Nushell.
- Verify the correct files actually execute on each platform.
- An ungranted redirect is skipped and the shell’s new PATH is still accepted after a zero exit.
- Granting the folder from Settings and refreshing PATH loads it.

**Links and suggestions**

- `~/.zshrc` links to `~/dotfiles/zshrc`, which sources `~/dotfiles/aliases.zsh`. The linked file loads on first launch and the helper does not.
- Settings suggests `~/dotfiles`. Adding it and refreshing PATH loads the helper.
- A link whose target is under `Never` or Kubetail’s directories loads nothing and suggests nothing.
- A profile that sources `~/work/shell/setup.sh` from no link gets no suggestion, only the note. It loads the script once the user adds `~/work/shell`.

**macOS, two spellings of one home**

- Try the sibling’s file through both `/Users/bo` and `/System/Volumes/Data/Users/bo` from real Seatbelt processes, including the snapshot.
- Run this on the base revision too.
- If the existing `/System` read exposes that file, narrow or mask the data-volume alias before removing any old protection.
- Verify an explicit grant reaches only its intended subtree through either spelling.

## When it lands

- Record the change to other-home grants and shell startup in a desktop ADR and security record.
- Supersede the affected decisions in [the login-shell ADR](../../../apps/desktop/docs/adr/2026-10-04-the-login-shell-runs-in-the-sandbox.md).
- Update the path-grant and login-shell records and the desktop security model, including SBX-3, SBX-27, PROC-40 and CMD-92.
- Record the snapshot’s consumer, its narrower filesystem scope, and the unusual-home exception.
- Document the startup inputs, link and redirect rules, the suggestions and their read contract.
- Update the [run guide](../../../apps/desktop/sidecar/internal/run/CLAUDE.md), the [sidecar guide](../../../apps/desktop/sidecar/CLAUDE.md), and the Settings text that currently says other users’ homes are never readable.
- Delete this spec in the implementation PR that lands the work.

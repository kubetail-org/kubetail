# internal/run — what confines one run

Leaves that know no tool and no record: the start outside the sandbox, the login shell, run
folders, the session, the sandbox, permissions, the cluster proxy and each cloud platform's
proxy. A tool imports these; none imports a tool.
Posture and the tests that pin it: [`docs/security-model.md`](../../../apps/desktop/docs/security-model.md).

## A process outside the sandbox (`outside`)

**A process outside the sandbox starts through `outside.Command`, one inside it through
`Sandbox.Command`**, a URL through `outside.OpenURL`. On Unix its forwarder
(`outside-init`) starts it in a group that dies with Local-Server while the
forwarder lives. **On Windows Local-Server joins a Job Object at start** (`JoinJobObject`), so
every child dies with it but the URL's opener, which breaks away. Only `main` and a test's
starter call it, never a test binary itself. →
[ADR](../../docs/adr/2026-12-28-on-windows-local-server-joins-a-job-object-of-its-own.md)
**Stop it by its `Cmd`** (`Stop`,
`Kill`), never by pid; start and wait through `Cmd`, not exec. `ExitedFirst` says whether the
command had exited when its forwarder took a stop. A caller replacing
`SysProcAttr` keeps `Setpgid` or `Setsid`, `Dir` unset. Its test binary runs `outside.Main`
in `TestMain`; each site has an `outsidetest` kill test, and a `RequireDisclaimed` one on macOS. →
[ADR](../../docs/adr/2026-12-10-start-every-process-outside-the-sandbox-through-one-function.md),
[ADR](../../docs/adr/2026-12-10-the-forwarder-of-a-command-outside-the-sandbox-lives-in-outside.md)
**On macOS the forwarder spawns it disclaimed**: it holds no privacy grant of Kubetail's;
one Local-Server does not start (client-go's `exec` plugin) runs through `outside.WrapExecPlugin`
(`outside-disclaim`). →
[ADR](../../docs/adr/2026-12-10-start-every-process-outside-the-sandbox-disclaimed.md)

## The user's shell (`shellread`, `app/userenv`)

`app.New` runs the user's login shell once per launch, **outside the sandbox**, with the access
the user's terminal gives the same files (macOS and Linux, with or without a sandbox; never on
Windows), and again on Refresh PATH, which sets the sandbox's `PATH` and needs a sandbox. Its
`Env` is set process-wide on macOS; its `Keys` are never set on the process. The shell is the account record's (`accountShell`), never `$SHELL`. **Where runs are sandboxed, only a shell `sandbox.TrustedShell` passes runs outside**, the bash tool's at each launch: a system binary the user cannot write. So the probe comes first. Any other gives way to the system's own → [ADR](../../docs/adr/2026-12-30-judge-a-shell-only-where-runs-are-sandboxed.md). The environment is scrubbed and `PATH` starts at
`DefaultPath`. **`app/userenv` reads the user's environment** (`Resolve`, `Environ`) through
**`shellread.Read`**; `tools/bash` takes its snapshot through it too. Each asks for an answer, never
a command. Each run starts through `outside.Command`, in the home. → [ADR: the login shell runs outside the sandbox](../../docs/adr/2026-12-10-the-login-shell-runs-outside-the-sandbox.md),
[security record](../../../apps/desktop/docs/security/2026-12-10-the-login-shell-runs-outside-the-sandbox.md).
**`Environ`** is the one read of the whole environment, for *Import from shell* alone: `env -0`
between markers, never logged, never set on the process →
[record](../../../apps/desktop/docs/security/2026-12-01-variables-imported-from-the-login-shell.md).

**The allowlist (`imported`) is the security boundary**; adding a row is a security change, since
credential plugins inherit it. No wildcards, no secrets (`TestImportedIsExactlyTheAllowlist`).
Nothing from a kubeconfig, cluster data or the socket may reach the shell's command. → [ADR:
shell-environment allowlist](../../docs/adr/2026-09-07-shell-environment-allowlist.md).

Traps (→ [ADR: the login shell is read by markers](../../docs/adr/2026-10-17-the-login-shell-is-read-by-markers-in-a-session-of-its-own.md)):
run it in a **session**, not a process group; the marker starts with a letter and the separator is
`\000`; stop at the last marker, never EOF; keep each value byte for byte; follow `printenv` with
`|| true`. Any failure keeps the inherited environment, logs one fixed reason and never a value,
and surfaces as `sandboxPathFaultGet`.

## Run folders (`rundir`)

**One lock and one sweep** cover `tools/bash`'s run folders: `heldLocks` is held here alone.

## The session (`session`)

**A `session.Session` is one agent run's policy**, a leaf a proxy imports, never the reverse. Its
`Policy`, `Sandbox` and `Folders` are live readers: a failed `Sandbox` read refuses the command;
`Folders` is read only through `GrantedFolders`, none outside the sandbox, or `SandboxedFolders`, a
command's approved in it, and a failed read is an error, never none. What a
kind may do is the boundary's, never the session's. **`session.Narrow`** makes the session of a
subagent's own run a subagent's (any other kind keeps its own): it hands on each field or tightens it,
never widens it. A new field gets its line in `TestNarrowKeepsTheParentsIdentity`.

## Folder grants (`foldercheck`)

**Every rule a folder grant is judged by, and how grants overlap**; stateless, it imports `sandbox`
and `realpath` alone. `Check` (a new grant) and `CheckStored` (a stored one: `moved` where `Check`
says `link` or `spelling`) run syntax, resolve, the read rules, then for `Write` the write rules.
A refusal is a `Refusal` naming a `Rule` constant (`TestCheckRefusesEachRule`). **A grant is
its canonical path, compared with the boundaries as files**, never by text. **`Set` is the overlap
rule**: `Covering` (the file tools) is the deepest folder, a read-write one first, unless the boundaries
shut the path; `Policy` (Bash) is one rule per folder, the wider access, none under a `Write`.
`session.Folder` is `Folder`; `Access` is spelled as `folder_grants.access` stores it.

## The sandbox (`sandbox`)

→ [Bash runs in a sandbox](../../../apps/desktop/docs/security/2026-09-28-bash-runs-in-a-sandbox.md).

- **`Probe(ctx)`** answers a `*Sandbox` (nil for none) and a `Status`, or `ctx`'s error: a probe cut
  short is no verdict.
- **`(*Sandbox).Command(ctx, Run)` fails rather than narrows or widens**: a run failing `Run.check`
  (its `Policy.Check`, or an `Env` entry `Unpassable` matches) or one its platform cannot enforce is
  an error the model reads.
- **Windows has none**: `Probe` answers none, `Command` errors →
  [ADR](../../docs/adr/2026-09-28-native-windows-has-no-sandbox.md).

**A `Policy` is everything enforced for a run** (`policy.go`):

- **`Files`**: **the deepest rule wins; a tie goes to the narrower** (Deny, Read, Write). **Nothing
  may sit beneath a Write rule** (a run can rename what it writes). An uncovered path is off limits.
- **`Always`**: `Deny` and `Kubetail` (Kubetail's directories, where only the run's own paths open).
  **No Files rule opens an Always path**, so a Read of `~` never exposes `~/.ssh`.
- **`Network`**: at most one `Relay` (loopback port → Unix socket outside), `Internet`, and a
  `Resolver` (Linux only). The zero value is no network.
- **`Limits`**: `MemoryBytes` is Linux only; processes are counted over
  `Sandbox.CountedProcesses()` plus `forwarderTasks` → [ADR: process limits are set inside the
  run](../../docs/adr/2026-10-02-process-limits-are-set-inside-the-run.md).

**`Check`** refuses, among others, anything beneath a Write, a run's own path that is a link, a rule
the kernel cannot name, a folder named two ways and a memory or process limit with no open-files
limit. **Two paths compare as files** (`lib/realpath`); text tells only inside one compiled policy.
Both platforms compile one merged list (`Policy.rules`), last match winning, own paths last. →
[ADR](../../docs/adr/2026-11-22-paths-are-compared-as-files.md).

**`neverEnv` (`env.go`) is the one list of variables that may never pass.** **`Run.check` passes one
only as a placeholder** (`placeholders.go`): an exact name holding the value AWS's mount writes, so a
real key fails the run → [the sandbox's own
environment](../../../apps/desktop/docs/security/2026-10-02-the-sandboxs-own-environment.md).

**The boundaries are Kubetail's lists** (`lists*.go`); `NoWrite` is the home, which a read grant may name
and a read-write one may not. **Adding a location is a security change**: every run reads it. The
boundaries open no `PATH` entry. **`Never` names no other user's home** and lists no folder: a
grant there reads what the system lets the user read → [ADR](../../docs/adr/2026-12-10-let-a-folder-grant-open-what-it-names.md).
`Sandbox.System` never reads a broad folder (`/`, the home, an app-data
folder) through a link. **`System.Reads` is its Read rules in the groups
Settings draws**, built in the same pass, never from a second list, less what compiling drops
(`enforced`); `Files` keeps those, since the grant checks cache it. Whoever drops Kubetail's
directories from `Files` with `Outside` drops them from `Reads` too. `FixedMount(p)` is what no
grant may name. A stalled mount can hang building a probe's policy or a command: both are
`bounded`, as `userenv`'s lookup of the shell, `shellread`'s start and `tools/bash`'s run folders are, all in one pool of slots; a direct `System` or `Never` is not. A test
that strands one waits on `boundedCalls`.
→ [ADR: the sandbox's boundaries are Kubetail's
lists](../../docs/adr/2026-10-02-the-sandboxs-zones-are-kubetails-lists.md),
[path grants](../../../apps/desktop/docs/security/2026-10-04-path-grants.md).

**`SearchFolder` (`search.go`) is the one rule for a folder a run's `PATH` may search**; the settings
filter and the per-run check both call it.

**On Linux it is bubblewrap** (`sandbox_linux.go`): the system's bwrap first, then Kubetail's own
beside the executable, never off `PATH` → [ADR: Kubetail ships its own
bwrap](../../../apps/desktop/docs/adr/2026-09-28-kubetail-ships-its-own-bwrap.md). Each probe runs in its own
process group, killed whole at the bound. `Command` refuses a rule that would replace a fixed mount
(`/tmp`, `/dev`, `/proc`). Mount order matters; see `mounter`. `/run` and `/var` are never mounted whole, only the System folders in them.
**A run with `Internet` starts under `pasta`** as the user holding no capability; the probe reads no
route, so Kubetail started offline still offers network → [ADR: Kubetail ships its own
pasta](../../../apps/desktop/docs/adr/2026-10-04-kubetail-ships-its-own-pasta.md).

**On macOS it is Seatbelt** (`sandbox_darwin.go`, `profile_darwin.sb`). A probe that times out keeps
the sandbox. `Port` binds a loopback port and answers its listener, which the run hands the
forwarder (`--listener`); the caller closes its copy once the command starts →
[ADR](../../docs/adr/2026-09-28-a-sandboxed-forwarder-holds-a-loopback-port-on-macos.md),
[ADR](../../docs/adr/2026-12-05-the-local-server-binds-a-macos-runs-port-and-hands-its-forwarder-the-listener.md).
**Every path is a `-D` parameter, never profile text** (a path can hold `"` or `)`), and resolved
first. **`Command` starts the run in its own session (`Setsid`); a caller replacing `SysProcAttr`
must keep it** → [ADR](../../docs/adr/2026-10-13-a-macos-run-leads-its-own-session-so-no-run-reads-another-processs-launch-strings.md).
The profile refuses `setsid`/`setpgid` →
[ADR](../../docs/adr/2026-09-28-a-macos-run-keeps-its-group-by-refusing-setsid.md). Fixed file
rules come after the merged rules so no policy undoes them; `/dev/tty` is never readable. A run with
`Internet` has IPv4 alone → [record](../../../apps/desktop/docs/security/2026-10-04-a-macos-run-with-the-internet-has-ipv4-only.md).
`refusedServices` lists what no profile names.

**`sandbox-confine` sets the limits and confines the shell** (`confineMain`), between the
forwarder and the shell, so limits never hold the forwarder. On Linux it installs the seccomp filter
(`seccomp_linux.go`, classic BPF, no cgo) on every thread with `no_new_privs`, then sets limits,
clamped to existing hard limits. CI's `Check · AppArmor profiles` runs the `TestTheFilter*`,
`TestTheShell*` and `TestConfine*` tests on both architectures on every pull request, picking them
by name. **Under `--memory` or `--processes` it execs through a raw `execve` with allocation done
first** (`execLimited`): an allocation past `RLIMIT_AS` crashes the runtime.

**The forwarder is `kubetail-local-server sandbox-init`** (`forward.go`), reached through `sandbox.Main`
before `main` reads a flag; `ForwarderArgs` writes its command line. On Linux a
run with the internet starts as `sandbox-pasta` (`pasta_linux.go`), which keeps pasta's own output out
of the run's and hands the run's stderr to `sandbox-init` on stdin. The forwarder relays its one
port to the socket, reaps as PID 1, and checks nothing (every check is the proxy's). **It catches
and drops `SIGTERM`/`SIGINT`/`SIGHUP` with `signal.Notify`, never `signal.Ignore`**: an ignored
signal stays ignored across `exec`. Its own failures, and `sandbox-confine`'s, exit 125 with one
`sandbox-init:`/`sandbox-confine:` line; the line is what tells them from a command's 125.

**Every run ends with Local-Server, however it dies.** `Probe` makes one pipe, the lifeline; the
`Sandbox` holds its write end as a bare descriptor (no finalizer closes it, only the process's end)
and never writes to it. Each run inherits the read end on fd 3, and `--lifeline 3` tells the
forwarder, which marks it close-on-exec and, at EOF, kills its process group and exits
(`watchLifeline`); on macOS a process that left the group through `posix_spawn` survives. On Linux
a run with the internet hands it to `sandbox-pasta` instead, since pasta closes every descriptor it
did not open; at EOF it kills its group, pasta and pasta's setup child with it. `Command` starts
every run in a session of its own on both platforms, so that kill reaches nothing of Local-Server's.
A failed or cancelled probe closes the pipe; `Close` closes a probed `Sandbox`'s, ending its runs,
once, and `Command` refuses after it: the runtime holds it as a part, and **a test that probes
registers it as cleanup** (`closing`, `confining`).

**Tests.** A test binary that starts the chain calls `sandbox.Main` from its `TestMain`, or it runs
its own suite inside the probe; each helper branch exits by `testutil.ExitHelper`. A test needing a
sandbox calls `testutil.RequireSandbox` (fails under `KUBETAIL_REQUIRE_SANDBOX=1`, which CI sets).
**No test writes inside the module** (Go's test cache keys on it); fixtures go under
`testutil.GrantableDir`. `app`'s `startE2E` runs a chat through the real sandbox.

## Permissions (`permissions`)

**`internal/run/permissions` is the decision** over one classified `Action`. Its `Scope`'s first
segment is the account (a cluster's id, a cloud account); `""` is an account the classifier cannot
trust.

- **`Policy.Authorize` takes the first of**: the boundary's `Never`, a `Deny` rule, the mode's deny,
  an `Ask` rule, the limit `Once`, an `Allow` rule, the mode's allow, else ask (`Grantable` unless a
  dry run or a rule it cannot store). `boundary` is Kubetail's table by principal and level (`Free`,
  `Scoped`: free when `Confined`, `Once`, `Never`); `Once` and an empty scope raise the limit to
  `Once`. `modes` is the default effect per mode and level. A principal that does not ask (`asks`)
  is denied what would ask; a subagent takes the stricter of its verdict and the chat's.
  **Order-independent**; rule order picks the reason alone. Every principal and mode has every
  level.
- **A rule** names a level, a principal and a target (or `*`), and patterns: `Service` and
  `Operation` by `Match`, `Scope` and `Resource` by `MatchPath` (`*` never crosses `/`, `*` alone is
  anything, a last `**` is that and below). No empty pattern is a wildcard; `Service` `""` is the
  core group. A deny or ask matches the levels its own `Covers` (`write` covers `destructive` and
  `access-control`), and a scope below a `Spans` action's; an allow its own level and scope, all
  below for `Spans`. **Every pattern Kubetail writes from a value goes through `Literal`.**
- `GrantRule` (the level in the scope as a literal, and below it for `Spans`, for every principal;
  a one-segment scope names its service and resource too) and `CommandRule` (also the operation) are
  an answer's rules. `Refused` and `RefusedData` stand in for rules Kubetail could not read.
  `Rule.Line(account)` is the rule in words; keep its quoting, so ` / ` outside quotes separates
  segments. A folder grant is no rule.

**`kubeproxy/classify.go` classifies a request**: scope `<cluster id>[/<namespace>]`, a Namespace
object at cluster scope and `Once`; `reach` is `classifyRefusal`'s (the handler still refuses it);
`destructive` the list `AlwaysAsks` words, a replica write `keepsReplicas` cannot read as plain
included; `access-control` RBAC, admission and a CSR's approval, `Confined` in a namespace;
`data-read` a `GET` of core `secrets` not metadata only, `Spans` in no namespace; a dry run on a group
version in `honorsDryRun` is `read`. A write `builtin` lacks in a built-in group, or a custom
resource's subresource but `status` and `scale`, is `Once`. → [ADR: permissions are access levels, a
boundary, modes and rules](../../../apps/desktop/docs/adr/2026-11-25-permissions-are-access-levels-a-boundary-modes-and-rules-over-one-action.md),
[the permissions engine](../../../apps/desktop/docs/security/2026-10-02-the-permissions-engine.md),
[one engine for every target](../../../apps/desktop/docs/security/2026-11-25-target-neutral-permissions.md).

## The cluster proxy (`kubeproxy`)

**It imports nothing of `tools` or `services/cluster`.** → [ADR: the proxy reads a request as the API
server will](../../docs/adr/2026-10-17-the-cluster-proxy-reads-a-request-as-the-api-server-does.md).

- **A `Grant`** is one run's access: a 256-bit token and an `Asker` (or a refusal every write
  answers). Its `Upstream`'s `Done` cancels requests still open, watches included. `End` makes every
  later request 401 and cancels those in flight; `Wait` joins every handler it let in.
- **The token is proxy credentials** (`Proxy-Authorization` via the run's `proxy-url`); the handler
  deletes it and `Authorization` before forwarding, so the connection's transport adds the user's.
- **The handler, in order:** `Host` must be `cluster.kubetail.invalid` and the credentials match
  (constant-time), else 401; the policy, else 403; a write goes to the write path; a body over 64 KiB
  is 413; no slot is 429 with no `Retry-After`; the limiter; `Endpoint` (each sentinel a 503 with its
  own message, never the error's text); then a per-request `httputil.ReverseProxy` with
  `FlushInterval: -1`, an upstream failure a 502.
- **The policy** refuses a non-canonical path first, then parses as `RequestInfoFactory` does. `GET`
  of resources, discovery, `/version`, `/openapi/…` and health paths pass. `POST`/`PUT`/`PATCH`/
  `DELETE` of a resource go to the write path, except a `POST` of a self review, which passes.
  Refused: `exec`, `attach`, `portforward`, every `proxy` path, `Upgrade`/`Connection: upgrade`/
  `Impersonate-*` headers, a ServiceAccount's `token` subresource (its answer is a credential), and
  anything else.
- **The write path** (`write.go`) refuses, before any queue, a grant with no asker and a query
  `url.ParseQuery` refuses. It then takes the write lock (one slot, at most `maxQueuedWrites`
  waiting, one more a 429) and holds it until the forward returns, so writes reach the cluster in
  the order decided; reads the body under `maxWriteBody` (1 MiB); runs **the helm gate** (refuses a
  helm release write when `redactedReads` holds its namespace or `""`, since helm rebuilds a release
  from the Secrets it read; ahead of `checkBody`, so the refusal says why); then `checkBody`
  (encoding, UTF-8, media type, `decodeBody`, `uniqueKeys`, any `[redacted]` mark or its base64 or a
  whole fingerprint, also in any decoded base64 value or byte array, and `checkRelease` inside a release and each
  manifest document). It takes one verdict: `Authorize` over the session's `Policy` for
  the grant's cluster plus the grant's `commandRules` (no `Policy` is read-only), the session's kind
  its principal. A `read` (an honored dry run) is forwarded unasked and unrecorded.
- **Verdicts.** `Allowed` is recorded through `Asker.Record`, then forwarded; a failed record
  forwards nothing. `Denied` is recorded and answered 403. `Prompted` is previewed, then `Ask`ed.
  Only an approval forwards, taking a slot and the limiter then, so a write waiting on the user
  holds neither. A `Command` approval adds `CommandRule(act)` to the grant for the rest of the
  command. → [cluster writes ask](../../../apps/desktop/docs/security/2026-09-29-cluster-writes-ask.md),
  [ADR: a sandboxed command asks for each cluster write](../../../apps/desktop/docs/adr/2026-09-29-a-sandboxed-command-asks-for-each-cluster-write.md).
- **The preview** (`diff.go`) runs only for a write that asks, a `PUT` or `PATCH` of a named object
  on a group version in `honorsDryRun`: a `GET`, then the request with `dryRun=All`, bounded by
  `diffTimeout` and `maxDiffObject`. Secret values and every last-applied annotation are compared,
  then redacted, before the diff. A failure is a `DiffError` in the user's words.
- **The Secret read** (`secretread.go`): a read of core `secrets` that is not `metadataOnly` is
  decided like a write, under the same lock, and only `Allowed` or an approval shows the data. A
  read that passes redacted marks its namespace in `redactedReads`, which the helm gate reads. The
  lock is released before the forward, so an allowed watch never holds it. Only an allowed Secret
  read passes unredacted. → [Secret data is a permissioned read](../../../apps/desktop/docs/security/2026-10-05-secret-data-is-a-permissioned-read.md).
- **A redacted `secrets` request is rewritten both ways** (`rewriteSecrets`): `Accept` narrowed to
  JSON and `Accept-Encoding` dropped; any other response type or encoding is a 502. The body is
  rewritten as a stream, `items`/`rows` one element at a time. `redact` replaces each
  `data`/`stringData` value and every `last-applied-configuration`. **A helm release is redacted
  inside** (`redact_helm.go`), refused when a `manifest` or `hooks` field is spelled in another case
  or its manifests hold more than `maxManifestDocuments` documents. **A failure fails closed**: a 502 before the first piece, a cut body
  after (a watch sends its status line at once). → [ADR: helm release Secrets pass redacted
  inside](../../docs/adr/2026-09-28-helm-release-secrets-pass-redacted-inside.md).

## The cloud platform grant (`runproxy`)

**What each cloud platform's proxy (`run/<platform>proxy`) builds on**; it imports `permissions` and
`session` alone. `NewServer` is the run's server: HTTP/1.1, no read or write timeout, which would
cut a watch. With a `Certificate` (`127.0.0.1` alone, key in memory) it serves TLS on the same
listener.

- **A `Grant`** is one run's access to one cloud platform. `NewGrant` panics on `Kubernetes` or a
  zero limit. `End` makes `Holds` and
  `Enter` false and cancels what `Enter` let in; `Wait` joins it.
- Bodies are read in one of `Limits.Bodies` slots (403 encoded, 429 none free, 413 past 1 MiB); each
  read is cut short at `End`. `Upgrades` reads an `Upgrade` header, even an empty one, for the run's
  door and `kubeproxy` alike; `Outbound` never copies `Authorization` or `Proxy-Authorization`.
- **`Decide` is the one decision path**: it stamps the target and the session's kind and keeps every
  other field, refuses with no asker and a request that cannot be shown (not UTF-8 with no
  `Unshown`, a query or form body that does not parse), then takes its lock (`maxQueued` waiting) and
  reads `session.Policy` for the action's account plus the command's rules. An allow is recorded,
  then forwarded; a deny recorded and refused; an ask goes to the `Asker`, and a `command` `Answer`
  adds `CommandRule`. A read never reaches it. A data read gives up the lock before `forward`, a
  change at its return.
- **Each proxy's classifier fills every field**, an account's scope canonical and lower case, and
  names in an `ordinary` table the changes a mode or rule may allow; any other is `Once`. One
  reaching past its account keeps the scope and is `Once`.

## Azure's proxy (`azureproxy`)

**Azure Resource Manager's proxy** over a `runproxy.Grant` and the `Account` its run mounted with.
The token is a bearer, or `X-IDENTITY-HEADER` at `IdentityPath`, the managed-identity endpoint,
which answers the grant's token. `path.go` reads Resource Manager's grammar. `classify.go` refuses
AKS run-command, access profiles, a credential action and an unnamed `list`/`get` (`reach`);
`Microsoft.Authorization` at any scope is `access-control`; a data read in no group `Spans`. A change
naming no subscription is refused. Forwarding adds the user's token for the subscription's tenant;
a `401` drops it and answers the sign-in sentence. `rewrite.go` points every polling and paging link
at the door. A `429`, which `az` retries, is answered `403`. →
[ADR](../../docs/adr/2026-11-17-a-sandboxed-command-reaches-azure-through-a-token-injecting-proxy.md),
[record](../../../apps/desktop/docs/security/2026-11-17-azure-through-the-proxy.md).

## The AWS proxy (`awsproxy`)

**It re-signs** → [ADR](../../docs/adr/2026-11-17-a-sandboxed-command-reaches-aws-through-a-re-signing-proxy.md).
The run's key id is `KUBETAIL` and its grant's token. The handler reads service and region from the
SigV4 scope, refuses a service off `services.go`'s table, drops the sandbox's signature, and signs
for the table's host with the user's credentials; a login resolving none answers its `Refusal`'s
text, else a fixed sentence. The classifier reads the operation only where the row's protocol names
it, refusing one named elsewhere or twice. The scope is the credentials' account and the region. A
read naming another account's bucket, registry or template URL asks; `Buckets` is the login's own,
one list shared by its runs, trusted only while fresh and for the login listed. One credential read
serves the owner, the decision and a read's forward, which on an owned bucket sends
`X-Amz-Expected-Bucket-Owner`; a change's forward re-reads, sending nothing as another login. An
`x-amz` header off `headers.go`'s list, a forwarded header sent twice, a streamed or multipart
upload, and a body that is not text are refused, as its service's clients read errors. An error
answer is read whole and checked for the user's key; a dead credential's code calls `Drop` first and
forgets the bucket list. **Adding a row or a header is a security change.**

## GitHub's proxy (`githubproxy`)

**GitHub's proxy over a `runproxy.Grant`**; the token comes through its `TokenSource`. →
[ADR](../../docs/adr/2026-11-17-a-sandboxed-command-reaches-github-over-plain-http-at-ghs-own-host-name.md).

- **The hosts are `gh`'s**: `GitHost` (`github.localhost`, Git's smart HTTP) and `APIHost`
  (`api.github.localhost`, REST and GraphQL). The grant's token is the `Basic` proxy password, and
  the grant challenges with `407`, since `git` sends it only once asked.
- **The headers forwarded are lists by exact name** (`apiHeaders`, `gitHeaders`). A refusal starts
  `kubetail:`, a 403, in GitHub's JSON on the API host and text on the Git host.
- **The classifier** (`classify.go`, `graphql.go`): a read passes; a change, a push and `dataPaths`
  are decided; `credentialPaths` is refused (`reach`); a route by id has scope `""`. A path matches in
  any case, and one by id as its form by name. GraphQL is a JSON `POST` with no query string; any
  mutation makes its document a change; one mixing access-control with destructive is refused.
- **The push reader** (`push.go`) reads at most 64 KiB of pkt-lines in a body slot, refuses what it
  cannot read, then streams the pack unread. An answer GitHub breaks off is broken off to the
  client.
- **No redirect is followed.** A link to the upstream's own origin, in `Location` or `Link`, is
  handed back as the route's; one to another host passes on an approved data read alone.

## Google Cloud's proxy (`gcpproxy`)

**The proxy a sandboxed `gcloud` reaches Google through**, over a `runproxy.Grant`. It reaches the
user's token through `TokenSource`, never `services`. `services.go` is the table, each service
routed as `<service>.gcp.kubetail.invalid`. `request.go` reads a path by decoded segment and refuses
an encoded `/` or `.` outside a storage object's name. A project only as an id is an account; billing
another (`X-Goog-User-Project`, `userProject`, each once) is `Once`. `redact.go` blanks secrets in
`compute`'s and `container`'s 2xx answers and fails closed. **Every refusal is Google's 403**, a
grant's 429 included, since `gcloud` retries a 429 and a 5xx. →
[ADR](../../docs/adr/2026-11-17-google-cloud-is-reached-with-the-active-gcloud-accounts-token.md).

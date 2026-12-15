# Security record — macOS credentials bound to the signed Local Server, 10 December 2026

**Subject:** on macOS the Local Server stores every credential through Security.framework, as a login
keychain item that trusts the signed Local Server, and reads none until a peer whose code signature is
the host's has connected. The decisions are [ADR: the macOS Local Server calls system APIs through
cgo](../../../../local-server/docs/adr/2026-12-10-the-macos-local-server-calls-system-apis-through-cgo.md) and [ADR: a macOS
credential is bound to the signed Local Server](../../../../local-server/docs/adr/2026-12-10-a-macos-credential-is-bound-to-the-signed-local-server.md).
The living model is [security-model.md](../security-model.md) (CRED-34, CRED-35, IPC-7 to IPC-10).

## What changes

- **An item trusts the Local Server, not `security`.** go-keyring ran `/usr/bin/security`, so every
  item trusted that command, and any process of the user read it with no prompt:
  `security find-generic-password -s Kubetail -wa kubetail-cloud-refresh-token`. The native
  keyring (`oskeyring/keychain_darwin.go`) creates the item itself, so the item trusts the
  Local Server's designated requirement. Linux and Windows keep go-keyring, by decision (CRED-35).
- **A credential goes only into an item the Local Server created.** A save never updates an item in
  place: it deletes whatever holds the account and adds its own, so an access list that trusts
  another program never receives a credential (`TestASaveNeverUpdatesAnItemInPlace`). Every call
  names the default keychain, so none reaches a copy in another.
- **A Local Server started by hand serves nothing and reads nothing.** Any process can start the signed
  Local Server with `--host-pid` naming itself, and macOS would hand it the items. Where the Local Server's
  own signature carries a Team ID, it refuses a peer that is not `com.kubetail.desktop` signed by
  that team, named by audit token (`TestAuthenticated_RejectsAPeerThatFailsTheSignatureCheck`,
  and `TestCheckPeerChecksThePeersCodeAgainstTheRequirement` on macOS, with `nc` as the peer).
  macOS names the process that last used the peer's socket, so the connection is pinned to the
  pid that passed, and a read of data another process sent closes it
  (`TestAPinnedConnectionRefusesDataAnotherProcessSent`): a process that connects, hands the socket
  to a child and execs the host cannot speak through the child. A pid survives `exec`, so what that
  process wrote before its exec passes both checks. Every connection therefore opens with a random
  challenge the Local Server writes after the checks, and closes unless the first bytes it reads echo it
  (IPC-10, [ADR: open every Local Server connection with a challenge the host
  echoes](../adr/2026-12-11-every-local-server-connection-opens-with-a-challenge.md)): bytes queued before the exec cannot hold it
  (`TestAChallengedConnectionRefusesBytesQueuedBeforeTheChallenge`). The keyring's gate stays shut
  until a peer echoes its challenge (`TestTheKeyringStaysShutUntilAVerifiedHostConnects`), so the launch's
  background restore reads nothing for a Local Server no verified host connects to.
- **The host check fails closed.** A Team ID always means a check
  (`TestASignedServerChecksTheHostAgainstItsTeam`). Without one, only positive evidence keeps the
  pid check alone (IPC-9): `SecCodeCheckValidity` answering `errSecCSUnsigned`, or the ad hoc code
  directory flag, each read only after `SecCodeCheckValidity` has checked the running image
  against the file on disk, which can be replaced under it. Anything else refuses every peer: a
  signature the Local Server cannot read, or a signed one with no Team ID
  (`TestTheHostCheckFailsClosedWhenTheOwnSignatureIsUnreadable`,
  `TestASignatureWithNoTeamRefusesEveryPeer`).
- **A cgo-free macOS Local Server keeps no credential.** Its keyring answers `ErrUnavailable`, `debug` or not
  (`TestAMacOSBuildWithoutCgoHasNoKeyring`, run on macOS by `make test-local-server-keyring`),
  and `scripts/build-server.go` builds every macOS target with cgo. The same target tests the
  debug build's go-keyring with cgo, which CI's darwin vet job also vets and staticchecks.
- **The signing identities are pinned at release.** `scripts/check-macos-app.sh` fails the release
  when, in the signed `.app`:
  - the Local Server is not identifier `kubetail-local-server` under the team in `APPLE_DEVELOPER_TEAM_ID`,
    or a slice's designated requirement, which every item trusts, is not Developer ID's default
    for them;
  - a Local Server slice needs a newer macOS than the bundle's minimum;
  - the host does not meet the requirement the Local Server checks it against.

  Notarization, which runs first, refuses a Local Server without the hardened runtime.

## What stays open

- **Code injected into a signed binary inherits its identity.** The host ships
  `com.apple.security.cs.disable-library-validation`, `allow-jit` and
  `allow-unsigned-executable-memory` (`src-tauri/entitlements.plist`, H-3 in
  [`TODO.md`](../TODO.md)). A library the host loads can connect to the Local Server as the host.
- **What the host forwards to the Local Server is part of the boundary.** A verified host is trusted, so
  an argument or variable it passes from its own environment is a way in (IPC-6).
- **The keychain calls run in no automated test.** The login keychain prompts or is locked on a
  headless runner, so `keychain_darwin.go` is marked `coverage:ignore` with that reason. Whether
  `kSecMatchSearchList` scopes `SecItemDelete` as it scopes `SecItemCopyMatching` (step 3), and
  whether a release reads its own flags and Team ID as the host check expects, are for the hand
  check.
- **A program of the user can plant an item the Local Server reads.** An item it adds under the
  service and an unused account, with an access list that lets the Local Server read it, restores as a
  saved credential, such as an OpenRouter key of the attacker's account. The binding keeps a
  credential secret; it does not keep the user's own processes from changing what Kubetail uses,
  which they can also do through `app.db` or the kubeconfig.
- **A save whose add fails after its delete leaves no entry.** The save answers the error, and the
  next launch reads that credential as signed out.
- **`make uninstall-desktop` deletes the items through `security`**, which the items do not trust,
  so macOS may ask to allow each deletion.

## Hand check on a signed, notarized build

Not yet run: this record is completed by the first signed build that carries the change. Until
then CRED-34 and IPC-7 stay **Built**.

1. After signing in, `security find-generic-password -s Kubetail -wa kubetail-cloud-refresh-token`
   shows a prompt that names `security`, and prints nothing without approval.
2. A Local Server started by hand with no `--host-pid`, which lets any process of the user connect,
   `Kubetail.app/Contents/MacOS/kubetail-local-server --socket <dir>/x.sock --runtime-dir <dir>`,
   refuses `curl --unix-socket <dir>/x.sock http://localhost/`: its log shows `rejected IPC peer`
   naming the host signature, and no keyring read.
3. A copy in a second keychain is left alone. Make one and put it in the search list:
   `security create-keychain -p x <dir>/k2.keychain`,
   `security list-keychains -d user -s login.keychain <dir>/k2.keychain`, then
   `security add-generic-password -s Kubetail -a kubetail-cloud-refresh-token -w decoy <dir>/k2.keychain`.
   Sign in to Kubetail Cloud, then sign out. `security find-generic-password -s Kubetail -a
   kubetail-cloud-refresh-token -w <dir>/k2.keychain` still prints `decoy`. Then
   `security list-keychains -d user -s login.keychain` and
   `security delete-keychain <dir>/k2.keychain`.
4. A normal launch restores every credential with no prompt, before and after an update to a newer
   signed build.
5. `codesign -dv --entitlements - Kubetail.app/Contents/MacOS/kubetail-local-server` shows identifier
   `kubetail-local-server`, the team, the `runtime` flag, and which entitlements Tauri gave the Local Server.
6. Data queued before the host's exec is refused. A program starts the bundled Local Server with
   `--host-pid` naming itself and stops it with `SIGSTOP`, connects and writes a GraphQL request,
   forks a child that keeps the socket and sleeps, then execs `Kubetail.app`'s host; the child
   resumes the Local Server. While the exec'd host does not touch the socket, `LOCAL_PEERPID` on the
   Local Server's end still names the exec'd host, as the probe below found. The Local Server's log shows
   `rejected IPC peer` naming the challenge, the child reads no answer, and no keyring entry is
   read ([#2237](https://github.com/kubetail-org/kubetail/issues/2237)).

## Probe of the exec'd peer, 11 December 2026

A throwaway test ran the attack against the Local Server's own check (`checkPeer`, by audit token),
with `/bin/sleep`, which Apple signed, in the host's place and `anchor apple` as the requirement.
A test binary connected and queued a request, forked a child that kept the socket, then exec'd
`/bin/sleep` under its own pid.

| macOS | Arch | Before the exec | After the exec | Queued bytes read after | After the child wrote |
| --- | --- | --- | --- | --- | --- |
| 27.2.1 | arm64 | check fails | same pid, check passes | yes | child's pid, check fails |
| 26.7.3 | arm64 | check fails | same pid, check passes | yes | child's pid, check fails |
| 26.6.1 | amd64 | check fails | same pid, check passes | yes | child's pid, check fails |
| 15.8.2 | arm64 | check fails | same pid, check passes | yes | child's pid, check fails |
| 15.8.3 | amd64 | check fails | same pid, check passes | yes | child's pid, check fails |

27.2.1 ran on a developer's machine, the rest on GitHub's runners ([run](https://github.com/amorey/kubetail/actions/runs/48724834238)).
macOS names the peer by the pid that last used the socket and resolves its code when asked, so
bytes queued before the exec pass the check as the exec'd program, and a child's write moves the
peer to the child. The first is what the challenge (IPC-10) refuses; the second is what the pin
(`pinnedConn`) refuses. Step 6 of the hand check still runs the attack against the signed host.

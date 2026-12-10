# Security record — macOS credentials bound to the signed sidecar, 10 December 2026

**Subject:** on macOS the sidecar stores every credential through Security.framework, as a login
keychain item that trusts the signed sidecar, and reads none until a peer whose code signature is
the host's has connected. The decisions are [ADR: the macOS sidecar calls system APIs through
cgo](../adr/2026-12-10-the-macos-sidecar-calls-system-apis-through-cgo.md) and [ADR: a macOS
credential is bound to the signed sidecar](../adr/2026-12-10-a-macos-credential-is-bound-to-the-signed-sidecar.md).
The living model is [security-model.md](../security-model.md) (CRED-34, CRED-35, IPC-7 to IPC-9).

## What changes

- **An item trusts the sidecar, not `security`.** go-keyring ran `/usr/bin/security`, so every
  item trusted that command, and any process of the user read it with no prompt:
  `security find-generic-password -s Kubetail -wa kubetail-cloud-refresh-token`. The native
  keyring (`oskeyring/keychain_darwin.go`) creates the item itself, so the item trusts the
  sidecar's designated requirement. Linux and Windows keep go-keyring, by decision (CRED-35).
- **A credential goes only into an item the sidecar created.** A save never updates an item in
  place: it deletes whatever holds the account and adds its own, so an access list that trusts
  another program never receives a credential (`TestASaveNeverUpdatesAnItemInPlace`). Every call
  names the default keychain, so none reaches a copy in another.
- **A sidecar started by hand serves nothing and reads nothing.** Any process can start the signed
  sidecar with `--host-pid` naming itself, and macOS would hand it the items. Where the sidecar's
  own signature carries a Team ID, it refuses a peer that is not `com.kubetail.desktop` signed by
  that team, named by audit token (`TestAuthenticated_RejectsAPeerThatFailsTheSignatureCheck`,
  and `TestCheckPeerChecksThePeersCodeAgainstTheRequirement` on macOS, with `nc` as the peer).
  macOS names the process that last used the peer's socket, so the connection is pinned to the
  pid that passed, and a read of data another process sent closes it
  (`TestAPinnedConnectionRefusesDataAnotherProcessSent`): a process that connects, hands the socket
  to a child and execs the host cannot speak through the child. What it wrote before the exec is
  still served (*What stays open*). The keyring's gate stays shut
  until a peer passes (`TestTheKeyringStaysShutUntilAVerifiedHostConnects`), so the launch's
  background restore reads nothing for a sidecar no verified host connects to.
- **The host check fails closed.** A Team ID always means a check
  (`TestASignedSidecarChecksTheHostAgainstItsTeam`). Without one, only positive evidence keeps the
  pid check alone (IPC-9): `SecCodeCheckValidity` answering `errSecCSUnsigned`, or the ad hoc code
  directory flag, each read only after `SecCodeCheckValidity` has checked the running image
  against the file on disk, which can be replaced under it. Anything else refuses every peer: a
  signature the sidecar cannot read, or a signed one with no Team ID
  (`TestTheHostCheckFailsClosedWhenTheOwnSignatureIsUnreadable`,
  `TestASignatureWithNoTeamRefusesEveryPeer`).
- **A cgo-free macOS sidecar keeps no credential.** Its keyring answers `ErrUnavailable`, `debug` or not
  (`TestAMacOSBuildWithoutCgoHasNoKeyring`, run on macOS by `make test-desktop-sidecar-keyring`),
  and `scripts/build-sidecar.go` builds every macOS target with cgo. The same target tests the
  debug build's go-keyring with cgo, which CI's darwin vet job also vets and staticchecks.
- **The signing identities are pinned at release.** `scripts/check-macos-app.sh` fails the release
  when, in the signed `.app`:
  - the sidecar is not identifier `kubetail-sidecar` under the team in `APPLE_DEVELOPER_TEAM_ID`,
    or a slice's designated requirement, which every item trusts, is not Developer ID's default
    for them;
  - a sidecar slice needs a newer macOS than the bundle's minimum;
  - the host does not meet the requirement the sidecar checks it against.

  Notarization, which runs first, refuses a sidecar without the hardened runtime.

## What stays open

- **Data written before the host's exec passes the check.** A pid survives `exec`, and macOS
  resolves the audit token when the check runs. A process can start the signed sidecar naming
  itself the host, stop it, connect and queue requests, fork a child that keeps the socket, exec
  the host and resume the sidecar. The check then sees the host, the keyring opens, the queued
  requests run and the child reads the answers. A nonce on the sidecar's stdin would not help,
  since that process started the sidecar. The fix is a challenge the sidecar writes after the
  check, which the first bytes read must echo ([#2237](https://github.com/kubetail-org/kubetail/issues/2237)). Confirm the attack on a
  signed build first.
- **Code injected into a signed binary inherits its identity.** The host ships
  `com.apple.security.cs.disable-library-validation`, `allow-jit` and
  `allow-unsigned-executable-memory` (`src-tauri/entitlements.plist`, H-3 in
  [`TODO.md`](../TODO.md)). A library the host loads can connect to the sidecar as the host.
- **What the host forwards to the sidecar is part of the boundary.** A verified host is trusted, so
  an argument or variable it passes from its own environment is a way in (IPC-6).
- **The keychain calls run in no automated test.** The login keychain prompts or is locked on a
  headless runner, so `keychain_darwin.go` is marked `coverage:ignore` with that reason. Whether
  `kSecMatchSearchList` scopes `SecItemDelete` as it scopes `SecItemCopyMatching` (step 3), and
  whether a release reads its own flags and Team ID as the host check expects, are for the hand
  check.
- **A program of the user can plant an item the sidecar reads.** An item it adds under the
  service and an unused account, with an access list that lets the sidecar read it, restores as a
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
2. A sidecar started by hand with no `--host-pid`, which lets any process of the user connect,
   `Kubetail.app/Contents/MacOS/kubetail-sidecar --socket <dir>/x.sock --runtime-dir <dir>`,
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
5. `codesign -dv --entitlements - Kubetail.app/Contents/MacOS/kubetail-sidecar` shows identifier
   `kubetail-sidecar`, the team, the `runtime` flag, and which entitlements Tauri gave the sidecar.

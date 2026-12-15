---
title: A macOS credential is bound to the signed Local Server
date: 2026-12-10
scope: local-server
status: Accepted
---

# A macOS credential is bound to the signed Local Server

## Context

The Local Server keeps the Kubetail sign-in's refresh token, the connectors' tokens and saved provider
keys in the OS keyring. On macOS each item trusted `/usr/bin/security`, which go-keyring ran, so
any process of the user could read it with `security find-generic-password` and no prompt. This
included a terminal, an install script, and every process Kubetail starts outside the sandbox.

Binding the item to the Local Server is not enough alone. Any process can start the signed Local Server with
`--host-pid` naming itself, and macOS hands that Local Server the items without a prompt.

## Decision

On macOS the Local Server stores each credential through Security.framework (`SecItemAdd`,
`SecItemCopyMatching`, `SecItemDelete`), as a generic password under the same service and account
names as before. Every call names the default keychain, the login keychain, so none reaches a copy
in another. The item trusts the signed Local Server by its designated requirement: identifier
`kubetail-local-server` and the Team ID. Any other program asking for it is shown a prompt naming that
program. The value's bytes are stored as they are.

A save never updates an item in place: it deletes whatever item holds the account and adds its own
(`oskeyring/keychain.go`). An update keeps an item's access list, and nothing the Local Server can read
of an item says which program that list trusts, so every credential it writes goes into an item it
created.

The Local Server checks who connects. Where its own signature carries a Team ID, `ipc.Authenticated`
reads the peer's audit token (`LOCAL_PEERTOKEN`) and checks the peer's code against
`anchor apple generic and identifier "com.kubetail.desktop" and certificate leaf[subject.OU] =
"<team>"`. A peer that fails is refused beside the uid and pid checks, which stay.

macOS resolves the peer's pid, and the audit token, from the process that last used the peer's
socket, not the one that connected. A process could connect, hand the socket to a child and `exec`
the host, which then passes the check while the child speaks. So a connection whose signature was
checked is pinned to that pid: every read that returns data checks the peer's pid again, and closes
the connection, returning none of the data, when it changed (`ipc.pinnedConn`). The child's write
makes it the socket's last user. Data the process wrote before its own `exec` passes the pin, since
a pid survives `exec`; the challenge every connection opens with refuses it ([ADR: open every
Local Server connection with a challenge the host echoes](../../../apps/desktop/docs/adr/2026-12-11-every-local-server-connection-opens-with-a-challenge.md)).

No keyring entry is read until a peer has passed. `main` hands `app.Config.HostVerified` to
`oskeyring.NewAfter`, and the gate's opening waits on it. This holds on every platform: the host
connects as soon as the Local Server prints `READY`, so the background restore starts at once.

A Local Server whose signature names a Team ID always checks the host. One with no Team ID skips the
check only on positive evidence: `SecCodeCheckValidity` answering `errSecCSUnsigned`, or the ad
hoc code directory flag. Security.framework reads those from the file on disk, which can be
replaced under a running process, so the Local Server first checks its running code with
`SecCodeCheckValidity`, which fails when the image and the file differ. Such a Local Server has no team
to check the host against: a build from source such as MacPorts', a test binary. It keeps the pid
check alone. A build signed ad hoc is identified by its hash, so after each upgrade macOS prompts
once for each item. Anything else refuses every peer (`ipc.verifierFor`): a signature the Local Server
cannot read, or a signed one with no Team ID.

A `debug` build (`pnpm tauri:dev`) checks no signature and keeps the pid check alone
(`ipc/hostcheck_other.go`). It never ships: `release-desktop.yml` fails a tagged Local Server.

`release-desktop.yml` fails when, in the signed `.app` (`scripts/check-macos-app.sh`):

- the Local Server does not meet the pinned identifier and the `production` variable
  `APPLE_DEVELOPER_TEAM_ID`, or a slice's designated requirement is not Developer ID's default
  for them, which every item trusts;
- a Local Server slice needs a newer macOS than the bundle's minimum;
- the host does not meet the requirement the Local Server checks it against.

Notarization, which runs first, already refuses a binary without the hardened runtime, and the
universal build fails without both slices of each binary.

## Alternatives considered

- **The data protection keychain** (`kSecUseDataProtectionKeychain`). Its access groups are
  per-app, but it needs an entitlement only a provisioning profile grants, which a Developer ID
  app outside the App Store does not carry.
- **Checking the host by pid against its executable's path.** A pid can be reused, or can `exec`
  another program, between the check and the use.
- **Updating an item in place.** An update keeps the item's access list, which may trust another
  program.
- **Reading an item's access list before updating it.** The legacy `SecAccess` calls that read one
  are deprecated, and deleting and adding gives the same guarantee with none.

## Consequences

- Another program reading an item prompts the user, `security` included. Kubetail's normal launch
  prompts for nothing, before and after an update to a newer signed build.
- An update that changes the Local Server's identifier or the Team ID prompts every user for every item.
  The release check pins both.
- The binding is only as strong as the signed binaries. The app ships
  `com.apple.security.cs.disable-library-validation` and two JIT entitlements (H-3 in `TODO.md`),
  so code injected into the host inherits its identity.
- What the verified host passes the Local Server is part of the boundary (IPC-6).
- On Linux (Secret Service) and Windows (Credential Manager) every process of the user reads every
  item. Nothing per-app is available there.
- `make uninstall-desktop` deletes the items through `security`, so macOS may ask to allow each
  deletion.
- A save whose add fails after its delete leaves no entry and answers the error, so the next
  launch reads that credential as signed out.

## Revisit when

Kubetail ships with a provisioning profile, which would allow the data protection keychain, or
when it drops the host entitlements H-3 names.

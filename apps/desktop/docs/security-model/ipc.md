# The socket and the processes

[← Security model](../security-model.md)

The host and the Local Server talk over one Unix socket or named pipe, and each end checks who is on the other. The socket is bound owner-only, and on Windows the named pipe is restricted to the owner by DACL. A Local Server the host launched accepts only the host's PID, and a signed macOS Local Server only the host signed by its own team; the host refuses any peer that is not the Local Server it spawned. Every connection then opens with a challenge the host echoes before anything else. The Local Server reads no keyring entry before a peer passes. The Local Server takes its OAuth endpoints from the host's arguments, not from inherited environment. On Windows, the host's dial lets the server identify the host but not act as it. The Windows arm of the host's peer check is exercised only by a native run.

## Protections

| ID | Protection | Status | Residual |
| --- | --- | --- | --- |
| IPC-1 | The IPC socket is bound owner-only, with no world-accessible window between bind and chmod. | **Enforced** | — |
| IPC-2 | The named pipe is restricted to the owner by DACL. | **Enforced** | — |
| IPC-3 | The Local Server accepts only the host PID when launched by the host. | **Enforced** | — |
| IPC-4 | The host refuses any IPC peer that is not the Local Server it spawned. The check is wired into the transport, not merely available. | **Enforced** | The Windows arm compiles from the same code but is exercised only by a native run. |
| IPC-5 | The host refuses to connect when no Local Server is running: the exited child's PID may be one the OS has reassigned. | **Enforced** | The Windows arm compiles from the same code but is exercised only by a native run. |
| IPC-6 | OAuth endpoints come from the host's arguments, not from inherited environment. | **Enforced** | — |
| IPC-7 | Where the Local Server's own signature carries a Team ID, it accepts only a peer whose code is the host, `com.kubetail.desktop`, signed by that team, checked by audit token. | **Built**, not yet checked end to end | Enforced once the hand check on a signed, notarized build is recorded. Code injected into the host inherits its identity (H-3). |
| IPC-8 | The Local Server reads no keyring entry until a peer has passed every check. | **Enforced** | — |
| IPC-9 | A `debug` build, or a Local Server macOS reports unsigned or signed ad hoc with no Team ID (a build from source), checks the host by pid alone. | **By decision** | Any process of the user can start it with `--host-pid` naming itself; its items trust a build signed ad hoc. |
| IPC-10 | Every connection the Local Server accepts serves nothing until its first bytes echo a random challenge, written after the peer passed every check, so requests queued before the host exec'd under the peer's pid are refused. The host answers it on every dial. | **Enforced** | The attack is confirmed on macOS 15, 26 and 27 with an Apple-signed program in the host's place; with the signed host, only by the hand check on a signed, notarized build, not yet run. |
| IPC-11 | On Windows, the host's dial lets the pipe's server identify the host but not impersonate it, so a peer the host is about to refuse cannot act as the host first. | **Enforced** | — |

## Evidence

### IPC-1

- **Where:** `local-server/internal/lib/ipc/listen_unix.go`
- `TestListen_IsOwnerOnly` — the socket is bound owner-only.

### IPC-2

- **Where:** `local-server/internal/lib/ipc/listen_windows.go`
- `TestOwnerOnlyDACL_ParsesAndIsRestrictive` — the DACL parses and restricts the pipe to the owner.

### IPC-3

- **Where:** `local-server/internal/lib/ipc/authlistener.go`
- `TestAuthenticated_RejectsForeignPeer` — a peer that is not the host PID is rejected.

### IPC-4

- **Where:** `src-tauri/src/services/server/{ipc,peer}.rs`
- `connect_refuses_a_peer_that_is_not_the_expected_process` — binds a hostile listener in the test process and asserts the dial is refused.
- `query_refuses_a_server_that_is_not_the_local_server` — pins that the check is wired into the transport, not merely available.

### IPC-5

- **Where:** `src-tauri/src/services/server/{ipc,peer}.rs`
- `connect_refuses_when_no_server_is_running` — covers the exited child, whose PID the OS may have reassigned.

### IPC-6

- **Where:** `src-tauri/src/services/server/service.rs`, `local-server/config.go`
- `cmd_args_passes_the_runtime_directory_host_pid_and_endpoints` — the host passes the runtime directory, host PID and endpoints as arguments.
- `TestConfigFromArgsIgnoresEnvironment` — the Local Server's config ignores the environment.
- `release-desktop.yml` — the untagged-build assertion.

### IPC-7

- **Where:** `local-server/internal/lib/ipc/authlistener.go`, `local-server/internal/lib/ipc/hostcheck_darwin.go`, `local-server/internal/lib/ipc/hostcheck.go`, `scripts/check-macos-app.sh`
- **Records:** [macOS credentials bound to the signed Local Server](../security/2026-12-10-macos-credentials-bound-to-the-signed-local-server.md)
- `TestAuthenticated_RejectsAPeerThatFailsTheSignatureCheck` — a peer that passes the uid and pid checks but fails the signature check is refused, and the next is served.
- `TestRejectNamesAFailedSignature` — the refusal names the signature.
- `TestHostRequirementPinsTheIdentifierAndTeam`, `TestASignedServerChecksTheHostAgainstItsTeam` — each peer is checked against the host's identifier and the Local Server's team under an Apple anchor.
- `TestTheHostCheckFailsClosedWhenTheOwnSignatureIsUnreadable`, `TestASignatureWithNoTeamRefusesEveryPeer` — a signature the Local Server cannot read, or one with neither a Team ID nor positive evidence of being unsigned or ad hoc, refuses every peer.
- `TestCheckPeerChecksThePeersCodeAgainstTheRequirement` — on macOS, the audit-token lookup and Security.framework's check read the peer's code, not the Local Server's: `nc`, signed by Apple, meets `anchor apple`, which the test binary does not.
- `TestAPinnedConnectionRefusesDataAnotherProcessSent`, `TestAPinnedConnectionRefusesDataFromAnUnknownPeer`, `TestOnlyASignatureCheckedConnectionIsPinned` — a checked connection is pinned to the pid that passed, so a child handed the socket by a process that then exec'd the host cannot speak through it. What that process wrote before the exec is refused by the challenge (IPC-10).
- Note: a test binary is signed ad hoc, with no Team ID, so the check against the host's requirement runs only in the hand check. The release checks the bundled host against the same requirement.

### IPC-8

- **Where:** `local-server/internal/lib/oskeyring/gate.go`, `local-server/internal/lib/ipc/authlistener.go`, `local-server/main.go`
- `TestTheKeyringStaysShutUntilAVerifiedHostConnects` — no probe and no read until the host is verified.
- `TestAuthenticated_RejectsAPeerThatFailsTheSignatureCheck` — a refused peer verifies no host; the first peer that passes the checks and echoes its challenge does.
- `TestAChallengedConnectionRefusesBytesQueuedBeforeTheChallenge`, `TestAChallengedConnectionRefusesAWrongEcho` — a peer that passed accept but did not echo its challenge verifies no host.

### IPC-9

- **Where:** `local-server/internal/lib/ipc/hostcheck.go`, `local-server/internal/lib/ipc/hostcheck_other.go`
- **Records:** [ADR: a macOS credential is bound to the signed Local Server](../../../../local-server/docs/adr/2026-12-10-a-macos-credential-is-bound-to-the-signed-local-server.md)
- Note: only positive evidence takes this path: `SecCodeCheckValidity` answering `errSecCSUnsigned`, or the ad hoc code directory flag with no Team ID, each agreeing with the kernel's state of the running image (`TestAnUnsignedOrAdHocServerKeepsThePIDCheckAlone`, and `TestATestBinaryKeepsThePIDCheckAlone` on macOS).

### IPC-10

- **Where:** `local-server/internal/lib/ipc/challenge.go`, `local-server/internal/lib/ipc/authlistener.go`, `src-tauri/src/services/server/ipc.rs`
- **Records:** [ADR: open every Local Server connection with a challenge the host echoes](../adr/2026-12-11-every-local-server-connection-opens-with-a-challenge.md)
- `TestAChallengedConnectionRefusesBytesQueuedBeforeTheChallenge` — bytes a peer sent before the challenge close the connection unserved, and verify no host.
- `TestAChallengedConnectionServesAPeerThatEchoesTheChallenge` — a correct echo serves what the peer sends next.
- `TestAChallengedConnectionRefusesAWrongEcho`, `TestAChallengedConnectionRefusesAPeerThatDoesNotAnswer`, `TestAChallengedConnectionRefusesAPeerThatNeverReads` — a wrong echo, or none, closes the connection, as does a peer that never reads the challenge.
- Note: the queued-bytes test runs on Unix alone; a Windows named pipe holds a write until it is read, so the bytes cannot be queued first.
- `TestTheEchoMustComeFromThePinnedPid` — on a pinned connection the echo must come from the pid that passed.
- `TestOnlyASignatureCheckedConnectionIsPinned` — every accepted connection opens with the challenge.
- `connect_succeeds_against_a_listening_endpoint`, `connect_fails_when_the_challenge_is_cut_short`, `connect_gives_up_on_a_server_that_never_challenges`, `query_fails_when_the_server_closes_after_the_echo` — the host echoes the challenge as its first bytes (the fake Local Server asserts it), a dial that gets no whole challenge fails within the budget its retries started, and a Local Server that closes after the echo serves no query. Every fake Local Server in the host's tests challenges the host (`accept_host`), so each transport's tests run through the handshake.
- Note: a probe confirmed the attack on macOS 15, 26 and 27, with `/bin/sleep` in the host's place; with the signed host it is confirmed only by the hand check ([record](../security/2026-12-10-macos-credentials-bound-to-the-signed-local-server.md)).

### IPC-11

- **Where:** `src-tauri/src/services/server/ipc.rs`
- `a_pipe_server_can_identify_but_not_impersonate_the_host` — a server that impersonates the dialing host gets an identification-level token.

# The socket and the processes

[← Security model](../security-model.md)

The host and the sidecar talk over one Unix socket or named pipe, and each end checks who is on the other. The socket is bound owner-only, and on Windows the named pipe is restricted to the owner by DACL. A sidecar the host launched accepts only the host's PID, and a signed macOS sidecar only the host signed by its own team; the host refuses any peer that is not the sidecar it spawned. The sidecar reads no keyring entry before a peer passes. The sidecar takes its OAuth endpoints from the host's arguments, not from inherited environment. The Windows arm of the host's peer check is exercised only by a native run.

## Protections

| ID | Protection | Status | Residual |
| --- | --- | --- | --- |
| IPC-1 | The IPC socket is bound owner-only, with no world-accessible window between bind and chmod. | **Enforced** | — |
| IPC-2 | The named pipe is restricted to the owner by DACL. | **Enforced** | — |
| IPC-3 | The sidecar accepts only the host PID when launched by the host. | **Enforced** | — |
| IPC-4 | The host refuses any IPC peer that is not the sidecar it spawned. The check is wired into the transport, not merely available. | **Enforced** | The Windows arm compiles from the same code but is exercised only by a native run. |
| IPC-5 | The host refuses to connect when no sidecar is running: the exited child's PID may be one the OS has reassigned. | **Enforced** | The Windows arm compiles from the same code but is exercised only by a native run. |
| IPC-6 | OAuth endpoints come from the host's arguments, not from inherited environment. | **Enforced** | — |
| IPC-7 | Where the sidecar's own signature carries a Team ID, it accepts only a peer whose code is the host, `com.kubetail.desktop`, signed by that team, checked by audit token. | **Built**, not yet checked end to end | Enforced once the hand check on a signed, notarized build is recorded. Code injected into the host inherits its identity (H-3). Requests a process queues before it execs the host pass the check ([#2237](https://github.com/kubetail-org/kubetail/issues/2237)). |
| IPC-8 | The sidecar reads no keyring entry until a peer has passed every check. | **Enforced** | — |
| IPC-9 | A `debug` build, or a sidecar macOS reports unsigned or signed ad hoc with no Team ID (a build from source), checks the host by pid alone. | **By decision** | Any process of the user can start it with `--host-pid` naming itself; its items trust a build signed ad hoc. |

## Evidence

### IPC-1

- **Where:** `sidecar/internal/lib/ipc/listen_unix.go`
- `TestListen_IsOwnerOnly` — the socket is bound owner-only.

### IPC-2

- **Where:** `sidecar/internal/lib/ipc/listen_windows.go`
- `TestOwnerOnlyDACL_ParsesAndIsRestrictive` — the DACL parses and restricts the pipe to the owner.

### IPC-3

- **Where:** `sidecar/internal/lib/ipc/authlistener.go`
- `TestAuthenticated_RejectsForeignPeer` — a peer that is not the host PID is rejected.

### IPC-4

- **Where:** `src-tauri/src/services/sidecar/{ipc,peer}.rs`
- `connect_refuses_a_peer_that_is_not_the_expected_process` — binds a hostile listener in the test process and asserts the dial is refused.
- `query_refuses_a_server_that_is_not_the_sidecar` — pins that the check is wired into the transport, not merely available.

### IPC-5

- **Where:** `src-tauri/src/services/sidecar/{ipc,peer}.rs`
- `connect_refuses_when_no_sidecar_is_running` — covers the exited child, whose PID the OS may have reassigned.

### IPC-6

- **Where:** `src-tauri/src/services/sidecar/service.rs`, `sidecar/config.go`
- `cmd_args_passes_the_runtime_directory_host_pid_and_endpoints` — the host passes the runtime directory, host PID and endpoints as arguments.
- `TestConfigFromArgsIgnoresEnvironment` — the sidecar's config ignores the environment.
- `release-desktop.yml` — the untagged-build assertion.

### IPC-7

- **Where:** `sidecar/internal/lib/ipc/authlistener.go`, `sidecar/internal/lib/ipc/hostcheck_darwin.go`, `sidecar/internal/lib/ipc/hostcheck.go`, `scripts/check-macos-app.sh`
- **Records:** [macOS credentials bound to the signed sidecar](../security/2026-12-10-macos-credentials-bound-to-the-signed-sidecar.md)
- `TestAuthenticated_RejectsAPeerThatFailsTheSignatureCheck` — a peer that passes the uid and pid checks but fails the signature check is refused, and the next is served.
- `TestRejectNamesAFailedSignature` — the refusal names the signature.
- `TestHostRequirementPinsTheIdentifierAndTeam`, `TestASignedSidecarChecksTheHostAgainstItsTeam` — each peer is checked against the host's identifier and the sidecar's team under an Apple anchor.
- `TestTheHostCheckFailsClosedWhenTheOwnSignatureIsUnreadable`, `TestASignatureWithNoTeamRefusesEveryPeer` — a signature the sidecar cannot read, or one with neither a Team ID nor positive evidence of being unsigned or ad hoc, refuses every peer.
- `TestCheckPeerChecksThePeersCodeAgainstTheRequirement` — on macOS, the audit-token lookup and Security.framework's check read the peer's code, not the sidecar's: `nc`, signed by Apple, meets `anchor apple`, which the test binary does not.
- `TestAPinnedConnectionRefusesDataAnotherProcessSent`, `TestAPinnedConnectionRefusesDataFromAnUnknownPeer`, `TestOnlyASignatureCheckedConnectionIsPinned` — a checked connection is pinned to the pid that passed, so a child handed the socket by a process that then exec'd the host cannot speak through it. Data that process wrote before the exec still passes ([#2237](https://github.com/kubetail-org/kubetail/issues/2237)).
- Note: a test binary is signed ad hoc, with no Team ID, so the check against the host's requirement runs only in the hand check. The release checks the bundled host against the same requirement.

### IPC-8

- **Where:** `sidecar/internal/lib/oskeyring/gate.go`, `sidecar/internal/lib/ipc/authlistener.go`, `sidecar/main.go`
- `TestTheKeyringStaysShutUntilAVerifiedHostConnects` — no probe and no read until the host is verified.
- `TestAuthenticated_RejectsAPeerThatFailsTheSignatureCheck` — a refused peer verifies no host; the first accepted one does.

### IPC-9

- **Where:** `sidecar/internal/lib/ipc/hostcheck.go`, `sidecar/internal/lib/ipc/hostcheck_other.go`
- **Records:** [ADR: a macOS credential is bound to the signed sidecar](../adr/2026-12-10-a-macos-credential-is-bound-to-the-signed-sidecar.md)
- Note: only positive evidence takes this path: `SecCodeCheckValidity` answering `errSecCSUnsigned`, or the ad hoc code directory flag with no Team ID, each agreeing with the kernel's state of the running image (`TestAnUnsignedOrAdHocSidecarKeepsThePIDCheckAlone`, and `TestATestBinaryKeepsThePIDCheckAlone` on macOS).

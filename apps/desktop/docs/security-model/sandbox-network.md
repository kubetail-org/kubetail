# The sandbox: network and the run's door

[← Security model](../security-model.md)

A sandboxed command reaches no network but the chat's cluster through its forwarder, unless the user gave it full network access. That is the user's switch: the chat's, behind a confirm, or a request that shows the one command. With it, a command reaches the internet and the local network but not the host's loopback, and it can send what it read to any server; it holds no credential. With or without it, a command cannot reach Local-Server's API. The forwarder's one relay leads to the run's door, which serves the cluster proxy and each cloud platform the user turned on, each behind its own token.

## Protections

| ID | Protection | Status | Residual |
| --- | --- | --- | --- |
| NET-1 | On Linux a sandboxed command reaches no network but the chat's cluster through its forwarder, unless the user gave it full network access. Without it the command has a network namespace of its own and a seccomp filter admitting only IP sockets. | **Enforced** on Linux | — |
| NET-2 | On macOS a sandboxed command reaches no network but the chat's cluster through its forwarder, unless the user gave it full network access. Without it the command reaches the profile's one TCP endpoint and socket. | **Enforced** on macOS | — |
| NET-3 | The user gives full network access by the chat's switch behind a confirm, or by a request that shows the one command. The switch is a capability of the chat's sandbox record, which its next run starts with. A new chat's starts at its cluster's default, off unless the user confirmed it on there. It is kept while the chat is outside, applies only in the sandbox, and a send runs under it whatever it names. | **Enforced** | A chat that leaves the sandbox with full network access on has it again on coming back, with no dialog. The dialog that turned it on says so. A new chat that starts with it on by its cluster's default opens no dialog: the one that set the default said so. Turning it off takes it from no work already running. |
| NET-5 | A call that asks for full network access alone waits on the user. | **Enforced** | — |
| NET-6 | A monitor never has full network access. | **Enforced** | — |
| NET-7 | The run takes the side of the sandbox, the full network access and the cloud platforms its gate decided, and its row records them as what the call was authorized, whatever its run is set to since. The gate names a cloud platform only while its Settings switch is on. | **Enforced** | A platform's switch turned off after the gate can still have stopped it; the row does not say so. |
| NET-8 | Where full network access is unavailable nothing turns it on. | **Enforced** | — |
| NET-9 | A sandboxed command with full network access reaches the internet but not the host's loopback. | **Enforced** | — |
| NET-10 | On macOS a sandboxed command with full network access reaches none of the host's addresses, under any IPv4-mapped form, and reaches the internet over IPv4 alone. | **Enforced** on macOS | — |
| NET-11 | On Linux a sandboxed command with full network access runs as the user holding no capability under `pasta`. | **Enforced** on Linux | — |
| NET-12 | No run mounts or unmounts anything. | **Enforced** on Linux | — |
| NET-13 | A sandboxed run on macOS looks up one Mach service, and the resolver and the trust daemon only with the internet. | **Enforced** | — |
| NET-14 | A sandboxed command with full network access can send what it read to any server: cluster data short of Secret values the user has not allowed showing, and its workspace. | **By decision** | — |
| NET-15 | With full network access, a sandboxed command reaches the local network: on macOS any other machine's IPv4 address; on Linux any host address but loopback and the one `pasta` copies, a Docker bridge's among them. | **By decision** | — |
| NET-16 | On macOS, with full network access, a command can have the trust daemon send a GET, to a host and path it chooses, the loopback and the local network included. | **By decision** | — |
| NET-17 | A sandboxed command cannot reach Local-Server's API, its GraphQL and gRPC surface, `approvalDecide` included, by the host's socket, a loopback port or any other socket. | **Enforced** | A standalone Local-Server keeps this only while its API stays out of every path and port a run can reach, and while nothing a run talks to outside the sandbox passes requests through to it. |
| NET-18 | The forwarder's one relay leads to the run's door, which serves the cluster proxy and each cloud platform the user turned on, each behind its own token. The door routes by `Host` and answers anything else `401`. | **Enforced** | — |
| NET-19 | A Local-Server started inside the sandbox is confined like the command that started it. A child keeps its run's confinement. | **Enforced** | — |
| NET-20 | On macOS a sandboxed run with a cluster or a cloud platform holds a loopback port for the run's life, which any local process can dial. | **By decision** | — |
| NET-21 | A browser page can send a run's loopback authority as `Host`. | **By decision** | — |

## Evidence

### NET-1

- **Where:** `local-server/internal/run/sandbox`, `local-server/internal/tools/bash/bash.go`, `local-server/internal/agent/chat`, `src/components/chat/sandbox-popover/full-network-switch.tsx`
- **Records:** [Network is the user's switch](../security/2026-10-04-network-is-the-users-switch.md)
- `TestNoListenerOutsideIsReachable`, `TestWithoutTheInternetNothingIsReached`, `TestAPublicNameDoesNotResolve`, `TestAUnixOrVsockSocketCannotBeOpened`, `TestNoDatagramReachesAHostSocket`, `TestAUserNamespaceCannotBeMade` — without network, a network namespace of its own and a seccomp filter admitting only IP sockets.

### NET-2

- **Where:** `local-server/internal/run/sandbox`, `local-server/internal/tools/bash/bash.go`, `local-server/internal/agent/chat`, `src/components/chat/sandbox-popover/full-network-switch.tsx`
- **Records:** [Network is the user's switch](../security/2026-10-04-network-is-the-users-switch.md)
- `TestOnlyTheRunsPortAndSocketAreReached`, `TestARunWithoutAClusterHasNoNetwork`, `TestWithoutTheInternetNothingIsReached`, `TestAPublicNameDoesNotResolve`, `TestTheKeychainIsDenied`, `TestNoServiceReadsForTheRun` — without network, the profile's one TCP endpoint and socket.

### NET-3

- **Where:** `local-server/internal/run/sandbox`, `local-server/internal/tools/bash/bash.go`, `local-server/internal/agent/chat`, `src/components/chat/sandbox-popover/full-network-switch.tsx`, `src/components/chat/chat-composer/composer.tsx`, `src/lib/chat-outbox.tsx`
- **Records:** [Network is the user's switch](../security/2026-10-04-network-is-the-users-switch.md), [a chat's sandbox is one live record](../security/2026-12-22-a-chats-sandbox-is-one-live-record.md), [a sandbox is one stored record](../security/2026-12-22-a-sandbox-is-one-stored-record.md), [a run holds the settings it started with](../security/2026-12-22-a-run-holds-the-settings-it-started-with.md), [a sandbox's capabilities start at their scope's default](../security/2026-12-22-a-sandboxs-capabilities-start-at-their-scopes-default.md), [the network switch is full network access](../security/2026-12-23-the-network-switch-is-full-network-access.md)
- `sandbox-new-chats.test.tsx`, `TestASandboxDefaultsClearThatLandsElsewhereIsRefused` — a default of full network access on confirms, a clear that lands on it included.
- `TestASandboxDefaultKubetailCannotUseIsConfined` — a stored default Kubetail cannot use is off.
- `TestAChatsChangeReachesNoActiveRun` — a run keeps the network it started with.
- `TestSetSandbox_LeavesTheOtherFieldAlone`, `TestAChatBackInTheSandboxHasItsNetworkAgain` — leaving the sandbox keeps the switch, and back in the next command has network.
- `TestAnyStoredSandboxRecordReadsWhole`, `TestAnUnusableSandboxRecordConfinesTheCommand` — a stored record Kubetail cannot use, or one with the capability under its old name, gives no full network access.
- `TestASendProvesNoSetting`, `TestSend_ExistingChatRunsUnderChatModeAndNetwork` — a send runs under the chat's switch whatever it names.
- `full-network-switch.test.tsx`, `composer.test.tsx`, `chat-outbox.test.tsx` — the composer turns the switch on only through its confirm, holds it outside the sandbox, and names a new chat's on the create.
- Note: the scopes are the user's.

### NET-5

- **Where:** `local-server/internal/tools/bash/bash.go`, `local-server/internal/agent/chat`, `src/components/chat/chat-transcript/transcript.tsx`
- **Records:** [Network is the user's switch](../security/2026-10-04-network-is-the-users-switch.md), [the network switch is full network access](../security/2026-12-23-the-network-switch-is-full-network-access.md)
- `TestTheApprovalNamesTheNetwork` — a call that asks alone waits on the user.
- `transcript.test.tsx` — the request asks to run the command with full network access.

### NET-6

- **Where:** `local-server/internal/tools/bash/bash.go`, `local-server/internal/agent/chat`
- **Records:** [Network is the user's switch](../security/2026-10-04-network-is-the-users-switch.md)
- `TestAMonitorNeverHasNetwork`, `TestAMonitorHasNoNetwork` — a monitor never has network.

### NET-7

- **Where:** `local-server/internal/run/sandbox`, `local-server/internal/tools/bash/bash.go`, `local-server/internal/agent/chat`
- **Records:** [Network is the user's switch](../security/2026-10-04-network-is-the-users-switch.md)
- `TestTheRunTakesTheGatesApproval`, `TestTheRunTakesTheApprovalsSide`, `TestTheRunTakesTheApprovalsNetwork` — the run takes the side and the network its gate decided.
- `TestASandboxedCallIsRecordedAsSandboxed`, `TestTheRecordSaysWhatTheCallWasAuthorizedOnceItRuns`, `TestACallsRecordKeepsThePlatformsItsGateFixed`, `TestACallNoSandboxConfinedHasNoRecord` — the call's row records where it ran and the full network access and cloud platforms it was authorized, and why, and a set of its run changes none of them.
- `TestTheApprovalNamesOnlyThePlatformsWhoseSwitchIsOn` — the gate names a cloud platform only while its switch is on.

### NET-8

- **Where:** `local-server/internal/run/sandbox`, `local-server/internal/tools/bash/bash.go`, `local-server/internal/agent/chat`
- **Records:** [Network is the user's switch](../security/2026-10-04-network-is-the-users-switch.md)
- `TestSetSandbox_RefusesWhatTheMachineCannotDo`, `TestSend_CreateRefusesItsSandbox`, `TestNoPastaNoNetwork` — where full network access is unavailable nothing turns it on.

### NET-9

- **Where:** `local-server/internal/run/sandbox/network_linux.go`, `local-server/internal/run/sandbox/seccomp_linux.go`, `local-server/internal/run/sandbox/sandbox_darwin.go`
- `TestTheInternetReachesOut`, `TestTheInternetReachesNoHostLoopback`, `TestTheInternetResolves` — both platforms.

### NET-10

- **Where:** `local-server/internal/run/sandbox/sandbox_darwin.go`
- **Records:** [a macOS run with the internet has IPv4 only](../security/2026-10-04-a-macos-run-with-the-internet-has-ipv4-only.md)
- `TestTheInternetReachesNoHostAddress`, `TestTheInternetIsIPv4Only` — on macOS, none of the host's addresses and IPv4 alone.
- Note: Seatbelt cannot name the IPv4-mapped forms, so IPv6 is denied whole.

### NET-11

- **Where:** `local-server/internal/run/sandbox/network_linux.go`, `local-server/internal/run/sandbox/seccomp_linux.go`
- `TestANetworkRunHoldsNoCapability`, `TestANetworkCallRunsUnderPasta`, `TestAPastaFailureFailsTheRun` — a network run holds no capability and runs under `pasta`.
- `TestTheLimitsHoldWithTheInternet`, `TestANetworkRunKeepsTheExitCode`, `TestStopEndsANetworkRun`, `TestATimeoutEndsANetworkRun`, `TestKillingTheLauncherEndsTheRun` — a network run on Linux.
- `TestTheProbeNeedsNoRoute`, `TestTheProbeIsBounded` — the probe reads no route.

### NET-12

- **Where:** `local-server/internal/run/sandbox/network_linux.go`, `local-server/internal/run/sandbox/seccomp_linux.go`
- `TestANetworkRunCannotUnmountANeverPath`, `TestTheFilterRefusesMounts`, `TestTheMountSyscallsAreRefused` — on Linux, no run mounts or unmounts anything.

### NET-13

- **Where:** `local-server/internal/run/sandbox/profile_darwin.sb`, `local-server/internal/run/sandbox/sandbox_darwin.go`
- **Records:** [network is the user's switch](../security/2026-10-04-network-is-the-users-switch.md)
- `TestTheProfileNamesNoRefusedService` — its one exception is a run with the internet.
- `TestTrustFetchesNothingWithoutTheInternet` — without the internet the trust daemon fetches no issuer or OCSP URL for the run.

### NET-14

- **Where:** `local-server/internal/run/sandbox`, `src/components/chat/sandbox-popover/full-network-switch.tsx`
- **Records:** [network is the user's switch](../adr/2026-10-04-network-is-the-users-switch.md)
- `full-network-switch.test.tsx` — the dialog that turns the chat's switch on says how far the command reaches, the local network included, and that it holds no credential.
- Note: the command holds no credential.
- Note: a background command keeps the network it started with.

### NET-15

- **Where:** `local-server/internal/run/sandbox/sandbox_darwin.go`, `local-server/internal/run/sandbox/network_linux.go`
- **Records:** [network is the user's switch](../adr/2026-10-04-network-is-the-users-switch.md)
- Note: Seatbelt names `localhost` or `*` and no other host.
- Note: a port Docker publishes listens on every address of the host, so it is reachable on Linux and shut on macOS.

### NET-16

- **Where:** `local-server/internal/run/sandbox/sandbox_darwin.go`
- **Records:** [network is the user's switch](../adr/2026-10-04-network-is-the-users-switch.md)
- `TestTrustFetchesNothingWithoutTheInternet` — without network the daemon is refused.
- Note: the daemon fetches a certificate's issuer, OCSP and CRL URLs from outside the sandbox.
- Note: the command reads only whether the certificate verified.
- Note: refusing the daemon would break TLS for every Go tool.

### NET-17

- **Where:** `local-server/internal/run/sandbox`, `local-server/internal/tools/bash/proxy.go`, `local-server/internal/run/runproxy`
- `TestKubetailsDirectoriesAreUnreadable` — the host's socket lies in Kubetail's runtime directory, which no run reads, on both platforms.
- `TestNoListenerOutsideIsReachable`, `TestAUnixOrVsockSocketCannotBeOpened` — on Linux no listener outside the run's namespace answers and no Unix socket opens.
- `TestOnlyTheRunsPortAndSocketAreReached` — on macOS only the run's own port and socket are reached, never another loopback listener or socket.

### NET-18

- **Where:** `local-server/internal/run/sandbox`, `local-server/internal/tools/bash/proxy.go`, `local-server/internal/run/runproxy`
- `TestTheDoorRoutesByHost` — the door routes by `Host` and answers anything else `401`.
- `TestAWrongRouteIsUnauthorized` — each grant checks its own token, so a request on the wrong route is refused.

### NET-19

- **Where:** `local-server/internal/run/sandbox`, `local-server/internal/tools/bash/proxy.go`, `local-server/internal/run/runproxy`
- `TestAProcessThatLeavesTheGroupStaysConfined`, `TestAUserNamespaceCannotBeMade` — a child keeps its run's confinement.

### NET-20

- **Where:** `local-server/internal/run/sandbox/forward.go`, `local-server/internal/run/sandbox/sandbox_darwin.go`
- **Records:** [a sandboxed forwarder holds a loopback port on macOS](../../../../local-server/docs/adr/2026-09-28-a-sandboxed-forwarder-holds-a-loopback-port-on-macos.md), [Local-Server binds a macOS run's port](../../../../local-server/docs/adr/2026-12-05-the-local-server-binds-a-macos-runs-port-and-hands-its-forwarder-the-listener.md)
- `TestAWrongOrDeadTokenIsUnauthorized`, `TestAnotherHostIsUnauthorized` — the proxy behind the port answers 401 without the run's token and `Host`.
- `TestThePortIsBoundForTheRun` — the port is bound before the run starts, so no other process can take it.

### NET-21

- **Where:** `local-server/internal/tools/bash/proxy.go`
- **Records:** [the run's door](../../../../local-server/docs/adr/2026-11-17-a-sandboxed-command-reaches-a-cloud-platform-through-a-proxy-on-its-runs-one-relay.md), [record](../security/2026-11-17-the-runs-door.md)
- Note: a page cannot send a grant's token, so every route answers `401`.

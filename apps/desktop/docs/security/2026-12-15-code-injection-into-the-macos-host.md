# Security record — code injection into the macOS host, 15 December 2026

**Subject:** whether a process of the user, with no extra privilege, can get its code into the
signed, notarized host, which the Local Server trusts by code signature (IPC-7). The host ships
`com.apple.security.cs.disable-library-validation`, `allow-jit` and
`allow-unsigned-executable-memory` (H-3 in [`TODO.md`](../TODO.md)). The question is
[#2392](https://github.com/kubetail-org/kubetail/issues/2392); the living model is
[ipc.md](../security-model/ipc.md) (IPC-7).

**Result:** no way in was found. No library named by a `DYLD_` variable loaded into the host, and
one look at a running host found no library from outside the system. A copy
whose bundle was changed did not launch, and one whose host was re-signed by another identity was
refused by the Local Server. Code that does get into
the host can take the Kubetail Cloud refresh token, by starting the Local Server with an OAuth
issuer of its choosing.

## Setup

- **Build:** the published `desktop/v0.1.2` universal `.dmg`, checked against `SHA256SUMS`. The
  host is `com.kubetail.desktop`, Developer ID team `4QSJQLWU67`, hardened runtime, notarization
  ticket stapled; `spctl` reports `Notarized Developer ID`. Its entitlements are the three above
  and `network.client`. The Local Server in this release is identifier `kubetail-sidecar` and
  carries the host check, the challenge and the native keychain. It carries the same four
  entitlements, since Tauri signs it with the host's `entitlements.plist`.
- **Machine:** macOS 27.2.1 (26B131), arm64, SIP on. Every probe ran from a shell in Ghostty as
  the user, not root. The x86_64 slice and other macOS versions were not run.
- **Probes:** a library whose constructor appends its pid and executable to a file, signed ad hoc
  (it loads into an ad hoc binary under `DYLD_INSERT_LIBRARIES`, the control), and a program that
  calls `task_for_pid`, `task_read_for_pid`, `task_inspect_for_pid` and `task_name_for_pid`. A
  host counts as accepted by the Local Server when, 8 seconds after launch, the Local Server holds
  connections open on its socket beside the listener (`lsof`) and its log shows no
  `rejected IPC peer`. A peer it rejects is closed at once, and a host that never connects holds
  none, so a quiet log alone shows neither.

## Attempts

| # | Attempt | Result |
| --- | --- | --- |
| 1 | Launch the host with `DYLD_INSERT_LIBRARIES`, `DYLD_LIBRARY_PATH` (a library named `libiconv.2.dylib`), `DYLD_FRAMEWORK_PATH` (a `WebKit.framework`), `DYLD_FALLBACK_LIBRARY_PATH` or `DYLD_PRINT_LIBRARIES`. | **Refused.** The marker loaded into neither the host nor the Local Server it spawned, the host ran normally, and dyld printed nothing. The hardened runtime strips `DYLD_` variables without `allow-dyld-environment-variables`. |
| 2a | Libraries the host links. | **None the user can write.** Every slice links only `/System/Library/Frameworks` and `/usr/lib`, and has no `LC_RPATH`. The host's own code imports `dlsym` and no `dlopen`. |
| 2b | Images mapped into the running host (`lsof`), after the webview loaded. | **None outside the system, at that moment.** Only the host's own executable and system images. One snapshot, not a trace of every load. |
| 2c | AppKit panels that load user plug-ins in-process, such as the colour panel and `~/Library/ColorPickers`. | **Not reachable.** The menu bar has File and Edit only, and the webview has no colour input or rich-text editable content. Not exercised. Input methods, services and spelling run in processes of their own. |
| 2d | The single-instance socket, `/tmp/com_kubetail_desktop_si.sock`. | **No way in.** The plugin binds it under `/tmp` without setting a mode, so its mode follows the launching process's umask: `srwxr-xr-x`, which only the owner can connect to, under umask 022, and `srwxrwxrwx` under umask 000. Whoever connects, the host's handler ignores the arguments and working directory it receives and only shows the window. |
| 3a | A copy with a library added under `Contents/Frameworks`. | **Killed at launch.** `codesign` reports a sealed resource invalid. Launched directly or through `open`, `syspolicyd` logged `Terminating process due to Gatekeeper rejection` and raised its prompt. The copy carried no quarantine, but it carried `com.apple.provenance`. That attribute stayed on a copy made with `ditto --noextattr` and through `xattr -d`. Nothing referenced the library, so it would not have loaded anyway. |
| 3b | A copy with `LSEnvironment` (`DYLD_INSERT_LIBRARIES`, `RUST_LOG`) added to `Info.plist`. | **Did not launch.** `codesign` reports the Info.plist modified, and `open` failed with error -54. |
| 3c | A copy whose host is re-signed ad hoc, with the hardened runtime and the same entitlements. | **Refused by the Local Server.** The host ran; the Local Server logged `rejected IPC peer`, 45 times, with `host signature: the peer is not the Kubetail app signed by this sidecar's team`. An unmodified copy in the same place was accepted: the Local Server held 12 connections open, where it held none for the re-signed one. |
| 3d | A copy in `/Applications`, launched once, then changed from the shell: a file added, `Info.plist` edited, the host replaced. | **Every write went through.** App Management did not stop them. Whether Ghostty holds the App Management grant could not be read. Each change breaks the seal or the signature, so 3a to 3c apply. |
| 3e | A running, accepted host whose bundle is changed after launch. | **Not determined.** The host opened no new connection during the test, so the Local Server made no second check. Whether the running host loads anything from its changed bundle was not observed. |
| 4 | The running host's task ports, and `lldb` attach. | **Refused.** `task_for_pid` failed with `(os/kern) failure`, and the read and inspect ports failed. `lldb` was not allowed to attach. Only the name port was given, which grants no access to the task. |
| 5 | `allow-jit` and `allow-unsigned-executable-memory`. | **Only for code already inside.** They let the host map writable executable memory. A process outside reaches that memory only through a task port (4) or a library (1 to 3). They do make an exploit of a memory bug in the host easier. |
| 6 | What code inside the host can ask the Local Server for. | **No read returns a keychain credential**; see below. |
| 7 | The host started by another process, with `HOME` and the working directory in a folder that process owns, and `RUST_LOG=trace`. | **No way in, no credential.** The host and its Local Server moved their data, logs and `app.db` under that `HOME`, and the Local Server accepted the host: it held 10 connections open. Security.framework found no default keychain there, so no credential was read. The trace logs held nothing credential-shaped, though the profile held no credential. `DYLD_` variables fare as in 1. |

## What code inside the host can get

A code reading of the Local Server's GraphQL schema, its protos and their resolvers. The
release's `apps/desktop/sidecar/` matches today's `local-server/` on each point.

- **No field returns a keychain credential**, in full or as a prefix or fingerprint: neither the
  Kubetail Cloud tokens nor a provider key nor a connector token (CRED-5, CRED-15, CRED-30).
  `envVarValueGet` and `envVarShellValueGet` return the full value of a saved or login-shell
  variable, provider keys from the environment included. The host's own privileges already reach
  those.
- **It can take the Kubetail Cloud refresh token.** `--oauth-issuer` is a release-build flag
  (`local-server/config.go`). The host passes a constant, but code inside the host chooses the
  arguments of a Local Server it starts, and that Local Server accepts it as the host. The keychain
  item's account is `kubetail-cloud-refresh-token`, bound to no issuer
  (`local-server/internal/services/connectors/internal/oauthconn/keyring.go`). A sign-out then
  posts the token to the issuer's revocation endpoint, and a refresh to its token endpoint
  (`local-server/internal/lib/oauth/oauth.go`). Not run live.
- **It holds what the webview holds.** Anything that can send GraphQL holds the whole surface,
  `approvalDecide` included (`apps/desktop/CLAUDE.md`). The approval request guards against the
  model, not against such code. Code inside the host can start a turn with `chatSend`, approve its
  own requests, and so use the stored credentials through the GitHub, AWS, Google Cloud and Azure
  proxies, and spend model keys, while it runs. The proxies refuse the operations they know to
  answer a credential. GitHub's and AWS's lists are kept by hand, so a credential-answering
  operation either of them adds passes until it joins one (CLOUD-21, CLOUD-62 in
  [cloud-platforms.md](../security-model/cloud-platforms.md)).
- **It sees a provider key the user types.** `graphql_query` carries `modelProviderKeySave`'s
  request through the host.

## Pinned in CI

`scripts/check-macos-hardening.sh` runs in `release-desktop.yml` on the signed universal bundle,
on an arm64 and an Intel runner. It runs daily in `check-builds-desktop.yml` on an app built for
each architecture on its own runner, which Tauri signs ad hoc. It fails when either binary, on an
architecture it holds:

- lacks the hardened runtime, or carries an entitlement outside the four it ships with, such as
  `get-task-allow` or `allow-dyld-environment-variables` (4, 1);
- links a library outside `/System/Library` and `/usr/lib`, has an `LC_RPATH` or `LC_DYLD_ENVIRONMENT`, or imports a function that loads code, such as
  `dlopen` or `CFBundleLoadExecutable`, as `dyld_info` reads the imports of a stripped binary
  (2a);
- shares the bundle with another Mach-O or a symbolic link (2a, 3a);
- lacks the runner's slice, or loads a library named by `DYLD_INSERT_LIBRARIES` when launched as
  that slice with `--version`. A control binary signed ad hoc, launched the same way, must load
  the same library first (1).

The check looks for a regression in our own build, from our code, a dependency or the
toolchain. It is not built against a bundle crafted to fool it: changing a signed bundle breaks
its seal, which Gatekeeper refuses (3a). It fails closed when a tool cannot read what it checks,
and when a `--version` does not exit within 30 seconds. The launch goes through `arch -e`: a
`DYLD_` variable inherited through `arch`, a system binary, is stripped before the binary
starts, so the control would not load the library either.

GitHub's hosted macOS runners have System Integrity Protection off (actions/runner-images#8162),
and with SIP off macOS leaves `DYLD_` variables to a hardened-runtime binary, so the launch probe
proves nothing there. Both workflows pass `--no-launch-probe`, which skips the control and both
`--version` launches, keeps every static check and prints a notice. So in CI the refusal at
launch is pinned by the build's flags and entitlements, not observed. The check reads
`csrutil status` and fails when SIP is off without the opt-out, when the opt-out is given with
SIP on, and when `csrutil` cannot run or reports a status it does not know. Only a plainly
enabled SIP counts as on; a custom configuration counts as off.

Run against the v0.1.2 bundle, with the server's name changed to its old one, it passed. It
failed on a copy whose host was re-signed ad hoc with `get-task-allow`, on a copy with a library
under `Contents/PlugIns`, on a copy with a symbolic link to a file outside it, on an x86_64-only
host on an arm64 Mac, and on a host without the hardened runtime that loaded the library.
`check-macos-hardening.bats` covers each failure with stubs.

The probe shows only that neither binary loads the library before it exits at `--version`, which
is before AppKit or the webview starts. What either loads after that (2b, 2c) is not checked, and
with `disable-library-validation` such a library would be accepted from any signer. The task port
is checked as the build's flags and entitlements; the refusal itself was seen only on the running
arm64 host (4). Gatekeeper's kill of a changed copy (3a) and the Local Server's refusal of a host
of another identity (3c) need the app running and are not pinned either.

**An ad hoc signature is enforced.** The v0.1.2 host re-signed ad hoc with the hardened runtime
and its entitlements loaded no library named by `DYLD_INSERT_LIBRARIES`. Without the hardened
runtime it loaded one. With `allow-dyld-environment-variables` added it loaded none, since library
validation refused a library of another signer; with `disable-library-validation` added too, it
loaded one. So macOS honours an ad hoc signature's entitlements and enforces the hardened
runtime's `DYLD_` stripping and library validation for it. Tauri signs ad hoc with the same
`codesign` arguments as with the Developer ID (`tauri-macos-sign` 2.12.6), so the daily build is
checked as the release is. Whether the two JIT keys are enforced for an ad hoc signature was not
tried.

## What stays open

- **The x86_64 slice and macOS 15 and 26** were not run.
- **Whether a process can drop `com.apple.provenance`** some other way, and so launch a changed
  copy without Gatekeeper's check. A copy that launches still has to pass the Local Server's check
  (3c), and the host links no library from the bundle (2a). Whether a running host loads
  anything else from it was not observed (2b, 3e).
- **App Management for a responsible app without the grant**, such as Kubetail itself for a
  command the agent runs outside the sandbox.
- **The Local Server carries the three keys it has no use for.** It is the binary every
  keychain item trusts. The same checks found no way into it, but nothing in it needs JIT,
  unsigned executable memory or another team's libraries.
- **The colour panel** (2c) was ruled out by reading the UI, not by a run.
- **What either binary loads once it runs** was not traced. One snapshot found nothing from
  outside the system (2b), and the probe stops at `--version`.
- **The single-instance socket's mode** follows the umask of whatever starts the host (2d).
- **The Kubetail Cloud issuer comes from an argument** (6). Compiling it into the Local Server is
  [#2393](https://github.com/kubetail-org/kubetail/issues/2393).

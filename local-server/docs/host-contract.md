# The Local Server's contract with a host app

A host app starts the Local Server, talks to it over one local socket, and stops it. Kubetail Desktop's Tauri host is the one host today (`apps/desktop/src-tauri/src/services/server/`). This page is what any host must do and what the Local Server promises in return. Each part names the file that pins it.

## Starting it

The host runs the `kubetail-local-server` binary with these flags (`configFromArgs` in [`config.go`](../config.go)):

- `--socket <path>`: the Unix socket, or the named pipe on Windows, to listen on.
- `--runtime-dir <path>`: required, absolute, no `..` on Unix. The one folder the host places for the Local Server.
- `--host-pid <pid>`: the only process allowed to connect.
- `--dev=<bool>` and `--dev-id <id>`: the host's dev profile, so both processes pick the same folders.
- The OAuth issuer and client id, and the keychain service name.

Every endpoint is a flag. A release build reads no endpoint from its environment, and a host must not rely on one: the Local Server inherits the host's environment. `--keys-fd` is the Local Server's own re-exec's, never the host's.

## Ready, failed, stopped

- **Ready.** The Local Server prints `READY unix:<path>` on stdout once it has bound the socket, before its services have started ([`main.go`](../main.go)). stdout carries nothing but this line or a `FATAL` one.
- **Failed.** A start that fails prints `FATAL <reason>` on stdout and exits non-zero. The host shows the reason to the user.
- **Stopped.** The Local Server shuts down on `SIGINT`, `SIGTERM` or EOF on its stdin. A host keeps stdin open for as long as it runs, so the Local Server exits when the host does, a crash included.
- **Stopping takes time.** A stop lets requests in flight finish, then stops the services, within `shutdownBudget` ([`shutdown.go`](../shutdown.go)); a wedged stop dumps its goroutines and exits. A host waits longer than that before it kills the process, so the Local Server's own watchdog ends a wedged stop.
- **One per data directory.** A second Local Server on the same data directory fails with `FATAL`.

## Connecting

The host dials the socket. The Local Server accepts only the process `--host-pid` names, in a macOS release checks the host's code signature, then sends a random challenge the host must echo before anything else ([`internal/lib/ipc/`](../internal/lib/ipc)). One connection carries both protocols:

- **GraphQL** over HTTP/1.1: POST, and SSE for subscriptions. The schema is [`graph/schema.graphqls`](../graph/schema.graphqls).
- **gRPC** over HTTP/2 with prior knowledge: auth state, login and logout, the resync poke and notifications. The contract is [`proto/`](../proto).

## Folders

The host and the Local Server place their folders from the same roots, the platform's directories, read from the same environment (`HOME` and the XDG variables, or `LOCALAPPDATA` and `APPDATA`). Each writes only its own subfolder. [`internal/app/layout/testdata/layouts.json`](../internal/app/layout/testdata/layouts.json) pins where every folder lands for each platform and profile; the Local Server's `layout` tests and the host's `paths.rs` tests both read it.

A change to any part of this page changes both sides in one commit, and the fixture or the test that pins it.

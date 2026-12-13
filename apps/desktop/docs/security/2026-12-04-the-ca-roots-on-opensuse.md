# Security record — the CA roots on openSUSE, 4 December 2026

**Subject:** every sandboxed run on Linux reads `/var/lib/ca-certificates`, and a run's `ca.pem`
carries openSUSE's bundle. The living model is [security-model.md](../security-model.md); the
zones are [Bash runs in a sandbox](2026-09-28-bash-runs-in-a-sandbox.md), the bundle
[Azure through the proxy](2026-11-17-azure-through-the-proxy.md).

## What changes

**Widened.** On openSUSE, `/etc/ssl/certs` links to `/var/lib/ca-certificates/pem` and
`/etc/ssl/ca-bundle.pem` to `/var/lib/ca-certificates/ca-bundle.pem`. A run reads `/etc` but no
`/var`, so both links dangled and no client in a run verified a public host. Linux's System list
now holds `/var/lib/ca-certificates`, so every run reads it where it exists. It holds the system's
trusted roots alone, in the forms each client reads (`pem/`, `openssl/`, `ca-bundle.pem`,
`java-cacerts`): public certificates, and no key. `/var` is otherwise still never mounted.

**The bundle.** `runproxy.SystemBundles` adds `/etc/ssl/ca-bundle.pem`, after macOS's, Debian's and
Red Hat's. On openSUSE a run with Azure got a `ca.pem` holding its own certificate alone, so with
network on every tool reading it failed on a public host. It now carries the system's roots, as on
the other systems.

## What holds

- A run still writes nothing in the store: a System folder is a Read rule.
- The denied-always list does not change, and no secret file sits in the store.
- The run's certificate names `127.0.0.1` alone; adding public roots beside it vouches for nothing
  new.

Pinned by `TestLinuxListsReadTheSystemAndHideItsSecrets` and `TestTheSystemBundlesNameEachSystems`.

## Residuals

- A root the administrator adds to the store is trusted by every run, as it is outside one. That
  was already so on every other distribution, whose stores sit under `/etc`.

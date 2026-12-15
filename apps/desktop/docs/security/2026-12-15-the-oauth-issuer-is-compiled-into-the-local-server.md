# Security record — the OAuth issuer is compiled into the Local Server, 15 December 2026

**Subject:** where the Local Server takes the Kubetail Cloud OAuth issuer and client id. The
question is [#2393](https://github.com/kubetail-org/kubetail/issues/2393); the finding that raised
it is [code injection into the macOS host](2026-12-15-code-injection-into-the-macos-host.md); the
living model is [ipc.md](../security-model/ipc.md) (IPC-6, IPC-7).

## The gap

A release Local Server took the issuer from `--oauth-issuer` and the client id from
`--oauth-client-id`. The host always passed the same constants, but whoever starts the Local Server
chooses its arguments. The refresh token's keychain item is bound to no issuer: its account is
`kubetail-cloud-refresh-token`, and the `oauth_connections` row stores none. On macOS the item
trusts the signed Local Server's code identity, not its arguments.

So code inside the signed host could start the Local Server with an issuer of its own, and that
Local Server accepts it as the host (IPC-7). A refresh would post the stored refresh token to the
issuer's token endpoint, and a sign-out to its revocation endpoint. Code inside the host could
then take the token, not only use it.

## What changes

- **The issuer and client id are constants** in `local-server/config.go`, `oauthIssuer`
  (`https://oauth.kubetail.com`) and `oauthClientID` (`kubetail-desktop`). A release Local Server
  has no `--oauth-issuer` or `--oauth-client-id` flag, and refuses a command line that names one as
  an unknown flag (`TestConfigFromArgsNeverTakesTheOAuthIssuerFromArgs`).
- **The host passes neither** (`cmd_args_passes_the_runtime_directory_and_host_pid`).

## What does not change

- **A `debug` build still reads `KUBETAIL_OAUTH_ISSUER` and `KUBETAIL_OAUTH_CLIENT_ID`**
  ([development switches](../development-switches.md)). A debug build checks its host by pid alone
  (IPC-9), so any process of the user can already start one as its host; the override opens nothing
  more.
- **`--github-client-id`, `--google-client-id` and `--google-client-secret` stay flags.** Their
  token endpoints are fixed in code, so a different client id cannot send a token elsewhere.

## What it does not hold

- **Code inside the host still holds what the webview holds.** It can approve its own requests
  through `approvalDecide` and so use the stored credentials while it runs, without reading them
  (the [code-injection record](2026-12-15-code-injection-into-the-macos-host.md)).
- **The stored token stays bound to no issuer.** With one issuer compiled in, there is nothing to
  bind it to.

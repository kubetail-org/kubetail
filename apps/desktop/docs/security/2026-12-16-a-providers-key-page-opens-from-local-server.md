# Security record — a provider's key page opens from Local-Server, 16 December 2026

**Subject:** onboarding's Anthropic key dialog links to the Anthropic Console's key settings.
Local-Server opens the page in the browser, as it opens OpenRouter's key settings and ChatGPT's
usage settings. The living model is [security-model.md](../security-model.md) (CRED-36).

## What changes

- New GraphQL: `modelProviderKeysOpen(providerID:)`. It opens the page where the user makes the
  provider's API key, and is refused (`KUBETAIL_VALIDATION_ERROR`) for a provider with none.
- One address, a constant in `providercredentials` (`KeysURL`):
  `https://console.anthropic.com/settings/keys` for `anthropic`.
- The webview calls it from the *Get a key from the Anthropic Console* link under the key box of
  `ProviderSetupForm`, through `useOpenModelProviderKeys` (`src/lib/provider-credentials.tsx`).

## What holds

- **The webview names a provider, never an address.** The mutation takes a provider id, and
  Local-Server maps it to a constant or refuses it; an id that looks like a URL opens nothing
  (`TestModelProviderKeysOpen`, `TestKeysURL`).
- **No new way to open a URL reaches the webview.** The browser is opened by `OpenURL`, which no
  caller hands an address.
- **The link touches no key.** It is drawn beside the key box and sends only the provider id
  (`opens the Anthropic Console through Local-Server, naming only the provider`).

## What does not hold

- **Code running in the webview can open the page at will**, as it can call every other mutation.
  It opens one fixed vendor page and nothing else.

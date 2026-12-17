# Security record — provider keys saved from onboarding, 16 December 2026

**Subject:** the first-launch onboarding screen connects model providers from dialogs: a
connector's sign-in, a host provider's switch, and a keyed provider's API key. This record extends
[saved provider keys](2026-11-20-saved-provider-keys.md), whose properties all still hold. The
living model is [security-model.md](../security-model.md).

## What changes

- **The key box is drawn in a second place.** Onboarding's key dialogs (Anthropic, every plain key
  provider, and the *API key* tab of Google, for `gemini`, and of OpenRouter) render
  `ProviderSetupForm` (`src/components/settings/provider-setup-form.tsx`), moved up from the
  Settings dialog's folder so another area can draw it. It stays the webview's one box a secret is
  typed into: onboarding adds no input of its own.
- **The form draws a lone source without its radio**, and takes a placeholder and a line of help
  under the key box. Neither is a secret, and neither touches the key's path.
- **The ChatGPT plan's confirmation and the connectors' failure wording are shared** with
  onboarding (`src/lib/chatgpt-plan-confirm.ts`, `failureText` in `src/lib/connectors.tsx`).
  Neither holds a credential.

## What holds

- **The key's path is unchanged.** It lives in `ApiKeyForm`'s state alone, leaves through
  `useProviderCredentials().saveKey`, which calls `client.mutation(...).toPromise()`, and is cleared
  on a save or a close. Onboarding passes a function that names the provider and hands the key on;
  it keeps no key in its own state (`saves an Anthropic key through the form, which shows its
  placeholder and keeps no key`, `saves a key through the hook, then clears the box and closes`).
- **A failed save shows `SAVE_FAILURES` and keeps the key in the form only**
  (`keeps the key in the form and says why when a save fails`).
- **No URL is opened by the webview.** A sign-in calls the connector's own mutation, and the Local
  Server opens the browser, as from Settings.

## What does not hold

The record this extends still lists what does not hold: code in the webview can replace or remove
any key, a key is used unchecked, and a removed key stays live at its vendor.

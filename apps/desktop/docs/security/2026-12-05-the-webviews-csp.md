# Security record — the webview's CSP, 5 December 2026

**Subject:** the production CSP in `src-tauri/tauri.conf.json`, the containment for a page that
holds the whole cluster surface ([WEB-1](../security-model/webview.md#web-1),
[WEB-15](../security-model/webview.md#web-15)). Its first review of its own since the
[4 September review](2026-09-04-security-review.md). The living model is
[webview.md](../security-model/webview.md).

## How it was checked

- The built bundle was searched for `data:` and `blob:` URLs, fetches, workers and HTML sinks.
- A Linux release build ran on WebKitGTK 2.54 with a probe that wrote engine facts, sinks and
  deliberate violations to the webview log.
- The built bundle ran in headless Chromium, WebView2's engine, served with the CSP as Tauri
  sends it: a hash for the inline script and a nonce for the inline style.
- The webview's unit suite ran with `Object.prototype` frozen.

WKWebView and WebView2 themselves were not run.

## Findings and dispositions

| Finding | Disposition |
| --- | --- |
| `default-src 'self'` admitted workers, media, manifests and child frames, though nothing uses them. | **Fixed.** `default-src 'none'`; each directive names only what the bundle loads. `worker-src 'none'` is named, since a worker falls back to `script-src` before `default-src`. |
| `img-src` admitted `asset:`, `http://asset.localhost` and `blob:`, which nothing uses. `data:` held two boot-mark SVGs Vite inlined; `font-src data:` held nothing. | **Fixed.** All removed; Vite inlines no asset. |
| `connect-src 'self'` served one fetch: Vite's module preload polyfill, which no supported engine needs. | **Fixed.** Removed, with the polyfill. |
| `style-src-elem 'self'` shadowed the nonce Tauri adds to `style-src` for `index.html`'s inline style, so every release build refused the boot mark's style. | **Fixed.** `style-src-elem` removed. |
| `style-src-attr 'unsafe-inline'`, the policy's one `unsafe-*`. React's `style` props go through the CSSOM and never needed it. The log viewer's colours did: Chromium applies the page's CSP to the inert `DOMParser` document. | **Fixed.** Removed. The log viewer takes style objects from fancy-ansi 0.3.0's `toRuns()` and applies them as React `style` props, through the CSSOM ([WEB-20](../security-model/webview.md#web-20)). |
| Base UI's select popup and scroll area render a `<style>` element for one scrollbar rule, which `style-src 'self'` refuses. | **Fixed.** The root route's `CSPProvider` turns the element off, and `index.css` holds the rule ([WEB-20](../security-model/webview.md#web-20)). |
| No HTML sink was refused at runtime; WEB-4 rested on lint, which sees no dependency. Two sinks ran: micromark's entity decoder and the log viewer's parse. Both are gone: the decoder resolves to its table build, and the log viewer reads `toRuns()`. | **Fixed** where the engine has Trusted Types ([WEB-21](../security-model/webview.md#web-21)); **By decision** where it does not ([WEB-22](../security-model/webview.md#web-22)). |
| A refused load left no record. | **Fixed.** Each violation is written to the webview log at `error`, by a script the host injects before the page loads ([WEB-19](../security-model/webview.md#web-19)). |
| `freezePrototype` was off. | **Fixed** ([WEB-23](../security-model/webview.md#web-23)). |
| The test checked part of the policy. | **Fixed.** `production_csp_is_exactly_the_reviewed_policy` compares the whole map. |

`media-src` and `manifest-src` are not named: `default-src 'none'` refuses them.

## The policy as shipped

```
default-src 'none'; script-src 'self' <hash>; style-src 'self' <nonce>;
require-trusted-types-for 'script'; trusted-types 'none'; img-src 'self'; font-src 'self';
connect-src ipc: http://ipc.localhost; object-src 'none'; base-uri 'none'; frame-src 'none';
worker-src 'none'; form-action 'none'
```

Tauri adds the hash of `index.html`'s inline script and a nonce for its inline style at build
time. Its injected scripts use no HTML sink.

## Residuals

- The policy as WKWebView and WebView2 receive it is not yet checked in a release build. Recorded
  in [TODO](../TODO.md#security).
- The startup screens ran under the policy; the rest of the UI ran in unit tests, not in an
  engine. A refused load in the field now reaches the log.
- On an engine without Trusted Types, an HTML sink is held by lint alone.
- A page that runs script can replace the IPC the violation record is sent through.

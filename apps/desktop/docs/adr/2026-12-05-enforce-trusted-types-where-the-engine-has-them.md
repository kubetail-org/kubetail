---
title: Enforce Trusted Types where the engine has them
date: 2026-12-05
scope: cross-cutting
status: Accepted
---

# Enforce Trusted Types where the engine has them

## Context

The webview renders no HTML from cluster data, and lint rules hold that (WEB-4, WEB-5). Nothing
held it at runtime: a dependency, or code that slips past the lint, could still write a string to
`innerHTML`. A page that runs script holds the whole cluster surface, so the CSP is the
containment.

Trusted Types make the engine refuse a string at an HTML or script sink. Engines differ: WebView2
and WebKitGTK 2.54 enforce them; an older WebKit ignores the directives. The app ships on all
three platforms, and their engines come from the system.

The bundle had two sinks that run. micromark decodes `&name;` through
`decode-named-character-reference`, whose browser build writes to `innerHTML`. The log viewer
parses fancy-ansi's escaped output in an inert `DOMParser` document.

## Decision

The production CSP sets `require-trusted-types-for 'script'` and `trusted-types 'none'`: no
code can create a policy. `vite/resolve-entity-decoder.ts` resolves
`decode-named-character-reference` to its default build, which looks names up in a table. The log viewer takes runs of text and style
objects from fancy-ansi's `toRuns()` (0.3.0), so it parses no HTML.

An engine without Trusted Types runs the app without them, holding the same lint rules. The app
does not refuse to start there.

## Alternatives considered

- **Leave the sinks to the lint rules.** Lint sees `src/` alone, not a dependency.
- **Refuse to run on an engine without Trusted Types.** The engine is the system's. Refusing would
  cut off users on an older macOS or Linux distribution for a second fence over a first that
  holds.
- **A policy, `ansi`, for the log viewer's parse.** It worked, but kept an HTML sink and a
  pass-through policy whose safety rested on fancy-ansi escaping its input. `toRuns()` removes
  the sink.

## Consequences

On an engine that enforces them, a new HTML sink fails at runtime and reports a `csp` record in
the webview log (WEB-19). A sink would need a policy, and adding one is a security change:
`production_csp_is_exactly_the_reviewed_policy` pins `trusted-types 'none'`.

On an engine that does not, an HTML sink is held by the lint rules alone, as before.

## Revisit when

Every engine the app supports enforces Trusted Types: then the residual goes, and the app could
refuse an engine without them.

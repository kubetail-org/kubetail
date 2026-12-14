---
title: Name a model provider ModelProvider where it is saved or on the wire
date: 2026-12-01
scope: cross-cutting
status: Accepted
---

# Name a model provider ModelProvider where it is saved or on the wire

## Context

In the desktop app, "provider" has meant a model provider: a service the app sends chats to, such
as Anthropic, OpenAI or Ollama. The code called it plain "provider" everywhere.

"Provider" is a common word in a Kubernetes app. The app already signs in to Kubetail Cloud and
Google, whose OAuth rows in `oauth_connections` key on a `provider` column, and cloud providers
(EKS, GKE) are likely to join. A plain "provider" grows ambiguous as they do.

Most names can change at any time. A few are saved on the user's disk, and after the first
`desktop/v*` release changing one takes a migration. Two used the plain word:

- the setting key `providers.<id>.enabled` in `app.db`'s `settings`;
- the value `'provider'` in `tool_calls.runs_on`, inside a CHECK constraint, which SQLite can
  change only by rebuilding the table.

The GraphQL schema is not saved, but it is the vocabulary the webview and its tests speak.

## Decision

**A name that is saved or on the GraphQL wire says `ModelProvider` when it means a model
provider.** Until the first release this was an edit to `0001_init.sql`; after it, a migration.

- The setting key is `model_providers.<id>.enabled` (`services/settings/providers.go`, and the
  bounds of `stmtSelectProviderSwitches`).
- `tool_calls.runs_on` holds `'local_server'` or `'model_provider'`.
- **What `app.db` saves spells it in snake case**, as its columns are named: a multi-word segment
  of a setting key is snake case. The key never reaches the wire, which speaks camel case.
- The GraphQL types are `ModelProvider`, `ModelProviderCredentialState`,
  `ModelProviderCredentialSource` and `ModelProviderKeyFailure`; the operations are
  `modelProviderKeySave`, `modelProviderKeyDelete`, `modelProviderEnabledSet` and
  `modelProviderCredentialsStateWatch`; `ToolCallRunsOn` is `LocalServer` or `ModelProvider`; the
  error codes are `KUBETAIL_MODEL_PROVIDER_KEY_NOT_SAVED` and `…_NOT_DELETED`.

**A name whose neighbours already say which provider keeps the plain word**: Go names in the
`llm` package (`llm.Provider`), the `runs.provider` and `llm_calls.provider` columns, the
`provider` field of `Model` and `ChatMessage`, and every `providerID` beside a `modelID`
(`chatSend`, `incidentTriage`, the `monitoring.triage.model` setting). `oauth_connections.provider`
is a sign-in provider, and keeps its name.

## Alternatives considered

- **Keep plain "provider" and rename when a second kind arrives.** By then the setting key and the
  CHECK constraint are on disk, and each needs a migration, the constraint a table rebuild.
- **`modelProviders.<id>.enabled`, in the wire's camel case.** It would spell the concept two
  ways in one database, beside `'model_provider'`, and only the Local Server reads the key.
- **Rename every use, Go and columns included.** `llm.ModelProvider` repeats its package, and a
  `provider` column beside `model` and `effort` is already clear. A column rename is a one-line
  migration later, if one is ever needed.

## Consequences

- The saved names and the wire say what kind of provider they mean, and a later kind of provider
  takes its own prefix without a migration of these.
- The vocabulary is mixed: `ModelProvider` on the wire and in saved values, `provider` in Go and
  in fields beside a model. A new saved name or GraphQL type for a model provider follows this
  ADR; a field beside a model may keep `provider`.
- `stmtSelectProviderSwitches` spells the key prefix out as its bounds. A change to the prefix
  changes both, or every provider reads as on; `TestSetProviderEnabledWritesOneProvider` pins them together.

# Model providers and what leaves the machine

[← Security model](../security-model.md)

A chat sends its transcript to the model provider the user picked for that send. The user's own send is the gesture that lets data leave, and the transcript shows what the model read, searched and ran. This subject lists what rides along with a send: the cluster card, the dashboard's view, KubeQuery results, a subagent's brief and a web search's query. It also covers how a provider key is read, kept out of the environment and the launch strings, and redacted wherever it appears. The defence is against text an attacker plants in cluster data or model output, and against another process of this user reading a key. It assumes the user trusts the provider they picked, under that provider's or their own account's retention terms.

The first subagent's review is [the general agent](../security/2026-09-17-spawn-agent.md).

## Protections

| ID | Protection | Status | Residual |
| --- | --- | --- | --- |
| MODEL-1 | A chat's transcript leaves the machine, to the provider the user picked for each send. | **Pending rebuild**, was By decision | — |
| MODEL-2 | An injected instruction buys a misleading answer, a list of names, or a command the user reads before it runs, and nothing more. | **Pending rebuild**, was By decision | — |
| MODEL-3 | A send may name any provider, so a chat that switches vendor sends the new one its whole transcript. No provider's payloads reach another. | **Pending rebuild**, was By decision | — |
| MODEL-4 | OpenAI requests carry `store: false`. | **Pending rebuild**, was By decision | Anthropic retention is the account's. The other seven direct Chat Completions vendors are account-side only. |
| MODEL-5 | OpenRouter requests carry `provider.data_collection: deny`, which restricts routing to downstream providers OpenRouter classifies as not collecting user data. | **Pending rebuild**, was By decision | This is OpenRouter's classification, not zero retention. |
| MODEL-6 | OpenCode Go is a gateway rather than a vendor: the transcript reaches OpenCode's gateway and then the model's own provider. | **Pending rebuild**, was By decision | The transcript is retained per that model's published terms and monitored for abuse. |
| MODEL-7 | A request to xAI, Fireworks, OpenRouter, Mistral or OpenCode Go also carries the chat id, or a subagent's run id, as its affinity key. The key is a UUIDv7, which tells the vendor when the chat began and nothing else. | **Pending rebuild**, was By decision | — |
| MODEL-8 | A model whose entry states no output cap sends none. | **Pending rebuild**, was By decision | Its per-turn spend ceiling is the vendor's own. |
| MODEL-9 | A provider's key and a turn's body reach the provider's endpoint alone: no request to a model provider follows a redirect. | **Enforced** | — |
| MODEL-10 | The model reads the chat's cluster's cache, bodies included, unasked, through `KubeQuery`: up to 30,000 bytes inline and 8 MiB saved a call. | **By decision** | An off switch lands before a release build. |
| MODEL-11 | A KubeQuery statement writes nothing, opens no other file and leaves nothing for the next. | **Enforced** twice | — |
| MODEL-12 | A KubeQuery statement ends at its deadline and at its cache's clear. | **Enforced** | — |
| MODEL-13 | KubeQuery's functions bound their own work, since the deadline cannot interrupt them. | **Enforced** | — |
| MODEL-14 | A KubeQuery statement's temp disk is bounded by its deadline alone, a few hundred MB a call. | **By decision** | The row and byte limits trim the answer, not the work. No pragma caps a materialized subquery's temp storage. |
| MODEL-15 | A KubeQuery result is redacted as a command's output is, a JSON cell by its structure, and a spec change's diff is masked when it is written. | **Enforced** | An env value under an ordinary name, ConfigMap data and annotations are not redacted, as stated in the record. |
| MODEL-16 | A chat's KubeQuery reads its own cluster alone. | **Enforced** | — |
| MODEL-17 | A subagent starts under its parent run's mode and sandbox, as the transaction that inserts it reads them, and a set of either run reaches that run alone. | **Enforced** | A subagent can be looser than its parent, when the parent is set tighter after it started. |
| MODEL-18 | The model hands a task it wrote after reading the cluster to a subagent through `Agent`. The task is prose in the subagent's one message, after the chat's newest card. | **By decision** | — |
| MODEL-19 | The subagent holds every tool the parent holds but `Agent`, `Memory`, `LogsView` and `LogsWatch`, so depth is one. | **By decision** | — |
| MODEL-20 | A subagent's run is a committed row before it runs, and a start that fails leaves nothing running and no row behind. | **By decision** | — |
| MODEL-21 | A write failing in the subagent ends it alone, and no file stamp crosses between the subagent and its parent. | **By decision** | — |
| MODEL-22 | A question carries a cluster card to the provider the user picked: cluster data the user did not type. The card holds the cluster's display name and kube-context, the server version, the connection verdict and TLS posture, the freshness verdict with the timestamp the app last saw the cluster live, namespace names and the API groups served. | **Pending rebuild**, was By decision | — |
| MODEL-23 | The cluster card leaves out the endpoint, the principal and every count. | **Pending rebuild**, was By decision | — |
| MODEL-24 | The cluster card is bounded at 4 KiB. | **Pending rebuild**, was By decision | — |
| MODEL-25 | The cluster card carries names and Local-Server's own reasons, never a message from the cluster. Every value is an escaped JSON string, so none can close the block or end the fence. | **Pending rebuild**, was By decision | — |
| MODEL-26 | A transcript sent to a platform leaves the machine to the user's own cloud account, under that account's logging and retention. | **Pending rebuild**, was By decision | — |
| MODEL-27 | Local-Server can sign outbound model requests with the user's own cloud identity (AWS, Google, Entra ID) to a platform's own endpoints. It does so for no platform until a setting turns one on. | **Pending rebuild**, was By decision | The setting is not built. |
| MODEL-28 | A provider key is read from the environment and taken out of it before anything can exec. | **Enforced** | — |
| MODEL-29 | A provider key is taken out of the launch strings the kernel keeps, which another process of this user can read. | **Enforced** on macOS and Linux | — |
| MODEL-30 | A `--keys-fd` flag naming anything but a readable pipe stops the start, rather than run without the keys. | **Enforced** on macOS and Linux | — |
| MODEL-31 | Every SDK client reads nothing from the environment or the on-disk profile, under every variable its credential chain consults. | **Enforced** | — |
| MODEL-32 | The OpenAI SDK's one reader of its environment defaults is never built. No package but `llm` builds a client, and no other file of the module imports a model SDK. | **Enforced** | — |
| MODEL-33 | The launch's login shell is asked for every provider key too, apart from the allowlist, and a key the launch set wins. | **Enforced** | A startup file chooses the key, the trust a terminal launch gives it. |
| MODEL-34 | No key the login shell answers is set on the process or inherited by a child. | **Enforced** | — |
| MODEL-35 | Redaction knows every provider key by value, whatever its shape. | **Enforced** | — |
| MODEL-36 | No keyed provider's catalog is discovered: each is written, and every base URL but Ollama's is a constant. | **Enforced** | — |
| MODEL-37 | Local-Server sends Ollama nothing until the user turns it on, and a switch value it cannot use is off. Then its catalog read sends nothing but `GET /api/tags` and, per model listed without capabilities, `POST /api/show` naming it, with no key. | **Enforced** | Turning Ollama off stops new turns; a turn already running sends its later rounds to the daemon until it ends. |
| MODEL-38 | A cloud-backed Ollama model is never listed. A model with a `remote_host` runs on Ollama's servers, and a transcript sent to it would leave the machine through an account the user never keyed. | **Enforced** | — |
| MODEL-39 | `OLLAMA_HOST` is honoured wherever it points. | **By decision** | A remote host receives the transcript over plain HTTP unless `OLLAMA_HOST` names `https`. |
| MODEL-40 | `OLLAMA_HOST` is on the macOS shell-environment allowlist. | **Enforced** | — |
| MODEL-41 | `GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_LOCATION` and `CLOUDSDK_ACTIVE_CONFIG_NAME` are on the macOS shell-environment allowlist. | **Enforced** | — |
| MODEL-42 | A provider's error is stored as its status, type and code, never its response body. | **Enforced** | — |
| MODEL-43 | A model's query leaves the machine to its provider's search backend, on every turn of a Claude model on the Anthropic provider, capped at 5 per turn. | **By decision** | — |
| MODEL-44 | The transcript draws every search query the client was told of, and the sources beside it, so the user sees what went. | **By decision** | — |
| MODEL-45 | The search is the model's direct call, never a code-execution container's. Every Claude model is offered it, and no other provider's list but the fake's names a vendor's tool. | **By decision** | — |
| MODEL-46 | A subagent's gated calls wait on the user. | **Enforced** | — |
| MODEL-47 | A subagent's web searches, like the parent's, do not wait on the user. A subagent's search is the provider's, approved by no one, on a turn's search budget of its own. | **By decision** | — |
| MODEL-48 | The model puts a subagent on any model of its provider that takes tools, one the user did not pick and which may cost more. | **By decision** | — |
| MODEL-49 | At most 4 agents of 16 calls each run at once in a chat, and 16 background agents and commands in the app. | **By decision** | — |
| MODEL-50 | An agent runs in the background: its requests wait on the user whatever the parent is doing, several at once and out of view. | **By decision** | — |
| MODEL-51 | A waiting request is docked in view above the composer; the chat list points to one and never approves it, and Approve arms 500ms after it appears. | **By decision** | — |
| MODEL-52 | A background agent's report reaches the model as a notice in a user message, escaped in its notice. | **By decision** | — |
| MODEL-53 | A background agent's end starts a turn only under a user's send, and no chain runs past the turn an agent's end starts. | **By decision** | — |
| MODEL-54 | A Cancel leaves a background agent running. | **By decision** | The model can speak again after a Cancel, when an agent the send launched ends after it. |
| MODEL-55 | A subagent's `TaskStop` reaches only its own tasks. | **By decision** | — |
| MODEL-56 | A dashboard send's View names a kind and an open object only as the chat's cluster's cache holds them. The webview sends the kind's name and the object's uid. An object the cache no longer holds is named not found. A kind the cache cannot say of, or not in time, is left out, an object so is named by its uid alone, and the part says it was cut. The page, the namespace scope, the tab and the filter are the send's. | **Enforced** | A script in the webview could still name any kind and object the cache holds. |
| MODEL-57 | A dashboard send's status labels and event messages reach the model stripped, redacted, escaped and capped, its whole dashboard part at 2 KiB. | **Enforced** | Redaction is hygiene, never a boundary: the object is the one the user opened. |
| MODEL-58 | A dashboard's view goes into its send's context block, which a question stores only when the whole rendered context differs from the chat's newest block or it attaches (MODEL-60). A subagent's brief and a notice turn drop it, and a replay ignores it. | **Enforced** | The question stays in the transcript, so every later send carries it, to whichever provider that send names (MODEL-3). |
| MODEL-59 | A file or folder the user attaches reaches the model as its path alone, in its send's context block: Local-Server opens no attached file, and an attachment grants nothing. The model reads a file with `Read`, whose rules the attachment leaves as they are (FILE-2, FILE-15). A path `Read` would not take as written (FILE-4) refuses the send and names it. | **Enforced** | The path reaches the provider. A script in the webview could name any path, which reads nothing by itself. |
| MODEL-60 | An attachment rides its own message, which always carries its context block: a later send, a notice turn and a subagent's brief carry none. A held send's Retry resends it, and a Reload sends its question's again; Ask again and an Edit send none. | **Enforced** | The question stays in the transcript, so every later send carries it, to whichever provider that send names (MODEL-3). |
| MODEL-61 | A chat's model is the one the user last picked in its composer, and a notice turn sends the chat's history to that model's provider with no send. Only a pick in the picker sets it. | **By decision** | A pick in one window is not seen by a send another window makes first: that send runs on the model it shows. |

## Evidence

### MODEL-1

- **Where:** `local-server/internal/llm`, `local-server/internal/agent/chat`
- **Records:** [model provider egress](../security/2026-09-11-model-provider-egress.md), widened by [cloud providers from the environment](../security/2026-09-12-cloud-providers-from-the-environment.md) and [cloud platforms](../security/2026-09-13-cloud-platforms.md)
- Note: the user's own send is the gesture.
- Note: this row stays **Pending rebuild** for the tools it describes. MODEL-2 through MODEL-8 come from the same source row.

### MODEL-2

- **Where:** `local-server/internal/llm`, `local-server/internal/agent/chat`
- **Records:** [tools on the Responses API](../security/2026-09-18-tools-on-the-responses-api.md), [the shell tool](../security/2026-09-18-shell-tool.md)
- Note: the model's cluster tool lists names from the local mirror (the row below).
- Note: the model's bash tool runs only what the user approved, on the Anthropic and OpenAI providers alike.
- Note: on the OpenAI provider the command is a list of them, each read alone.

### MODEL-3

- **Where:** `local-server/internal/llm`, `local-server/internal/agent/chat`
- **Records:** [a chat switches vendor](../security/2026-09-25-a-chat-switches-vendor.md)
- `TestAChatMovesAcrossDialects`, `TestEveryDialectReplaysEveryOtherDialectsTurn` — a chat that switches vendor sends the new one its whole transcript, and no provider's payloads reach another.

### MODEL-4

- **Where:** `local-server/internal/llm`, `local-server/internal/agent/chat`
- `TestResponsesStreamsAReplyAndRecordsIt` — OpenAI requests carry `store: false`.

### MODEL-5

- **Where:** `local-server/internal/llm`, `local-server/internal/agent/chat`
- `TestOpenRouterProviderDeniesDataCollection` — OpenRouter requests carry `provider.data_collection: deny`.

### MODEL-6

- **Where:** `local-server/internal/llm`, `local-server/internal/agent/chat`
- Note: OpenCode calls its gateway Console.
- Note: the model's published terms are 0–30 days of retention, with training off by default.

### MODEL-7

- **Where:** `local-server/internal/llm`, `local-server/internal/agent/chat`
- `TestChatCompletionsSendsTheAffinityKeyWhereTheRowSaysIt` — the affinity key is sent to the vendors whose row says it.

### MODEL-8

- **Where:** `local-server/internal/llm`, `local-server/internal/agent/chat`

### MODEL-9

- **Where:** `local-server/internal/llm/helpers.go`
- `TestEveryDialectFollowsNoRedirect` — no request to a model provider follows a redirect.

### MODEL-10

- **Where:** `local-server/internal/tools/kubequery`, `local-server/internal/services/cluster/internal/kubestore/query.go`
- **Records:** [KubeQuery reads without asking](../../../../local-server/docs/adr/2026-09-27-kubequery-reads-without-asking.md), recorded in [KubeQuery reads the mirror](../security/2026-09-27-kubequery-reads-the-mirror.md), [TODO](../TODO.md#security)
- Note: the send is the gesture.
- Note: the transcript shows every query and what it read.
- Note: a deleted top-level object keeps its last body, up to 64 KiB compressed, until a history sweep drops it, which runs when the cache opens and hourly while it is open: past 30 days, past the newest 13,000 or past the body budget. A cache the app has not opened keeps it on disk however long it stays closed. So KubeQuery reads a ConfigMap's values after it has left the cluster. The body is stored redacted as a live one is ([DATA-1](cluster-data.md#data-1)), and KubeQuery masks what its renderer finds ([kubequery reads the mirror](../security/2026-09-27-kubequery-reads-the-mirror.md)); a ConfigMap's ordinary values are neither.
- Note: an event's reason and message are read after the cluster expires it, for as long as [DATA-11](cluster-data.md#data-11) keeps its row: until a history sweep finds it 30 days past when the cache saw it go, or outside the newest 50,000 `Warning` events and 100,000 others. The cache stores the message as the cluster wrote it. KubeQuery's renderer masks the credentials `safe.Redact` recognizes in it, and passes the rest of the text on.
- `TestADeletedSecretsBodyIsRedacted` — a deleted Secret's kept body holds no value.

### MODEL-11

- **Where:** `local-server/internal/services/cluster/internal/kubestore/query.go`, `local-server/internal/lib/sqlitepool`
- `TestAQueryConnectionCannotWrite`, `TestAQueryConnectionCannotAttach`, `TestAQueryConnectionLeavesNothingForTheNext` — enforced by the connection.
- `TestOnlyAQueryRuns`, `TestACommentCannotEscapeTheWrap`, `TestASemicolonBeforeTheEndIsRefused` — enforced by the wrap.
- Note: the wrap prepares the statement as a subquery before anything else, so no pragma compiles.

### MODEL-12

- **Where:** `local-server/internal/services/cluster/internal/kubestore/query.go`
- `TestADeadlinePastTheFirstRowInterruptsTheQuery`, `TestAQueryInterruptedByAClearAnswersErrCleared` — the deadline and the clear each interrupt a running query.
- Note: the wrap runs the whole statement in the one step modernc interrupts.

### MODEL-13

- **Where:** `local-server/internal/services/cluster/internal/kubestore/query.go`, `local-server/internal/services/cluster/internal/kubestore/quantity.go`
- **Records:** [ADR](../../../../local-server/docs/adr/2026-09-27-kubequery-reads-tables-written-with-the-object.md)
- `TestBodyStopsAtTheLengthLimit`, `TestQuantityOnAQueryConnection`, `TestParseQuantityRefusesWhatItCannotAfford` — the limits of `body()` and `quantity()`.
- Note: `body()` inflates at most 16 MiB.
- Note: `quantity()` refuses text past 64 bytes or an exponent past ±1,000 before it parses.
- Note: no function a statement can call parses a body, per the ADR.

### MODEL-14

- **Where:** `local-server/internal/services/cluster/internal/kubestore/query.go`
- **Records:** [KubeQuery reads views on a connection of its own](../../../../local-server/docs/adr/2026-09-27-kubequery-reads-views-on-a-connection-of-its-own.md), stated in [KubeQuery reads the mirror](../security/2026-09-27-kubequery-reads-the-mirror.md)

### MODEL-15

- **Where:** `local-server/internal/tools/kubequery`, `local-server/internal/lib/safe/json.go`, `local-server/internal/services/cluster/internal/kubestore/specdiff.go`
- **Records:** [A spec change's diff](../security/2026-11-30-a-spec-changes-diff.md)
- `TestEveryTextCellIsRedacted` — every text cell of a result is redacted.
- `TestRedactJSONReadsEscapedLines`, `TestRedactJSONRedactsACredentialMember`, `TestRedactJSONRedactsANamedValue` — a JSON cell is redacted by its structure.
- `TestADiffMasksCredentials`, `TestADiffsCredentialsReachNoQuery` — a diff's values are masked before they are stored, so a scalar a query picks out of an entry, which has no key left for the renderer to read, holds no credential.
- `TestAPathRedactsAKeyAndAnItemsName`, `TestASpecChangesCredentialsReachNoAnswer` — a diff's path is redacted segment by segment, and no answer holds a credential in a value or a path.
- Note: a diff of a value under an ordinary name is stored as it is, as a body's is.

### MODEL-16

- **Where:** `local-server/internal/agent/chat/turn.go`, `local-server/internal/tools/kubequery/cluster.go`
- `TestATurnsRuntimeIsItsChatsCluster`, `TestASubagentsRuntimeIsItsChatsCluster` — a turn's runtime and a subagent's each carry the chat's stored cluster.
- Note: the tool reads `Runtime.ClusterID`, which `agent/chat` sets from the chat's stored cluster (`chatOf`), for a turn and its subagents alike.

### MODEL-17

- **Where:** `local-server/internal/run/session`, `local-server/internal/agent/chat/subagent.go`
- **Records:** [a run holds the settings it started with](../security/2026-12-22-a-run-holds-the-settings-it-started-with.md)
- `TestASubagentStartsWithItsParentRunsSettings`, `TestASubagentsBriefSaysWhatItsInsertRead` — its record is its parent run's, whatever the chat became since.
- `TestASetReachesARunningSubagentAlone`, `TestASetOfARunsModeReachesThatRunAlone` — a set reaches one run.
- `TestNarrowKeepsTheParentsIdentity` — its session keeps the kind and folders it is built with.
- Note: a subagent's session is `session.Narrow` of the session of its own run.

### MODEL-18

- **Where:** `local-server/internal/tools/agent`, `local-server/internal/agent/chat/subagent.go`
- **Records:** [an agent is a tool in the box](../../../../local-server/docs/adr/2026-09-25-an-agent-is-a-tool-in-the-box.md), recorded in [the Agent tool](../security/2026-09-25-agent-tool.md), [an agent runs in the background](../adr/2026-09-25-an-agent-runs-in-the-background.md), [background agents](../security/2026-09-25-background-agents.md)
- `TestTheSubagentsMessageIsTheNewestCardThenThePrompt` — the brief.
- `TestTheSubagentsPromptIsAssembledInOrder` — what the subagent is told.
- Note: the brief is guarded by the prompt, and the gate is the bound.
- Note: every gated call of the subagent waits on the user, on a request that says an agent asks.
- Note: the subagent runs in the background.

### MODEL-19

- **Where:** `local-server/internal/tools/agent`, `local-server/internal/agent/chat/subagent.go`
- **Records:** [an agent is a tool in the box](../../../../local-server/docs/adr/2026-09-25-an-agent-is-a-tool-in-the-box.md), recorded in [the Agent tool](../security/2026-09-25-agent-tool.md)
- `TestTheSubagentIsOfferedEveryToolButAgentAndMemory`, `TestASubagentAskingToSpawnIsRefused` — depth is one.

### MODEL-20

- **Where:** `local-server/internal/tools/agent`, `local-server/internal/agent/chat/subagent.go`
- **Records:** [an agent is a tool in the box](../../../../local-server/docs/adr/2026-09-25-an-agent-is-a-tool-in-the-box.md), recorded in [the Agent tool](../security/2026-09-25-agent-tool.md)
- `TestTheLinkIsOnDiskBeforeTheSubagentRuns` — the subagent's run is a committed row before it runs.
- `TestAFailedStartAnswersCouldNotStartAndTheTurnGoesOn`, `TestACancelDuringTheStartStartsNothing`, `TestAFailedStartTakesBackTheRunAndTheLink` — a start that fails leaves nothing running and no row behind.

### MODEL-21

- **Where:** `local-server/internal/tools/agent`, `local-server/internal/agent/chat/subagent.go`
- **Records:** [an agent is a tool in the box](../../../../local-server/docs/adr/2026-09-25-an-agent-is-a-tool-in-the-box.md), recorded in [the Agent tool](../security/2026-09-25-agent-tool.md)
- `TestAWriteFailedInASubagentFailsItAlone` — a write failing in the subagent ends it alone.
- `TestASubagentsStampsAreItsOwn` — no file stamp crosses between the two.

### MODEL-22

- **Where:** `local-server/internal/services/cluster/clustercard`, `local-server/internal/agent/chat`
- **Records:** [the cluster card rides the user message](../../../../local-server/docs/adr/2026-09-13-the-cluster-card-rides-the-user-message.md), recorded in [model provider egress](../security/2026-09-11-model-provider-egress.md)
- Note: the card is a fenced JSON object in one `context` block, wrapped in `<context>` tags by `llm` on the wire.
- Note: the transcript does not draw it.

### MODEL-23

- **Where:** `local-server/internal/services/cluster/clustercard`, `local-server/internal/agent/chat`
- **Records:** [the cluster card carries no counts](../../../../local-server/docs/adr/2026-09-14-the-cluster-card-carries-no-counts.md)

### MODEL-24

- **Where:** `local-server/internal/services/cluster/clustercard`, `local-server/internal/agent/chat`
- `TestRenderAdversarialLengthsStayUnderBudget` — the card stays under 4 KiB.

### MODEL-25

- **Where:** `local-server/internal/services/cluster/clustercard`, `local-server/internal/agent/chat`
- `TestRenderKeepsEveryValueInsideTheShape` — no value can close the block or end the fence.

### MODEL-26

- **Records:** [cloud platforms](../security/2026-09-13-cloud-platforms.md)
- Note: was in `local-server/internal/llm/platforms/{bedrock,vertex,foundry}.go`.
- Note: the record states each platform's published position.
- Note: Bedrock stores prompts only with model invocation logging on, and its Responses API keeps no state (the row omits `store`).
- Note: Vertex's partner-model terms are the project's.
- Note: a Foundry Claude deployment hosted on Azure keeps prompts in Azure and sends Anthropic usage metadata and safety-flagged content alone.
- Note: a Foundry Claude deployment hosted on Anthropic is under Anthropic's terms.

### MODEL-27

- `TestEveryRowIsWhole` — the registry's table is the vendor rows alone.
- `TestEveryCellRoutesAndSignsAsThePlatformDoes` — the path and the credential under every auth.
- `TestEveryCellTakesNothingFromTheEnvironment` — the vendors' variables reach no request under any auth.
- Note: was in `local-server/internal/llm/platforms/`.
- Note: the decision is *a platform is a setting, and its SDK's conventions*.
- Note: a cluster credential and a model credential are the same identity on these platforms, so neither a chain's presence nor a platform's own variables are consent. The setting is.

### MODEL-28

- **Where:** `local-server/config.go`, `local-server/main.go`
- `TestConfigFromArgsReadsTheProviderKeys` — the read of every key variable in `catalog.KeyVars()`.
- `TestTakeProviderKeysClearsOnlyTheTable` — the clear of exactly the table's variables, with the config still holding the key and another variable untouched.
- Note: `catalog.KeyVars()` names eleven variables: `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`, `GROQ_API_KEY`, `MISTRAL_API_KEY`, `DEEPSEEK_API_KEY`, `XAI_API_KEY`, `OPENROUTER_API_KEY`, `TOGETHER_API_KEY`, `FIREWORKS_API_KEY`, `OPENCODE_GO_API_KEY`.
- Note: the table grows with the rows.

### MODEL-29

- **Where:** `local-server/scrubexec_unix.go`, `local-server/main.go`
- **Records:** [provider keys leave the launch strings](../security/2026-10-28-provider-keys-leave-the-launch-strings.md)
- `TestTheReexecKeepsTheKeyOutOfTheLaunchStrings` — reads the re-exec'd process's launch strings through each reader and finds neither the name nor the value, with the key still held as the provider's environment key.
- `TestAKeyInTheEnvironmentIsMovedToThePipe` — argv carries the pipe's number and never a key.
- Note: on macOS and Linux a Local-Server started with a key variable set writes the keys to a pipe and execs itself once, first thing in `main`.
- Note: the re-exec leaves the key variables out and passes `--keys-fd` naming the pipe, so `kern.procargs2` and `/proc/<pid>/environ` answer without them.
- Note: Windows has no exec and no reader of another process's launch environment.

### MODEL-30

- **Where:** `local-server/scrubexec_unix.go`, `local-server/main.go`
- **Records:** [provider keys leave the launch strings](../security/2026-10-28-provider-keys-leave-the-launch-strings.md)
- `TestABadKeysFDStopsTheServer`, `TestAKeysFDThatIsNotAPipeIsAnError` — a flag naming anything but a readable pipe stops the start.

### MODEL-31

- **Where:** `local-server/internal/llm`
- `TestMessagesClientTakesNothingFromTheEnvironment`, `TestResponsesClientTakesNothingFromTheEnvironment`, `TestChatCompletionsClientTakesNothingFromTheEnvironment` — every SDK client reads nothing from the environment or the on-disk profile, under every variable its credential chain consults.
- Note: the platforms' credential chains return with their rows.

### MODEL-32

- **Where:** `local-server/internal/llm`
- `TestNoDialectReadsTheSDKsEnvironmentDefaults` — walks the dialect files for a call to `openai.NewClient` or `openai.DefaultClientOptions`, and every tool's wire file for any client or service constructor of either SDK.
- `TestOnlyAWireFileImportsAModelSDK` — keeps every other file of the module from importing an SDK at all.
- Note: the OpenAI SDK has no public switch that skips its defaults, so the guarantee is that its one reader of them is never built.

### MODEL-33

- **Where:** `local-server/internal/app/userenv.go`, `local-server/internal/app/userenv_unix.go`
- **Records:** [provider keys from the login shell](../security/2026-10-07-provider-keys-from-the-login-shell.md)
- `TestResolveReadsTheKeysItIsAskedFor`, `TestNewTakesTheProviderKeysTheShellSets`, `TestWithShellKeysPrefersTheLaunch` — the login shell answers the keys apart from the allowlist, and one the launch set wins.

### MODEL-34

- **Where:** `local-server/internal/app/userenv.go`, `local-server/internal/app/userenv_unix.go`
- `TestAKeyFromTheShellIsRedactedAndNeverInherited` — no key the shell answers is set on the process or inherited by a child.

### MODEL-35

- **Where:** `local-server/internal/lib/safe`, `local-server/config.go`, `local-server/internal/app/userenv_unix.go`
- `TestConfigFromArgsRegistersEveryKeyWithTheRedactor` — every key read is registered before the logger exists.
- `TestAKeyFromTheShellIsRedactedAndNeverInherited` — every key the login shell answered is registered before `readStartupValues` logs, and no line it logs carries one.
- `TestSafeBlanksARegisteredValueWhereverItAppears`, `TestSafeBlanksALongKeyWholeWhenAShortOneIsInsideIt`, `TestSafeRegistersNoValueUnderSixteenBytes` — the blanking in prose, a URL and JSON, the span merge, and the floor.

### MODEL-36

- **Where:** `local-server/internal/agent/catalog/providers.go`
- `TestEveryKeyedProviderIsWhole` — every provider's dialect, base URL, key variable and catalog.
- `TestEachKeyedProviderIsWrittenAsItsRow` — each row's values.
- Note: both tests are in `catalog/providers_test.go`.
- Note: the keyed providers are data, so nothing is fetched before a send and no `GET /models` leaves the machine for one.
- Note: Ollama's base URL is the one `OLLAMA_HOST` names (MODEL-39); a debug build's base-URL override moves any row.

### MODEL-37

- **Where:** `local-server/internal/agent/catalog/ollama.go`, `local-server/internal/services/providercredentials/providercredentials.go`, `local-server/internal/services/settings/providers.go`
- **Records:** [keep Ollama off until the user turns it on](../../../../local-server/docs/adr/2026-12-01-keep-ollama-off-until-the-user-turns-it-on.md), [security record](../security/2026-12-01-ollama.md)
- `TestOllamaIsDialedOnlyOnceTurnedOn` — off, a stub daemon is asked nothing; on, its models are listed and a turn reaches it unsigned.
- `TestAProviderWithAHostStartsOff`, `TestAProviderCanStartOff`, `TestAProviderValueKubetailCannotUseIsOff` — a provider with a host starts off, its catalog unread, and a switch value Kubetail cannot use is off.
- `TestAProviderWithAHostIsReadEachTimeItIsTurnedOn` — turned on, its catalog is read, and again on each turn-on.
- `TestOllamaDiscoveryReadsTheCurrentTags`, `TestOllamaDiscoveryAsksShowWhenTagsLacksCapabilities` — each request's method, path and body, and that no `Authorization` header is sent.

### MODEL-38

- **Where:** `local-server/internal/agent/catalog/ollama.go`
- `TestOllamaDiscoveryReadsTheCurrentTags`, `TestOllamaDiscoveryAsksShowWhenTagsLacksCapabilities` — each serves a cloud-backed model and asserts it is absent, and the second that it is never shown.

### MODEL-39

- **Where:** `local-server/internal/agent/catalog/ollama.go`, `local-server/internal/app/build_llm.go`
- **Records:** [keep Ollama off until the user turns it on](../../../../local-server/docs/adr/2026-12-01-keep-ollama-off-until-the-user-turns-it-on.md), [security record](../security/2026-12-01-ollama.md)
- `TestOllamaBaseURL`, `TestOllamaBaseURLRefusesAnUnusableHost` — the reading, wildcard-to-loopback included.
- `TestWithOllamaHost` — the host moves the row, and a debug base wins.
- `TestAnUnusableOllamaHostWarnsWithoutTheValue` — a bad value warns without echoing it.
- `TestOllamaDiscoveryErrorNamesNoEndpoint`, `TestOllamaReachErrorKeepsTheKindAlone` — a failed read names its kind, never the endpoint.
- Note: it names the user's own daemon, which every Ollama client on the machine dials, so a transcript reaching it is the same decision as a transcript reaching a vendor.

### MODEL-40

- **Where:** `local-server/internal/app/userenv`
- `TestImportedIsExactlyTheAllowlist` — every row of the allowlist by name and kind.
- Note: the row is `plain`, an endpoint and not a credential.

### MODEL-41

- **Where:** `local-server/internal/app/userenv`
- `TestImportedIsExactlyTheAllowlist` — every row of the allowlist by name and kind.
- `TestBaseURLRefusesWhatIsNotAProjectOrLocation` — the Google connector builds no endpoint from a value that is not well formed.
- Note: each row is `plain`, an id and not a credential.

### MODEL-42

- **Where:** `local-server/internal/llm/error.go`
- `TestMessagesKeepsAMalformedReplyOutOfTheRecordAndTheLog`, `TestResponsesKeepsAMalformedReplyOutOfTheRecordAndTheLog`, `TestChatCompletionsKeepsAMalformedReplyOutOfTheRecordAndTheLog` — serve a body echoing a marker and assert none of it reaches the error's text or any log record.
- `TestEveryDialectRendersAFailureWithoutTheBody` — the same over a body echoing the key, once per wire.
- Note: `llm.Error` has no message field.
- Note: every dialect renders a failure through one mapping: the API's status, and its type only when the API defines that word, never its message.
- Note: the marker bodies are an undefined error type, a body that is not SSE, a status line that is not HTTP, and an error inside the stream.

### MODEL-43

- **Where:** `local-server/internal/agent/catalog`, `local-server/internal/agent`, `local-server/internal/agent/chat`
- **Records:** [web search](../security/2026-09-17-web-search.md)
- `TestEachRoundIsOfferedWhatIsLeftOfTheSearchBudget`, `TestAPauseIsNotResumedOnceAServerToolIsSpent` — the cap is the turn's.

### MODEL-44

- **Where:** `local-server/internal/agent/catalog`, `local-server/internal/agent`, `local-server/internal/agent/chat`
- **Records:** [web search](../security/2026-09-17-web-search.md)
- `TestABrokenReplyKeepsItsServerCalls` — the queries stay on a reply that broke off.
- `TestASearchIsDrawnAsItsQueryAndItsSources` — the settled row.
- Note: the transcript draws the queries as *Searched the web*.
- Note: `searchesOf`/`sourcesOf` are the readers.

### MODEL-45

- **Where:** `local-server/internal/agent/catalog`, `local-server/internal/agent`, `local-server/internal/agent/chat`
- **Records:** [web search](../security/2026-09-17-web-search.md)
- `TestMessagesOffersTheSearch` — the search is the model's direct call, never a code-execution container's.
- `TestEachTargetIsOfferedItsList` — the `anthropic` list names the search and every Claude model is offered it.
- `TestOnlyAnthropicAndTheFakeListAVendorTool` — no other provider's list but the fake's names a vendor's tool.

### MODEL-46

- **Where:** `local-server/internal/agent/chat/subagent.go`, `local-server/internal/agent/chat/approval.go`
- `TestASubagentsGatedCallWaitsOnTheUser` — a subagent's gated call is a request in the parent's answer, and nothing runs before the user decides.
- `chat-transcript/transcript.test.tsx` — the request opens with *An agent asks:*.
- Note: the subagent's run is `waiting_approval` until the user decides and the parent's is left alone, whether or not the parent is still answering.

### MODEL-47

- **Where:** `local-server/internal/agent/chat/subagent.go`, `local-server/internal/agent/chat/approval.go`
- **Records:** [the Agent tool](../security/2026-09-25-agent-tool.md)

### MODEL-48

- **Where:** `local-server/internal/tools/agent`, `local-server/internal/agent/chat/subagent.go`
- **Records:** [an agent is a tool in the box](../../../../local-server/docs/adr/2026-09-25-an-agent-is-a-tool-in-the-box.md), recorded in [the Agent tool](../security/2026-09-25-agent-tool.md)
- `TestTheModelEnumIsTheProvidersToolModels` — `model` is an enum of the provider's tool-taking models, built per turn.
- `TestAnUnknownModelWritesNoRun` — another provider's model is refused.
- Note: the transcript names the model on the call.

### MODEL-49

- **Where:** `local-server/internal/tools/agent`, `local-server/internal/agent/chat/subagent.go`, `local-server/internal/agent/chat/tasks.go`
- **Records:** [an agent is a tool in the box](../../../../local-server/docs/adr/2026-09-25-an-agent-is-a-tool-in-the-box.md), recorded in [the Agent tool](../security/2026-09-25-agent-tool.md), [an agent runs in the background](../adr/2026-09-25-an-agent-runs-in-the-background.md), recorded in [background agents](../security/2026-09-25-background-agents.md)
- `TestALimitIsARefusal` — the shared slots.

### MODEL-50

- **Where:** `local-server/internal/agent/chat/subagent.go`, `local-server/internal/agent/chat/approval.go`
- **Records:** [an agent runs in the background](../adr/2026-09-25-an-agent-runs-in-the-background.md), recorded in [background agents](../security/2026-09-25-background-agents.md)
- `TestAnUnansweredRequestStopsItsAgent` — a request stands 30 minutes at most.
- `TestTheParentsOwnRequestWaits` — the parent's request is unbounded.

### MODEL-51

- **Where:** `local-server/internal/agent/chat/approval.go`, `src/components/chat/chat-transcript/transcript.tsx`, `src/components/chat/chat-pane.tsx`, `src/components/chat/chat-nav.tsx`, `src/lib/armed-after.ts`
- **Records:** [an agent runs in the background](../adr/2026-09-25-an-agent-runs-in-the-background.md), recorded in [background agents](../security/2026-09-25-background-agents.md), [the request is docked above the composer](../security/2026-12-28-the-request-is-docked-above-the-composer.md)
- `TestAWaitingAgentMarksItsChat` — the list points to a waiting request, never approving it.
- Note: the list's cases pin the same with it, and the composer's say a request waits above.
- Note: the transcript's arming cases pin that Approve arms 500ms after its request appears.

### MODEL-52

- **Where:** `local-server/internal/agent/chat/subagent.go`, `local-server/internal/agent/chat/notices.go`
- **Records:** [an agent runs in the background](../adr/2026-09-25-an-agent-runs-in-the-background.md), recorded in [background agents](../security/2026-09-25-background-agents.md)
- `TestAResultCannotCloseItsTag` — a report is escaped in its notice.

### MODEL-53

- **Where:** `local-server/internal/agent/chat/subagent.go`, `local-server/internal/agent/chat/notices.go`
- **Records:** [an agent runs in the background](../adr/2026-09-25-an-agent-runs-in-the-background.md), recorded in [background agents](../security/2026-09-25-background-agents.md)
- `TestAnAgentFromANoticeTurnStartsNoTurn` — no chain runs past the turn an agent's end starts, since `Agent` is ungated.

### MODEL-54

- **Where:** `local-server/internal/agent/chat/subagent.go`
- **Records:** [an agent runs in the background](../adr/2026-09-25-an-agent-runs-in-the-background.md), recorded in [background agents](../security/2026-09-25-background-agents.md)

### MODEL-55

- **Where:** `local-server/internal/agent/chat/tasks.go`
- **Records:** [an agent runs in the background](../adr/2026-09-25-an-agent-runs-in-the-background.md), recorded in [background agents](../security/2026-09-25-background-agents.md)
- `TestASubagentStopsOnlyWhatItStarted` — a subagent's `TaskStop` reaches only its own tasks.

### MODEL-56

- **Where:** `local-server/internal/agent/chat/dashboard.go`, `local-server/internal/app/dashboard_objects.go`
- **Records:** [the dashboard view rides the question](../security/2026-12-16-the-dashboard-view-rides-the-question.md)
- `TestTheDashboardSectionNamesOnlyWhatTheCacheHolds` — the kind and the object's namespace, name and status are the cache's, read for the chat's stored cluster; the view's namespace and filter are the send's.
- `TestASendLeavesOutAKindTheCacheDoesNotList`, `TestADashboardKindTheCacheCannotNameIsUnread`, `TestADashboardKindPastTheByteBoundIsUnread` — a kind the catalog lacks or has not listed is left out, never refused or taken from the webview's spelling.
- `TestAnUnreadCacheLeavesTheKindAndObjectOut`, `TestADashboardReadPastItsTimeoutReadsNothing` — a cache that cannot say, or not in time, names nothing in the webview's spelling.
- `TestADashboardReadOfAWithheldCacheReadsNothing` — a cache still connecting, answering as another cluster or failed sends nothing of its rows, even of a kind that has listed.
- `TestADashboardReadOfAnotherServerIsDropped` — the card and the dashboard part describe one server: a reading of another is dropped, leaving the send's view and the object's uid, marked cut.
- `TestADashboardObjectIsItsRow`, `TestTheDashboardSectionSaysAGoneObjectIsNotFound`, `TestADashboardObjectOfAKindNotYetListedIsUnread`, `TestADashboardObjectPastTheByteBoundIsUnread` — an object is its row, of the kind the send names, or not found only once that kind has listed.
- `TestDashboardContextCheckRefusesWhatTheWebviewNeverBuilds`, `TestASendRefusesADashboardContextOutsideDashboardMode` — the input's bounds, and dashboard mode alone.

### MODEL-57

- **Where:** `local-server/internal/agent/chat/dashboard.go`, `local-server/internal/services/logs/logline/formodel.go`
- **Records:** [the dashboard view rides the question](../security/2026-12-16-the-dashboard-view-rides-the-question.md)
- `TestTheDashboardSectionKeepsClusterTextInsideItsFence` — cluster text stays one escaped JSON value inside the fence.
- `TestTheDashboardSectionRedactsAnEventMessage`, `TestTheDashboardSectionRedactsAName`, `TestASendRedactsASecretShapedNamespace` — the redaction, before the cut, of names too, the selected namespace included.
- `TestTheDashboardSectionStaysUnderItsBudget` — the caps.

### MODEL-58

- **Where:** `local-server/internal/agent/chat/view.go`, `local-server/internal/agent/chat/service.go`
- **Records:** [the dashboard view rides the question](../security/2026-12-16-the-dashboard-view-rides-the-question.md)
- `TestTheSubagentsBriefCarriesNoDashboardView`, `TestANoticeTurnDropsTheDashboardView` — `withoutView` drops it.
- `TestAReplayIgnoresTheDashboardContext` — a replay is answered by its key.
- `TestALaterSendCarriesTheDashboardViewOnlyInItsQuestion` — a later send without the view carries the part only in the earlier question that stored it.

### MODEL-59

- **Where:** `local-server/internal/agent/chat/attachments.go`, `local-server/internal/tools/read/read.go`, `src-tauri/src/attachments.rs`
- **Records:** [the chat attaches files and folders](../security/2026-12-20-the-chat-attaches-files-and-folders.md)
- `TestAFileAttachmentSendsNoFileBytes` — the question carries the path and none of the file's bytes.
- `TestAnAttachedFolderGrantsNothing`, `sends an attached folder as its path alone, with no grant` — a folder rides as its path and writes no grant.
- `default_capability_grants_what_the_app_window_calls`, `the_page_names_what_to_pick_and_nothing_else` — the picker is the host's, and the page names a kind, never a path.
- `a_pick_answers_each_path_with_its_kind`, `a_link_to_a_folder_is_a_file_never_its_folder` — the host names each path's kind, and a link is never a folder.
- `asks the host for a picker by kind alone and attaches each path as the kind the host read`, `attaches nothing when the user cancels the picker` — only the picker's answer is attached.
- `TestAnAttachmentIsAPlainAbsolutePathOfOneLine`, `TestCheckPathTakesWhatReadTakes` — a path is what Read takes as written, or the send is refused and names it.
- `TestAnAttachmentListIsChecked` — at most ten, each path once, of a known kind.
- `TestChatSendNamesTheRefusedAttachment`, `names a refused attachment and says why, spelling an invisible character` — a refusal names the path and says why.
- `attaches only what the user picked, draws each as a chip, and sends its path alone` — the send carries the path and kind alone.

### MODEL-60

- **Where:** `local-server/internal/agent/chat/attachments.go`, `local-server/internal/agent/chat/resend.go`, `local-server/internal/agent/chat/notices.go`, `local-server/internal/agent/chat/subagent.go`, `src/lib/chat-outbox.tsx`
- **Records:** [the chat attaches files and folders](../security/2026-12-20-the-chat-attaches-files-and-folders.md)
- `TestARepeatedAttachmentRidesEachQuestion` — a question that attaches carries its block, even one equal to the last, and a later send carries none.
- `TestANoticeTurnDropsTheView`, `TestTheSubagentsBriefCarriesNoView`, `TestWithoutQuestionSectionsCutsTheAttachments` — a notice turn and a subagent's brief cut the section.
- `keeps the attachments while held and retries with them; Ask again and a resend send none of the draft's` — Retry resends them; Ask again sends none.
- `TestAResendAttachesWhatItNames`, `TestChatResendPassesItsArguments`, `lists what a Reload attaches again and sends it`, `says an Edit sends without the attachments, and sends none` — a Reload sends its question's paths again, checked before anything is deleted; an Edit attaches none.

### MODEL-61

- **Where:** `local-server/internal/agent/chat/notices.go`, `local-server/internal/agent/chat/service.go`, `src/lib/chat-model-switch.tsx`, `src/components/primitives/model-picker.tsx`
- **Records:** [a chat's settings are its session's](../security/2026-12-21-a-chats-settings-are-its-sessions.md)
- `TestNoticeTurn_RunsOnChatModel`, `TestNoticeTurn_GoesToPickedProvider`, `TestNoticeTurn_ChainDoesNotDrift` — a notice turn runs on the chat's model and reaches its provider alone.
- `TestSetModel_ChecksModelAndMovesRevision`, `TestOperationsRunOnTheirModel_LeaveChatModel` — only a set moves the chat's model.
- `chat-model-switch.test.tsx`, `model-picker.test.tsx` — a pick is a chat switch whose newest value lands, and browsing the picker sets nothing.

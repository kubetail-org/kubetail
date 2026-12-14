# Kubetail Desktop ADRs

These ADRs record the desktop app's decisions: the webview, the Tauri host and the tooling and jobs only the app has. The Local Server's decisions are in [`local-server/docs/adr/`](../../../../local-server/docs/adr/README.md); the ones written before it left `apps/desktop/` stay here. A decision that holds for the whole repo, the desktop included, goes in the repo's [`docs/adr/`](../../../../docs/adr/README.md), whose README sets the rules both sequences follow: filenames, frontmatter, sections, status and the exemption from "describe the present". [`TEMPLATE.md`](TEMPLATE.md) is this sequence's copy of the template.

What differs here:

- **`scope`** is one of `cross-cutting`, `frontend`, `host`, `local-server`, `proto` or `repo`. Here `repo` means the desktop's own tooling and jobs: its signing, packaging, release files, platform splits and the security model.
- **Link by a path relative to the linking file**: `docs/adr/…` from `apps/desktop/CLAUDE.md`, `../docs/adr/…` from `apps/desktop/src/CLAUDE.md`.
- **A torn-out subsystem's ADRs are deleted, not superseded.** A teardown ahead of a rebuild has decided nothing yet, and a Superseded entry with no successor to point at is worse than none. Remove the files, their index rows and every inbound link in the same commit, and write the replacements as the new design lands.

## Index

| Date | ADR | Scope | Status |
| --- | --- | --- | --- |
| 2026-08-09 | [Route all webview GraphQL through Tauri IPC](2026-08-09-graphql-over-tauri-ipc.md) | cross-cutting | Accepted |
| 2026-08-09 | [Stream each kind as its own delta watch, joined client-side](2026-08-09-delta-watch-protocol.md) | cross-cutting | Accepted |
| 2026-08-09 | [Transport status keyed to the host's open frame](2026-08-09-transport-status-generation.md) | frontend | Accepted |
| 2026-08-30 | [Reduce subscription frames as a batch, once per animation frame](2026-08-30-batch-watch-frames-per-animation-frame.md) | frontend | Accepted |
| 2026-08-09 | [host.json as settings source of truth](2026-08-09-host-json-settings.md) | cross-cutting | Accepted |
| 2026-08-09 | [First-paint theming: inline script + native background](2026-08-09-first-paint-theming.md) | cross-cutting | Accepted |
| 2026-08-09 | [Per-platform window chrome](2026-08-09-per-platform-window-chrome.md) | host | Accepted |
| 2026-08-09 | [URL search params as window state](2026-08-09-url-params-as-window-state.md) | frontend | Accepted |
| 2026-08-09 | [Dashboard nav: curated tree merged with discovered kinds](2026-08-09-dashboard-nav-merge.md) | frontend | Accepted |
| 2026-08-09 | [Beehive owner chain with ObjectID identity](2026-08-09-beehive-control-plane.md) | local-server | Accepted |
| 2026-08-09 | [Every condition is a liveness condition](2026-08-09-liveness-conditions.md) | local-server | Accepted |
| 2026-08-09 | [Local-first auth; settings sync depends on auth](2026-08-09-local-first-auth-settings.md) | local-server | Accepted |
| 2026-08-09 | [Resync via fan-out poke, not cascade](2026-08-09-poke-resync-fanout.md) | cross-cutting | Accepted |
| 2026-08-14 | [Report a dead watch as a terminal GraphQL error](2026-08-14-watch-failure-reporting.md) | cross-cutting | Accepted |
| 2026-08-16 | [Compose start/stop/close as one shape](2026-08-16-lifecycle-composition.md) | local-server | Accepted |
| 2026-08-18 | [Run cluster discovery as a beehive kind](2026-08-18-discovery-as-a-beehive-kind.md) | local-server | Accepted |
| 2026-08-22 | [Address every Kubernetes connection by ClusterID](2026-08-22-connections-addressed-by-cluster-id.md) | local-server | Accepted |
| 2026-08-23 | [Wake cluster passes from a fleet-wide kubeconn bus](2026-08-23-kubeconn-wakes-ride-a-fleet-bus.md) | local-server | Accepted |
| 2026-08-23 | [One connection per kube-context](2026-08-23-one-connection-per-context.md) | local-server | Accepted |
| 2026-08-24 | [Extract the probe scheduler into a Kubernetes-free engine](2026-08-24-probe-engine.md) | local-server | Accepted |
| 2026-08-25 | [The connection probe dials /api, builds the connection, and lets the pool retire it](2026-08-25-connection-probe-dial.md) | local-server | Accepted |
| 2026-08-25 | [A connection carries the identity confirmed over it](2026-08-25-connection-carried-identity.md) | local-server | Accepted |
| 2026-08-26 | [One SQLite file per cache, behind a refcounted registry](2026-08-26-cache-store-per-cache.md) | local-server | Accepted |
| 2026-08-26 | [The cache store signals with a coalesced ping, not a row delta](2026-08-26-store-change-ping-bus.md) | local-server | Accepted |
| 2026-08-26 | [Cached-data watches ping, re-read and diff, and a cleared cache ends one cleanly](2026-08-26-cached-data-read-loop.md) | local-server | Accepted |
| 2026-08-27 | [A recorded identity conflict rebuilds the connection, woken by an edge](2026-08-27-identity-driven-retirement.md) | local-server | Accepted |
| 2026-08-28 | [The probe engine is a supervisor, and a probe is a reconciler](2026-08-28-supervisor-vocabulary.md) | local-server | Accepted |
| 2026-08-28 | [The supervisor runs two kinds of thing — jobs and workers](2026-08-28-jobs-and-workers.md) | local-server | Accepted |
| 2026-08-28 | [A cache's sync is armed by a record's pass, never by a reader](2026-08-28-arming-is-policy-never-interest.md) | local-server | Accepted |
| 2026-08-28 | [A record anchors a timeline; it does not mirror a status](2026-08-28-records-as-timeline-anchors.md) | local-server | Accepted |
| 2026-08-29 | [The objects watch reads identity, and fetches a body only for the rows it sends](2026-08-29-object-read-split.md) | local-server | Accepted |
| 2026-08-30 | [Redact credentials on the way into the cache, and never store a function of a secret](2026-08-30-secret-redaction-at-write-time.md) | local-server | Superseded by [store-a-keyed-fingerprint-of-each-redacted-value](2026-11-30-store-a-keyed-fingerprint-of-each-redacted-value.md) |
| 2026-08-30 | [Resolve a connection retry when its own probe finishes](2026-08-30-retry-resolves-with-its-probe.md) | local-server | Accepted |
| 2026-08-30 | [Stamp every row with its write position, and log deletes](2026-08-30-write-positions-and-the-deletes-log.md) | local-server | Accepted |
| 2026-09-02 | [Kind records mirror the catalog on disk, and Paused is the user's field](2026-09-02-kind-records-mirror-the-catalog.md) | local-server | Accepted |
| 2026-09-02 | [The cache store prepares every statement once and binds collections as JSON](2026-09-02-kubestore-sql-discipline.md) | local-server | Accepted |
| 2026-09-02 | [One janitor per open cache file, gated on the freelist and trimming per kind](2026-09-02-kubestore-janitor.md) | local-server | Superseded by [vacuum-a-cache-file-above-a-floor-and-drain-it-in-bites](2026-11-30-vacuum-a-cache-file-above-a-floor-and-drain-it-in-bites.md) |
| 2026-09-02 | [The Cluster pass folds its claim into two conditions and never writes timing](2026-09-02-cluster-conditions-two-subjects.md) | local-server | Accepted |
| 2026-09-02 | [Every non-watch request carries an idle-read bound](2026-09-02-idle-read-bound.md) | local-server | Accepted |
| 2026-09-02 | [The discovery sweep writes only on a changed fingerprint, drops a fixed list, and never prunes a partial answer](2026-09-02-discovery-sweep-rules.md) | local-server | Accepted |
| 2026-09-02 | [A kind sync proves itself by a frame, resumes off its cookie, and is judged at read time](2026-09-02-kind-sync-verdicts.md) | local-server | Accepted |
| 2026-09-02 | [Cache health is a read-side fold over the records, with paused kinds resolved first](2026-09-02-cache-health-fold.md) | local-server | Accepted |
| 2026-09-02 | [Three event timelines, written unconditionally and read by id alone](2026-09-02-event-timelines.md) | local-server | Accepted |
| 2026-09-02 | [Let the profile ACL protect the cache files on Windows](2026-09-02-windows-cache-files-rely-on-the-profile-acl.md) | cross-cutting | Accepted |
| 2026-09-02 | [The cluster cache is ordinary application data, not credential-bearing storage](2026-09-02-the-cache-is-ordinary-application-data.md) | local-server | Accepted |
| 2026-09-03 | [Status mirrors the kubeconfig; the frontend draws the verdicts](2026-09-03-status-mirrors-the-kubeconfig.md) | cross-cutting | Accepted |
| 2026-09-03 | [Bound the cache by total size, not by per-table event retention](2026-09-03-bound-the-cache-by-total-size.md) | local-server | Accepted |
| 2026-09-03 | [A cache stopped at its size ceiling is held there by its own record](2026-09-03-a-stopped-cache-is-held-by-its-record.md) | local-server | Accepted |
| 2026-09-03 | [No GraphQL operation allowlist; the shipped set converges on the schema](2026-09-03-no-graphql-operation-allowlist.md) | cross-cutting | Accepted |
| 2026-09-03 | [The schema's breadth is held by review; the capability file is pinned](2026-09-03-schema-breadth-is-held-by-review.md) | cross-cutting | Accepted |
| 2026-09-05 | [Track the advisories Tauri's dependency graph pins](2026-09-05-tauri-pinned-transitive-advisories.md) | host | Accepted |
| 2026-09-07 | [Import the login shell's environment through an allowlist, and leave a `~` verbatim](2026-09-07-shell-environment-allowlist.md) | local-server | Accepted |
| 2026-09-08 | [Two processes, two log files](2026-09-08-two-processes-two-log-files.md) | cross-cutting | Accepted |
| 2026-09-08 | [JSON in both log files, text rendered by the host](2026-09-08-json-logs-rendered-by-the-host.md) | cross-cutting | Accepted |
| 2026-09-08 | [Webview records get their own log file](2026-09-08-webview-records-get-their-own-log-file.md) | host | Accepted |
| 2026-09-10 | [Keep chats in app.db](2026-09-10-chats-live-in-app-db.md) | local-server | Accepted |
| 2026-09-10 | [The answer is a record, not a stream the caller owns](2026-09-10-the-answer-is-a-record.md) | local-server | Accepted |
| 2026-09-11 | [The record is the app's blocks, not one provider's wire format](2026-09-11-the-record-is-the-apps-not-the-providers.md) | local-server | Accepted |
| 2026-09-11 | [The cluster is the app's scope](2026-09-11-the-cluster-is-the-apps-scope.md) | frontend, local-server | Accepted |
| 2026-09-13 | [The cluster card rides the user message](2026-09-13-the-cluster-card-rides-the-user-message.md) | local-server | Accepted |
| 2026-09-14 | [The cluster card carries no counts](2026-09-14-the-cluster-card-carries-no-counts.md) | local-server | Accepted |
| 2026-09-14 | [app.db prepares every statement once and reads on its own pool](2026-09-14-app-db-sql-discipline.md) | local-server | Accepted |
| 2026-09-14 | [Tool rounds live in the answer's row](2026-09-14-tool-rounds-live-in-the-answers-row.md) | local-server | Accepted |
| 2026-09-16 | [The app owns app.db and hands it to its services](2026-09-16-the-app-owns-app-db.md) | local-server | Accepted |
| 2026-09-16 | [One statement set prepares and routes every store's statements](2026-09-16-sqlstmt-prepares-a-services-statements.md) | local-server | Accepted |
| 2026-09-16 | [A cluster is a row in app.db, mirrored into a runtime object](2026-09-16-clusters-are-rows-mirrored-into-beehive.md) | cross-cutting | Accepted |
| 2026-09-17 | [A turn is a run over its message, filed in one transaction](2026-09-17-a-turn-is-a-run-over-its-message.md) | cross-cutting | Accepted |
| 2026-09-17 | [A tool call is a committed row before it runs](2026-09-17-a-tool-call-is-a-committed-row-before-it-runs.md) | local-server | Accepted |
| 2026-09-20 | [The wire a chat is pinned to is an LLM dialect](2026-09-20-the-pin-is-an-llm-dialect.md) | cross-cutting | Accepted |
| 2026-09-21 | [The llm package wires itself, in one package](2026-09-21-llm-is-one-package.md) | local-server | Accepted |
| 2026-09-22 | [The gate is the tool's card, and gated calls run one at a time](2026-09-22-the-gate-is-the-tools-card.md) | local-server | Accepted |
| 2026-09-23 | [A tool call shows itself from its arguments, and an approval is only the decision](2026-09-23-a-tool-call-shows-itself-from-its-arguments.md) | cross-cutting | Accepted |
| 2026-09-24 | [Every tool the model can call is in one box, and what it is follows from what it implements](2026-09-24-every-tool-is-in-the-box.md) | local-server | Accepted |
| 2026-09-24 | [The catalog is its own package, and lists every tool each provider is offered](2026-09-24-the-catalog-is-its-own-package.md) | local-server | Accepted |
| 2026-09-24 | [Memory is rows, one fact each, scoped to a cluster or every cluster](2026-09-24-memory-is-rows-scoped-to-a-cluster-or-every-cluster.md) | cross-cutting | Accepted |
| 2026-09-25 | [An agent is a tool in the box, gated by its calls rather than an allowlist](2026-09-25-an-agent-is-a-tool-in-the-box.md) | local-server | Accepted |
| 2026-09-25 | [An agent runs in the background, as a task of the chat that owns its rows](2026-09-25-an-agent-runs-in-the-background.md) | cross-cutting | Accepted |
| 2026-09-25 | [A chat can switch to any model, and each run records the dialect it ran on](2026-09-25-a-chat-can-switch-to-any-model.md) | cross-cutting | Accepted |
| 2026-09-27 | [The cluster is kubectl in Bash, and KubeQuery over the mirror](2026-09-27-the-cluster-is-kubectl-in-bash-and-kubequery.md) | local-server | Accepted |
| 2026-09-27 | [KubeQuery reads views on a connection of its own](2026-09-27-kubequery-reads-views-on-a-connection-of-its-own.md) | local-server | Accepted |
| 2026-09-27 | [KubeQuery reads without asking](2026-09-27-kubequery-reads-without-asking.md) | local-server | Accepted |
| 2026-09-27 | [KubeQuery reads tables written with the object](2026-09-27-kubequery-reads-tables-written-with-the-object.md) | local-server | Accepted |
| 2026-09-27 | [The cluster service resolves a cluster](2026-09-27-the-cluster-service-resolves-a-cluster.md) | local-server | Accepted |
| 2026-09-27 | [A tool calls its service directly](2026-09-27-a-tool-calls-its-service-directly.md) | local-server | Accepted |
| 2026-09-27 | [A quiet watch is reopened from its cookie, and reads Stale only when the reopen hangs](2026-09-27-a-quiet-watch-is-reopened-from-its-cookie.md) | local-server | Accepted |
| 2026-09-27 | [Keep each file in the platform's directory for its kind](2026-09-27-kubetails-files-follow-the-platforms-directory-kinds.md) | cross-cutting | Accepted |
| 2026-09-28 | [Ship Kubetail's own bwrap, with Ubuntu's profile for it](2026-09-28-kubetail-ships-its-own-bwrap.md) | cross-cutting | Accepted |
| 2026-09-28 | [Keep a macOS run's processes in its group by refusing setsid and setpgid](2026-09-28-a-macos-run-keeps-its-group-by-refusing-setsid.md) | local-server | Accepted |
| 2026-09-28 | [The sandbox is the gate for a sandboxed command](2026-09-28-the-sandbox-is-the-gate-for-a-sandboxed-command.md) | cross-cutting | Accepted |
| 2026-09-28 | [Helm's release Secrets pass, redacted inside](2026-09-28-helm-release-secrets-pass-redacted-inside.md) | local-server | Accepted |
| 2026-09-28 | [A sandboxed forwarder holds a loopback port on macOS](2026-09-28-a-sandboxed-forwarder-holds-a-loopback-port-on-macos.md) | local-server | Accepted |
| 2026-09-28 | [Offer no sandbox on native Windows; WSL2 runs the Linux one](2026-09-28-native-windows-has-no-sandbox.md) | local-server | Accepted |
| 2026-09-29 | [A sandboxed command asks for each cluster write](2026-09-29-a-sandboxed-command-asks-for-each-cluster-write.md) | cross-cutting | Accepted |
| 2026-09-29 | [A quiet reopen the server refuses as expired relists in place](2026-09-29-an-expired-quiet-reopen-relists-in-place.md) | local-server | Accepted |
| 2026-09-30 | [The cluster service is one package of record families over private leaves](2026-09-30-the-cluster-service-is-one-package-over-private-leaves.md) | local-server | Accepted |
| 2026-09-30 | [A supervisor run may bring its next run forward, never push it back](2026-09-30-a-run-may-bring-its-next-run-forward.md) | local-server | Accepted |
| 2026-09-30 | [The kubeconfig fingerprint digests the whole file](2026-09-30-the-kubeconfig-fingerprint-digests-the-whole-file.md) | local-server | Accepted |
| 2026-09-30 | [Leaving the sandbox is the user's switch for a chat, never the model's flag](2026-09-30-leaving-the-sandbox-is-the-users-switch-for-a-chat.md) | cross-cutting | Accepted |
| 2026-10-02 | [The sandbox's zones are Kubetail's lists, and its environment one table](2026-10-02-the-sandboxs-zones-are-kubetails-lists.md) | local-server | Accepted |
| 2026-10-02 | [Bound a sandboxed run's processes with resource limits set inside the run](2026-10-02-process-limits-are-set-inside-the-run.md) | local-server | Accepted |
| 2026-10-03 | [Authorization is binary, and a prompt is a denial the user may lift](2026-10-03-authorization-is-binary-and-a-prompt-is-a-denial-the-user-may-lift.md) | local-server | Accepted |
| 2026-10-04 | [Run the login shell in the sandbox](2026-10-04-the-login-shell-runs-in-the-sandbox.md) | local-server | Superseded by [2026-12-10-the-login-shell-runs-outside-the-sandbox](2026-12-10-the-login-shell-runs-outside-the-sandbox.md) |
| 2026-10-04 | [A prompt names the action and offers a duration](2026-10-04-a-prompt-names-the-action-and-offers-a-duration.md) | cross-cutting | Accepted |
| 2026-10-04 | [Network is the user's switch](2026-10-04-network-is-the-users-switch.md) | cross-cutting | Accepted |
| 2026-10-04 | [Ship Kubetail's own pasta, with passt's profile for it](2026-10-04-kubetail-ships-its-own-pasta.md) | cross-cutting | Accepted |
| 2026-10-04 | [A folder grant is a rule, and the file tools walk it by handle](2026-10-04-a-folder-grant-is-a-rule.md) | cross-cutting | Accepted |
| 2026-10-05 | [Secret data is a permissioned read](2026-10-05-secret-data-is-a-permissioned-read.md) | cross-cutting | Accepted |
| 2026-10-05 | [A monitor run is a run of the chat service](2026-10-05-a-monitor-run-is-a-run-of-the-chat-service.md) | local-server | Accepted |
| 2026-10-06 | [Group the Local Server's packages into services, lib and the rest](2026-10-06-local-server-packages-group-into-services-lib-and-the-rest.md) | local-server | Accepted |
| 2026-10-06 | [Remove cloud settings sync until settings have a design](2026-10-06-remove-cloud-settings-sync.md) | local-server | Accepted |
| 2026-10-06 | [Build every service into one runtime, in order, and never hand it to a service](2026-10-06-the-runtime-is-built-in-order.md) | local-server | Accepted |
| 2026-10-07 | [Group the Local Server's packages into layers](2026-10-07-local-server-folders-are-layers.md) | local-server | Accepted |
| 2026-10-08 | [A tool whose action is what its run showed records it at the run](2026-10-08-a-shown-tool-records-its-action-at-the-run.md) | cross-cutting | Accepted |
| 2026-10-13 | [A macOS run leads its own session, so no run reads another process's launch strings](2026-10-13-a-macos-run-leads-its-own-session-so-no-run-reads-another-processs-launch-strings.md) | local-server | Accepted |
| 2026-10-13 | [The Local Server's own mirror reads keep their connections](2026-10-13-the-local-servers-own-mirror-reads-keep-their-connections.md) | local-server | Accepted |
| 2026-10-13 | [A cache reading is one snapshot](2026-10-13-a-cache-reading-is-one-snapshot.md) | local-server | Accepted |
| 2026-10-17 | [Keep a cluster cache's log lines in a file of its own, evicted by read](2026-10-17-the-log-cache.md) | local-server | Accepted |
| 2026-10-17 | [A head read never links, and a line carries the hole before it](2026-10-17-a-head-read-never-links.md) | local-server | Accepted |
| 2026-10-17 | [Record a bash stop as the runner's act, and kill at once on a cancel](2026-10-17-a-bash-stop-is-the-runners-record.md) | local-server | Accepted |
| 2026-10-17 | [A discovered model is listed only on its catalog's word](2026-10-17-a-discovered-model-is-listed-on-its-catalogs-word.md) | local-server | Accepted |
| 2026-10-17 | [Bound a model stream by wire silence, per dialect](2026-10-17-a-model-stream-is-bounded-by-wire-silence.md) | local-server | Accepted |
| 2026-10-17 | [Reclaim a gone Local Server's run directories by its lock, not its pid](2026-10-17-a-run-directory-is-reclaimed-by-its-local-servers-lock.md) | local-server | Accepted |
| 2026-10-17 | [Give a sandboxed run a kubeconfig whose server is fixed and whose proxy holds the token](2026-10-17-a-sandboxed-kubeconfig-names-a-fixed-server.md) | local-server | Accepted |
| 2026-10-17 | [Refuse a send the chat cannot fit, from the provider's own count](2026-10-17-a-send-the-chat-cannot-fit-is-refused-from-the-providers-count.md) | local-server | Accepted |
| 2026-10-17 | [Ollama is local, and OLLAMA_HOST says where](2026-10-17-ollama-is-local-and-ollama-host-says-where.md) | local-server | Superseded by [keep-ollama-off-until-the-user-turns-it-on](2026-12-01-keep-ollama-off-until-the-user-turns-it-on.md) |
| 2026-10-17 | [The cluster proxy reads a request as the API server will](2026-10-17-the-cluster-proxy-reads-a-request-as-the-api-server-does.md) | local-server | Accepted |
| 2026-10-17 | [Read the login shell's answer by markers, from a session of its own](2026-10-17-the-login-shell-is-read-by-markers-in-a-session-of-its-own.md) | local-server | Accepted |
| 2026-10-17 | [Mark the prompt cache for an hour, and only where a provider needs marks](2026-10-17-the-messages-wire-caches-the-prompt-for-an-hour.md) | local-server | Accepted |
| 2026-10-17 | [Split tests by platform file, take seams as parameters, and never sleep](2026-10-17-tests-split-by-platform-take-seams-as-parameters-and-never-sleep.md) | cross-cutting | Accepted |
| 2026-10-17 | [Let the virtual table correct its own scroll position](2026-10-17-the-virtual-table-owns-its-scroll-anchoring.md) | frontend | Accepted |
| 2026-10-17 | [Keep the chrome's shape as an app-wide default in localStorage](2026-10-17-chrome-shape-is-an-app-wide-default-in-localstorage.md) | frontend | Accepted |
| 2026-10-17 | [Hold each chat's draft and send in an outbox above the routes](2026-10-17-the-chat-outbox-holds-each-chats-send-above-the-routes.md) | frontend | Accepted |
| 2026-10-18 | [Backward log reads assume normal logs, and stop clearly where normal ends](2026-10-18-backward-reads-assume-normal-logs.md) | local-server | Accepted |
| 2026-10-18 | [A rich view is a tool call's action](2026-10-18-a-rich-view-is-a-tool-calls-action.md) | cross-cutting | Accepted |
| 2026-10-23 | [A log read is a window over a range](2026-10-23-a-log-read-is-a-window-over-a-range.md) | cross-cutting | Accepted |
| 2026-10-24 | [A bounded log window reads its dropped lines back from a moment](2026-10-24-a-bounded-log-window-reads-dropped-lines-back.md) | cross-cutting | Accepted |
| 2026-10-25 | [A tool call records its tool's contract beside its stored JSON](2026-10-25-a-tool-call-records-its-tools-contract.md) | local-server | Accepted |
| 2026-10-25 | [The Local Server's own mirror statements compile once per file](2026-10-25-the-local-servers-own-mirror-statements-compile-once-per-file.md) | local-server | Accepted |
| 2026-10-26 | [Serve GraphQL and gRPC over one socket with the standard library's h2c](2026-10-26-single-socket-h2c-from-the-standard-library.md) | cross-cutting | Accepted |
| 2026-10-28 | [Tauri signs the macOS bundle in the job that installs its dependencies](2026-10-28-tauri-signs-the-macos-bundle-beside-its-dependencies.md) | repo | Accepted |
| 2026-10-29 | [Each persisted format carries its own version stamp, and a downgrade is refused only where it would break](2026-10-29-each-persisted-format-carries-its-own-version-stamp.md) | cross-cutting | Accepted |
| 2026-10-29 | [The omnibox is the cluster picker](2026-10-29-the-omnibox-is-the-cluster-picker.md) | frontend | Accepted |
| 2026-10-30 | [TypeScript coverage is measured without the React compiler](2026-10-30-typescript-coverage-is-measured-without-the-react-compiler.md) | frontend | Accepted |
| 2026-11-02 | [A series is a third kind of stream, and the pool owns its clock](2026-11-02-a-series-is-a-third-kind-of-stream-and-the-pool-owns-its-clock.md) | cross-cutting | Accepted |
| 2026-11-03 | [Connected carries the probe's class of failure as its reason](2026-11-03-connected-carries-the-probes-class-of-failure.md) | cross-cutting | Accepted |
| 2026-11-03 | [A failed kind sync carries its class of failure beside its reason](2026-11-03-a-failed-sync-carries-its-class-of-failure.md) | cross-cutting | Accepted |
| 2026-11-03 | [A kind reads Stale only when its watch stops sending bookmarks](2026-11-03-a-kind-reads-stale-only-when-its-bookmarks-stop.md) | local-server | Accepted |
| 2026-11-03 | [A Connecting cache answers KubeQuery from the kinds that have listed](2026-11-03-a-connecting-cache-answers-from-the-kinds-that-have-listed.md) | local-server | Accepted |
| 2026-11-04 | [A log window belongs to one app window, and the host keeps the pair](2026-11-04-a-log-window-belongs-to-one-app-window-and-the-host-keeps-the-pair.md) | cross-cutting | Accepted |
| 2026-11-05 | [Lint the webview with oxlint's categories and a chosen rule list](2026-11-05-lint-the-webview-with-oxlints-categories-and-a-chosen-rule-list.md) | frontend | Accepted |
| 2026-11-05 | [Lint the React compiler's rules with oxlint's native ports](2026-11-05-lint-the-react-compilers-rules-with-oxlints-native-ports.md) | frontend | Accepted |
| 2026-11-06 | [Desktop pre-releases are rc.N, mapped to a version per package format](2026-11-06-desktop-pre-releases-are-rc-n-mapped-per-package-format.md) | repo | Accepted |
| 2026-11-07 | [Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md) | repo | Accepted |
| 2026-11-08 | [Release files are named kubetail-\<product\>-\<version\>-\<os\>-\<arch\>](2026-11-08-release-files-are-named-kubetail-product-version-os-arch.md) | repo | Accepted |
| 2026-11-08 | [A shipped schema changes only by a new migration](2026-11-08-a-shipped-schema-changes-only-by-a-new-migration.md) | cross-cutting | Accepted |
| 2026-11-08 | [The updater trusts a current and a standby key](2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md) | cross-cutting | Superseded by [the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication](2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md) |
| 2026-11-10 | [CI checks every platform split the code has on a pull request](2026-11-10-ci-tests-every-platform-split-the-code-has.md) | repo | Accepted |
| 2026-11-10 | [Main builds and tests the desktop host's release profile on the release runners](2026-11-10-main-builds-and-tests-the-release-profile.md) | repo | Accepted |
| 2026-11-12 | [A model may override its provider's default dialect](2026-11-12-a-model-may-override-its-providers-default-dialect.md) | local-server | Accepted |
| 2026-11-12 | [The dashboard nav groups kinds by scope and API group, and lists every kind flat](2026-11-12-the-dashboard-nav-groups-kinds-by-scope-and-api-group.md) | frontend | Accepted |
| 2026-11-12 | [The dashboard's namespace scope is a search param](2026-11-12-the-namespace-scope-is-a-search-param.md) | frontend | Accepted |
| 2026-11-15 | [designsync reads Figma over the REST API](2026-11-15-designsync-reads-figma-over-the-rest-api.md) | repo | Accepted |
| 2026-11-17 | [A sandboxed command reaches a cloud platform through a proxy on its run's one relay](2026-11-17-a-sandboxed-command-reaches-a-cloud-platform-through-a-proxy-on-its-runs-one-relay.md) | local-server | Accepted |
| 2026-11-17 | [A sandboxed command reaches AWS through a re-signing proxy](2026-11-17-a-sandboxed-command-reaches-aws-through-a-re-signing-proxy.md) | local-server | Accepted |
| 2026-11-17 | [A sandboxed command reaches Azure through a token-injecting proxy](2026-11-17-a-sandboxed-command-reaches-azure-through-a-token-injecting-proxy.md) | local-server | Accepted |
| 2026-11-17 | [A sandboxed command reaches GitHub over plain HTTP at gh's own host name](2026-11-17-a-sandboxed-command-reaches-github-over-plain-http-at-ghs-own-host-name.md) | local-server | Accepted |
| 2026-11-17 | [Google Cloud is reached with the active gcloud account's token](2026-11-17-google-cloud-is-reached-with-the-active-gcloud-accounts-token.md) | local-server | Accepted |
| 2026-11-18 | [Every cloud platform is on until the user turns it off](2026-11-18-every-cloud-platform-is-on-until-the-user-turns-it-off.md) | local-server | Accepted |
| 2026-11-18 | [Accept picomatch's ReDoS advisory in dev tooling](2026-11-18-accept-picomatchs-redos-advisory-in-dev-tooling.md) | repo | Accepted |
| 2026-11-18 | [A run's AWS identity follows its chat's cluster](2026-11-18-a-runs-aws-identity-follows-its-chats-cluster.md) | local-server | Accepted |
| 2026-11-18 | [The ChatGPT connector signs in with ChatGPT's dynamic registration](2026-11-18-the-chatgpt-connector-signs-in-with-chatgpts-dynamic-registration.md) | cross-cutting | Accepted |
| 2026-11-18 | [An OAuth connection is a row in app.db matched to its keyring entry](2026-11-18-an-oauth-connection-is-a-row-matched-to-its-keyring-entry.md) | local-server | Accepted |
| 2026-11-18 | [A provider's credential is a key or a signer](2026-11-18-a-providers-credential-is-a-key-or-a-signer.md) | local-server | Accepted |
| 2026-11-18 | [A signed-in provider's catalog follows its connection](2026-11-18-a-signed-in-providers-catalog-follows-its-connection.md) | local-server | Accepted |
| 2026-11-19 | [A connector is an OAuth session or a granted key](2026-11-19-a-connector-is-an-oauth-session-or-a-granted-key.md) | local-server | Accepted |
| 2026-11-19 | [A connector is one package, and its machinery is internal](2026-11-19-a-connector-is-one-package-and-its-machinery-is-internal.md) | cross-cutting | Accepted |
| 2026-11-19 | [The Kubetail sign-in is a connector on the OAuth engine](2026-11-19-the-kubetail-sign-in-is-a-connector-on-the-oauth-engine.md) | local-server | Accepted |
| 2026-11-19 | [The AWS connector is AWS login with a DPoP-bound session](2026-11-19-the-aws-connector-is-aws-login-with-a-dpop-bound-session.md) | local-server | Accepted |
| 2026-11-19 | [The GitHub connector signs in with GitHub's device flow](2026-11-19-the-github-connector-signs-in-with-githubs-device-flow.md) | local-server | Accepted |
| 2026-11-19 | [The Google connector signs Vertex AI in the user's project](2026-11-19-the-google-connector-signs-vertex-ai-in-the-users-project.md) | local-server | Accepted |
| 2026-11-20 | [A provider's credential follows one order](2026-11-20-a-providers-credential-follows-one-order.md) | cross-cutting | Accepted |
| 2026-11-20 | [Keep a setting with a cluster scope as rows in app.db](2026-11-20-a-setting-with-scopes-is-rows.md) | local-server | Accepted |
| 2026-11-20 | [The user's variables reach commands on either side of the sandbox](2026-11-20-the-users-variables-reach-commands-on-either-side-of-the-sandbox.md) | local-server, webview | Accepted |
| 2026-11-20 | [Every provider is one row, signed by one service](2026-11-20-every-provider-is-one-row-signed-by-one-service.md) | cross-cutting | Accepted |
| 2026-11-20 | [A launch restores keyring credentials in the background](2026-11-20-a-launch-restores-keyring-credentials-in-the-background.md) | cross-cutting | Accepted |
| 2026-11-21 | [Keep the tool settings as rows in app.db](2026-11-21-tool-settings-are-rows-in-app-db.md) | local-server | Accepted |
| 2026-11-21 | [Keep host.json in the Kubetail config directory](2026-11-21-host-json-lives-under-the-kubetail-config-directory.md) | host | Accepted |
| 2026-11-21 | [Linux folders follow XDG](2026-11-21-linux-folders-follow-xdg.md) | host | Accepted |
| 2026-11-22 | [Paths are compared as files](2026-11-22-paths-are-compared-as-files.md) | local-server | Accepted |
| 2026-11-22 | [Each folder kind has its own folder on every platform](2026-11-22-each-folder-kind-has-its-own-folder-on-every-platform.md) | host | Accepted |
| 2026-11-23 | [Treat two mounts of one folder as one PATH folder](2026-11-23-two-mounts-of-one-folder-are-one-path-folder.md) | local-server | Accepted |
| 2026-11-23 | [The Local Server places Kubetail's folders itself](2026-11-23-the-local-server-places-kubetails-folders-itself.md) | cross-cutting | Accepted |
| 2026-11-24 | [Follow a link to a Kubetail folder once, at start, and refuse one below it](2026-11-24-follow-a-link-to-a-kubetail-folder-once-at-start-and-refuse-one-below-it.md) | cross-cutting | Accepted |
| 2026-11-24 | [A folder grant is its own row, and a mode and a rule belong to a cluster](2026-11-24-a-folder-grant-is-its-own-row-and-a-mode-and-a-rule-belong-to-a-cluster.md) | local-server | Accepted |
| 2026-11-24 | [A sandboxed command's PATH is one setting the user writes](2026-11-24-the-sandbox-path-is-one-setting-the-user-writes.md) | local-server, webview | Accepted |
| 2026-11-24 | [Keep every setting as rows in app.db](2026-11-24-settings-are-rows-in-app-db.md) | local-server | Accepted |
| 2026-11-25 | [The security model is a file per subject, checked against the code](2026-11-25-the-security-model-is-a-file-per-subject-checked-against-the-code.md) | repo | Accepted |
| 2026-11-25 | [Decide every target's request by access level, a boundary, a mode and rules over one action](2026-11-25-permissions-are-access-levels-a-boundary-modes-and-rules-over-one-action.md) | cross-cutting | Accepted |
| 2026-11-25 | [Name every data access for its family, kind and operation](2026-11-25-name-every-data-access-for-its-family-kind-and-operation.md) | cross-cutting | Accepted |
| 2026-11-25 | [A window fixes its cluster, and Kubetail never falls back from an unreachable one](2026-11-25-a-window-fixes-its-cluster-and-never-falls-back.md) | cross-cutting | Accepted |
| 2026-11-25 | [Import Kstack without its history and reset its migrations](2026-11-25-import-kstack-without-its-history-and-reset-its-migrations.md) | repo | Accepted |
| 2026-11-26 | [Call a query or a subscription a read, and its contract a read contract](2026-11-26-call-a-query-or-a-subscription-a-read-and-its-contract-a-read-contract.md) | cross-cutting | Accepted |
| 2026-11-26 | [Write the read contracts once and each surface's rules beside them](2026-11-26-write-the-read-contracts-once-and-each-surfaces-rules-beside-them.md) | cross-cutting | Accepted |
| 2026-11-26 | [A reload reads the latest host.json from the window's sessionStorage](2026-11-26-a-reload-reads-the-latest-host-json-from-session-storage.md) | cross-cutting | Accepted |
| 2026-11-27 | [A new chat starts with its default, and a message can leave the sandbox for its turn](2026-11-27-a-new-chat-starts-with-its-default-and-a-message-can-leave-the-sandbox-for-its-turn.md) | cross-cutting | Accepted |
| 2026-11-28 | [Detect failures without a model, and triage on request](2026-11-28-detect-failures-without-a-model-and-triage-on-request.md) | cross-cutting | Accepted |
| 2026-11-28 | [Keep each integration behind one interface, under a core that knows none](2026-11-28-the-monitor-core-knows-no-integration.md) | local-server | Accepted |
| 2026-11-28 | [Let an integration list its targets, and keep their rows in the core](2026-11-28-an-integration-lists-its-targets-and-the-core-keeps-their-rows.md) | local-server | Accepted |
| 2026-11-28 | [Make an incident a target, a subject and a signal, holding occurrences](2026-11-28-an-incident-is-a-target-a-subject-and-a-signal-and-holds-occurrences.md) | local-server | Accepted |
| 2026-11-28 | [Keep what every incident has in columns, and the rest in the subject's attributes](2026-11-28-incidents-hold-what-every-incident-has-and-the-subjects-attributes-the-rest.md) | local-server | Accepted |
| 2026-11-28 | [Give a target one UID at a time, and an incident the UID it opened under](2026-11-28-a-target-holds-one-uid-and-an-incident-belongs-to-the-uid-it-opened-under.md) | local-server | Accepted |
| 2026-11-28 | [End an occurrence as resolved, stopped or stale](2026-11-28-an-occurrence-ends-as-resolved-stopped-or-stale.md) | local-server | Accepted |
| 2026-11-28 | [Raise an alert from the host, with fixed text](2026-11-28-the-host-raises-an-alert-with-fixed-text.md) | cross-cutting | Superseded by [raise-an-os-notification-from-the-host-with-text-fixed-per-event-type](2026-12-02-raise-an-os-notification-from-the-host-with-text-fixed-per-event-type.md) |
| 2026-11-28 | [Gate detection with the target's switch, and unattended runs with the triage setting](2026-11-28-the-target-switch-gates-detection-and-the-triage-setting-gates-unattended-runs.md) | cross-cutting | Accepted |
| 2026-11-30 | [Record phase, condition and container history in place of a status summary](2026-11-30-record-phase-condition-and-container-history-in-place-of-a-status-summary.md) | local-server | Accepted |
| 2026-11-30 | [Keep a deleted object and its history in a table of its own](2026-11-30-keep-a-deleted-object-and-its-history-in-a-table-of-its-own.md) | local-server | Accepted |
| 2026-11-30 | [Record each spec change as a diff, masked when it is written](2026-11-30-record-each-spec-change-as-a-diff.md) | local-server | Accepted |
| 2026-11-30 | [Store a keyed fingerprint of each redacted value, under one key per install](2026-11-30-store-a-keyed-fingerprint-of-each-redacted-value.md) | local-server | Accepted |
| 2026-11-30 | [Keep a deleted event in a table of its own](2026-11-30-keep-a-deleted-event-in-a-table-of-its-own.md) | local-server | Superseded by [2026-11-30-key-a-deleted-event-by-its-uid-and-search-events-with-like](2026-11-30-key-a-deleted-event-by-its-uid-and-search-events-with-like.md) |
| 2026-11-30 | [Key a deleted event by its uid, and search events with LIKE](2026-11-30-key-a-deleted-event-by-its-uid-and-search-events-with-like.md) | local-server | Accepted |
| 2026-11-30 | [Vacuum a cache file above a floor, and drain it in bites the janitor wakes itself for](2026-11-30-vacuum-a-cache-file-above-a-floor-and-drain-it-in-bites.md) | local-server | Accepted |
| 2026-11-30 | [Serve the Dashboard Overview from one Local Server read, over a stored pod status](2026-11-30-serve-the-dashboard-overview-from-one-local-server-read.md) | cross-cutting | Accepted |
| 2026-12-01 | [Judge the cache size limit on the pages in use](2026-12-01-judge-the-cache-size-limit-on-the-pages-in-use.md) | local-server | Accepted |
| 2026-12-01 | [Clear a kind and prune a relist a batch per transaction](2026-12-01-clear-a-kind-and-prune-a-relist-a-batch-per-transaction.md) | local-server | Accepted |
| 2026-12-01 | [Judge each object's status in the Local Server, with one set of verdicts for every kind](2026-12-01-judge-each-objects-status-in-the-local-server.md) | cross-cutting | Superseded by [2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds](2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md) |
| 2026-12-01 | [Show each object's status in KubeQuery's objects view](2026-12-01-show-each-objects-status-in-kubequerys-objects-view.md) | local-server | Accepted |
| 2026-12-01 | [Keep Ollama off until the user turns it on, and dial it where OLLAMA_HOST says](2026-12-01-keep-ollama-off-until-the-user-turns-it-on.md) | local-server | Accepted |
| 2026-12-01 | [Name a model provider ModelProvider where it is saved or on the wire](2026-12-01-name-a-model-provider-modelprovider-where-it-is-saved-or-on-the-wire.md) | cross-cutting | Accepted |
| 2026-12-01 | [Drop the server UID from memories](2026-12-01-drop-the-server-uid-from-memories.md) | local-server | Accepted |
| 2026-12-01 | [A chat's revision orders a read against a commit, and rides the Bookmark](2026-12-01-a-chats-revision-orders-a-read-against-a-commit-and-rides-the-bookmark.md) | cross-cutting | Accepted |
| 2026-12-02 | [Each worktree runs its dev build under its own profile](2026-12-02-each-worktree-runs-its-dev-build-under-its-own-profile.md) | cross-cutting | Accepted |
| 2026-12-02 | [The bell and the tray show unread notifications](2026-12-02-the-bell-and-the-tray-show-unread-notifications.md) | cross-cutting | Accepted |
| 2026-12-02 | [Raise an OS notification from the host, with text fixed per event type](2026-12-02-raise-an-os-notification-from-the-host-with-text-fixed-per-event-type.md) | cross-cutting | Accepted |
| 2026-12-04 | [The Linux packages do not support RHEL 9](2026-12-04-the-linux-packages-do-not-support-rhel-9.md) | repo | Accepted |
| 2026-12-04 | [Publish a vendored source archive for the build farms](2026-12-04-publish-a-vendored-source-archive-for-the-build-farms.md) | repo | Accepted |
| 2026-12-04 | [Arch gets the app on the AUR, from the .deb and from source](2026-12-04-arch-gets-the-app-on-the-aur-from-the-deb-and-from-source.md) | repo | Accepted |
| 2026-12-04 | [Gentoo gets the app in GURU, from the .deb and from source](2026-12-04-gentoo-gets-the-app-in-guru-from-the-deb-and-from-source.md) | repo | Accepted |
| 2026-12-04 | [Fedora gets the app on COPR, built from the vendored source](2026-12-04-fedora-gets-the-app-on-copr-built-from-the-vendored-source.md) | repo | Accepted |
| 2026-12-04 | [openSUSE gets the app on OBS, built from the vendored source](2026-12-04-opensuse-gets-the-app-on-obs-built-from-the-vendored-source.md) | repo | Accepted |
| 2026-12-04 | [Ubuntu gets the app from the Kubetail PPA, built from source](2026-12-04-ubuntu-gets-the-app-from-the-kubetail-ppa-built-from-source.md) | repo | Accepted |
| 2026-12-04 | [The OBS package builds on Leap with Rust from devel:languages:rust](2026-12-04-the-obs-package-builds-on-leap-with-rust-from-devel-languages-rust.md) | repo | Accepted |
| 2026-12-04 | [The Launchpad builds take Go 1.27 from longsleep's PPA](2026-12-04-the-launchpad-builds-take-go-1-27-from-longsleeps-ppa.md) | repo | Accepted |
| 2026-12-04 | [macOS gets the app on MacPorts, built from the vendored source](2026-12-04-macos-gets-the-app-on-macports-built-from-the-vendored-source.md) | repo | Accepted |
| 2026-12-04 | [Windows gets the app on WinGet, and the MSI keeps one upgrade code](2026-12-04-windows-gets-the-app-on-winget-and-the-msi-keeps-one-upgrade-code.md) | repo | Accepted |
| 2026-12-04 | [Windows gets the app on Chocolatey, which installs the release's MSI](2026-12-04-windows-gets-the-app-on-chocolatey-which-installs-the-release-msi.md) | repo | Accepted |
| 2026-12-05 | [The Local Server binds a macOS run's port and hands its forwarder the listener](2026-12-05-the-local-server-binds-a-macos-runs-port-and-hands-its-forwarder-the-listener.md) | local-server | Accepted |
| 2026-12-05 | [Enforce Trusted Types where the engine has them](2026-12-05-enforce-trusted-types-where-the-engine-has-them.md) | cross-cutting | Accepted |
| 2026-12-05 | [The PPA publishes for Ubuntu 26.10 and drops 25.10](2026-12-05-the-ppa-publishes-for-ubuntu-26-10-and-drops-25-10.md) | repo | Accepted |
| 2026-12-06 | [The updater trusts ML-DSA-87 and ECDSA P-384 pairs, and a manifest signed at publication](2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md) | cross-cutting | Accepted |
| 2026-12-06 | [Judge each object's status in the Local Server, with labels and verdicts that agree across kinds](2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md) | cross-cutting | Accepted |
| 2026-12-06 | [Keep an object's status in one label, with no detail column](2026-12-06-keep-an-objects-status-in-one-label.md) | cross-cutting | Accepted |
| 2026-12-07 | [A monitor signal reports an object only under an agreeing status verdict](2026-12-07-a-monitor-signal-reports-an-object-only-under-an-agreeing-status-verdict.md) | local-server | Accepted |
| 2026-12-07 | [Open a monitor incident for a failing object no signal covers](2026-12-07-open-a-monitor-incident-for-a-failing-object-no-signal-covers.md) | local-server | Accepted |
| 2026-12-07 | [An open incident marks its object's status and never changes it](2026-12-07-an-open-incident-marks-its-objects-status-and-never-changes-it.md) | frontend | Accepted |
| 2026-12-07 | [Read a crash loop's retry as recovering until it proves itself](2026-12-07-read-a-crash-loops-retry-as-recovering.md) | local-server | Accepted |
| 2026-12-07 | [Read a status per container, and a pod's from its worst](2026-12-07-read-a-status-per-container-and-the-pods-from-its-worst.md) | cross-cutting | Accepted |
| 2026-12-07 | [A Pending Pod being deleted opens no pod_pending incident](2026-12-07-a-pending-pod-being-deleted-opens-no-pod-pending-incident.md) | local-server | Accepted |
| 2026-12-07 | [A Pod recovering from a crash loop is the crash loop's](2026-12-07-a-pod-recovering-from-a-crash-loop-is-the-crash-loops.md) | local-server | Accepted |
| 2026-12-07 | [Hold a recovering Pod for the crash loop only after a back-off](2026-12-07-hold-a-recovering-pod-for-the-crash-loop-only-after-a-back-off.md) | local-server | Superseded by [2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times](2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times.md) |
| 2026-12-07 | [Name a cache column after its Kubernetes field, by one convention](2026-12-07-name-a-cache-column-after-its-kubernetes-field-by-one-convention.md) | local-server | Superseded by [2026-12-07-name-a-sqlite-column-by-one-convention-in-all-three-databases](2026-12-07-name-a-sqlite-column-by-one-convention-in-all-three-databases.md) |
| 2026-12-07 | [Name a SQLite column by one convention in all three databases](2026-12-07-name-a-sqlite-column-by-one-convention-in-all-three-databases.md) | local-server | Accepted |
| 2026-12-07 | [Alert at an incident's first occurrence, with no baseline](2026-12-07-alert-at-an-incidents-first-occurrence-with-no-baseline.md) | cross-cutting | Accepted |
| 2026-12-07 | [Open a monitor incident for an object that stays pending too long](2026-12-07-open-a-monitor-incident-for-an-object-that-stays-pending-too-long.md) | local-server | Accepted |
| 2026-12-08 | [Keep a crash-loop incident open while its Pod reads as recovering](2026-12-08-keep-a-crash-loop-incident-open-while-its-pod-reads-as-recovering.md) | local-server | Accepted |
| 2026-12-08 | [Judge a crash loop's retry in the monitor, from the last run's times the cache stores](2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times.md) | local-server | Accepted |
| 2026-12-08 | [Give the folder_grants table one owning service](2026-12-08-give-the-folder-grants-table-one-owning-service.md) | local-server | Accepted |
| 2026-12-09 | [Grant a folder to every chat on one cluster](2026-12-09-grant-a-folder-to-every-chat-on-one-cluster.md) | cross-cutting | Accepted |
| 2026-12-10 | [Run the login shell outside the sandbox](2026-12-10-the-login-shell-runs-outside-the-sandbox.md) | local-server | Accepted |
| 2026-12-10 | [The macOS Local Server calls system APIs through cgo](2026-12-10-the-macos-local-server-calls-system-apis-through-cgo.md) | local-server | Accepted |
| 2026-12-10 | [A macOS credential is bound to the signed Local Server](2026-12-10-a-macos-credential-is-bound-to-the-signed-local-server.md) | local-server | Accepted |
| 2026-12-10 | [Start every process outside the sandbox through one function](2026-12-10-start-every-process-outside-the-sandbox-through-one-function.md) | local-server | Accepted |
| 2026-12-10 | [The forwarder of a command outside the sandbox lives in outside](2026-12-10-the-forwarder-of-a-command-outside-the-sandbox-lives-in-outside.md) | local-server | Accepted |
| 2026-12-10 | [Let a folder grant open what it names](2026-12-10-let-a-folder-grant-open-what-it-names.md) | local-server | Accepted |
| 2026-12-10 | [Only a trusted shell runs outside the sandbox](2026-12-10-only-a-trusted-shell-runs-outside-the-sandbox.md) | local-server | Accepted |
| 2026-12-10 | [Start every process outside the sandbox disclaimed on macOS](2026-12-10-start-every-process-outside-the-sandbox-disclaimed.md) | local-server | Accepted |
| 2026-12-11 | [Open every Local Server connection with a challenge the host echoes](2026-12-11-every-local-server-connection-opens-with-a-challenge.md) | cross-cutting | Accepted |
| 2026-12-11 | [The COPR package builds for rawhide, EPEL 10 and Mageia](2026-12-11-the-copr-package-builds-for-rawhide-epel-10-and-mageia.md) | repo | Accepted |
| 2026-12-11 | [CI builds the COPR package on each chroot it publishes for](2026-12-11-ci-builds-the-copr-package-on-each-chroot-it-publishes-for.md) | repo | Accepted |
| 2026-12-11 | [The host checks for updates on every platform, and the webview shows its offer](2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md) | cross-cutting | Accepted |
| 2026-12-11 | [An install a package manager owns makes no update check](2026-12-11-an-install-a-package-manager-owns-makes-no-update-check.md) | repo | Accepted |
| 2026-12-11 | [Sync a localStorage key across windows where every window must agree](2026-12-11-sync-a-localstorage-key-across-windows-where-every-window-must-agree.md) | frontend | Accepted |
| 2026-12-12 | [Sign update manifests in a DSSE envelope and describe them with JSON Schema](2026-12-12-sign-update-manifests-in-a-dsse-envelope-and-describe-them-with-json-schema.md) | cross-cutting | Accepted |
| 2026-12-13 | [The updater trusts a list of update key pairs](2026-12-13-the-updater-trusts-a-list-of-update-key-pairs.md) | cross-cutting | Accepted |
| 2026-12-14 | [Each component keeps its files in a subfolder of the shared roots](2026-12-14-each-component-keeps-its-files-in-a-subfolder-of-the-shared-roots.md) | cross-cutting | Accepted |

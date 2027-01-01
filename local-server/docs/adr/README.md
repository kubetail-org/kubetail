# Local-Server ADRs

These ADRs record Local-Server's decisions: its services, its agents and its contract with a host app. A decision that holds for the whole repo goes in the repo's [`docs/adr/`](../../../docs/adr/README.md), whose README sets the rules every sequence follows: filenames, frontmatter, sections, status and the exemption from "describe the present". [`TEMPLATE.md`](TEMPLATE.md) is this sequence's copy of the template.

A decision that spans Local-Server and the desktop app is in [`apps/desktop/docs/adr/`](../../../apps/desktop/docs/adr/README.md).

What differs here:

- **`scope`** is one of `local-server`, for Local-Server alone; `host-contract`, for what it and a host app promise each other ([`host-contract.md`](../host-contract.md)); or `repo`, for its tooling and jobs.
- **Link by a path relative to the linking file**: `docs/adr/…` from `local-server/CLAUDE.md`, `../docs/adr/…` from a guide one folder down.

## Index

| Date | ADR | Scope | Status |
| --- | --- | --- | --- |
| 2026-08-09 | [Beehive owner chain with ObjectID identity](2026-08-09-beehive-control-plane.md) | local-server | Accepted |
| 2026-08-09 | [Every condition is a liveness condition](2026-08-09-liveness-conditions.md) | local-server | Accepted |
| 2026-08-09 | [Local-first auth; settings sync depends on auth](2026-08-09-local-first-auth-settings.md) | local-server | Accepted |
| 2026-08-16 | [Compose start/stop/close as one shape](2026-08-16-lifecycle-composition.md) | local-server | Accepted |
| 2026-08-18 | [Run cluster discovery as a beehive kind](2026-08-18-discovery-as-a-beehive-kind.md) | local-server | Accepted |
| 2026-08-22 | [Address every Kubernetes connection by ClusterID](2026-08-22-connections-addressed-by-cluster-id.md) | local-server | Accepted |
| 2026-08-23 | [Wake cluster passes from a fleet-wide kubeconn bus](2026-08-23-kubeconn-wakes-ride-a-fleet-bus.md) | local-server | Accepted |
| 2026-08-23 | [One connection per kube-context](2026-08-23-one-connection-per-context.md) | local-server | Accepted |
| 2026-08-24 | [Extract the probe scheduler into a Kubernetes-free engine](2026-08-24-probe-engine.md) | local-server | Accepted |
| 2026-08-25 | [The connection probe dials /api, builds the connection, and lets the pool retire it](2026-08-25-connection-probe-dial.md) | local-server | Accepted |
| 2026-08-25 | [A connection carries the identity confirmed over it](2026-08-25-connection-carried-identity.md) | local-server | Accepted |
| 2026-08-26 | [One SQLite file per cache, behind a refcounted registry](2026-08-26-cache-store-per-cache.md) | local-server | Superseded by [2026-12-18-give-each-cache-clear-a-new-file](2026-12-18-give-each-cache-clear-a-new-file.md) |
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
| 2026-09-02 | [The cluster cache is ordinary application data, not credential-bearing storage](2026-09-02-the-cache-is-ordinary-application-data.md) | local-server | Accepted |
| 2026-09-03 | [Bound the cache by total size, not by per-table event retention](2026-09-03-bound-the-cache-by-total-size.md) | local-server | Accepted |
| 2026-09-03 | [A cache stopped at its size ceiling is held there by its own record](2026-09-03-a-stopped-cache-is-held-by-its-record.md) | local-server | Accepted |
| 2026-09-07 | [Import the login shell's environment through an allowlist, and leave a `~` verbatim](2026-09-07-shell-environment-allowlist.md) | local-server | Accepted |
| 2026-09-10 | [Keep chats in app.db](2026-09-10-chats-live-in-app-db.md) | local-server | Accepted |
| 2026-09-10 | [The answer is a record, not a stream the caller owns](2026-09-10-the-answer-is-a-record.md) | local-server | Accepted |
| 2026-09-11 | [The record is the app's blocks, not one provider's wire format](2026-09-11-the-record-is-the-apps-not-the-providers.md) | local-server | Accepted |
| 2026-09-13 | [The cluster card rides the user message](2026-09-13-the-cluster-card-rides-the-user-message.md) | local-server | Accepted |
| 2026-09-14 | [The cluster card carries no counts](2026-09-14-the-cluster-card-carries-no-counts.md) | local-server | Accepted |
| 2026-09-14 | [app.db prepares every statement once and reads on its own pool](2026-09-14-app-db-sql-discipline.md) | local-server | Accepted |
| 2026-09-14 | [Tool rounds live in the answer's row](2026-09-14-tool-rounds-live-in-the-answers-row.md) | local-server | Accepted |
| 2026-09-16 | [The app owns app.db and hands it to its services](2026-09-16-the-app-owns-app-db.md) | local-server | Accepted |
| 2026-09-16 | [One statement set prepares and routes every store's statements](2026-09-16-sqlstmt-prepares-a-services-statements.md) | local-server | Accepted |
| 2026-09-17 | [A tool call is a committed row before it runs](2026-09-17-a-tool-call-is-a-committed-row-before-it-runs.md) | local-server | Accepted |
| 2026-09-21 | [The llm package wires itself, in one package](2026-09-21-llm-is-one-package.md) | local-server | Accepted |
| 2026-09-22 | [The gate is the tool's card, and gated calls run one at a time](2026-09-22-the-gate-is-the-tools-card.md) | local-server | Accepted |
| 2026-09-24 | [Every tool the model can call is in one box, and what it is follows from what it implements](2026-09-24-every-tool-is-in-the-box.md) | local-server | Accepted |
| 2026-09-24 | [The catalog is its own package, and lists every tool each provider is offered](2026-09-24-the-catalog-is-its-own-package.md) | local-server | Accepted |
| 2026-09-25 | [An agent is a tool in the box, gated by its calls rather than an allowlist](2026-09-25-an-agent-is-a-tool-in-the-box.md) | local-server | Accepted |
| 2026-09-27 | [The cluster is kubectl in Bash, and KubeQuery over the mirror](2026-09-27-the-cluster-is-kubectl-in-bash-and-kubequery.md) | local-server | Accepted |
| 2026-09-27 | [KubeQuery reads views on a connection of its own](2026-09-27-kubequery-reads-views-on-a-connection-of-its-own.md) | local-server | Accepted |
| 2026-09-27 | [KubeQuery reads without asking](2026-09-27-kubequery-reads-without-asking.md) | local-server | Accepted |
| 2026-09-27 | [KubeQuery reads tables written with the object](2026-09-27-kubequery-reads-tables-written-with-the-object.md) | local-server | Accepted |
| 2026-09-27 | [The cluster service resolves a cluster](2026-09-27-the-cluster-service-resolves-a-cluster.md) | local-server | Accepted |
| 2026-09-27 | [A tool calls its service directly](2026-09-27-a-tool-calls-its-service-directly.md) | local-server | Accepted |
| 2026-09-27 | [A quiet watch is reopened from its cookie, and reads Stale only when the reopen hangs](2026-09-27-a-quiet-watch-is-reopened-from-its-cookie.md) | local-server | Accepted |
| 2026-09-28 | [Keep a macOS run's processes in its group by refusing setsid and setpgid](2026-09-28-a-macos-run-keeps-its-group-by-refusing-setsid.md) | local-server | Accepted |
| 2026-09-28 | [Helm's release Secrets pass, redacted inside](2026-09-28-helm-release-secrets-pass-redacted-inside.md) | local-server | Accepted |
| 2026-09-28 | [A sandboxed forwarder holds a loopback port on macOS](2026-09-28-a-sandboxed-forwarder-holds-a-loopback-port-on-macos.md) | local-server | Accepted |
| 2026-09-28 | [Offer no sandbox on native Windows; WSL2 runs the Linux one](2026-09-28-native-windows-has-no-sandbox.md) | local-server | Accepted |
| 2026-09-29 | [A quiet reopen the server refuses as expired relists in place](2026-09-29-an-expired-quiet-reopen-relists-in-place.md) | local-server | Accepted |
| 2026-09-30 | [The cluster service is one package of record families over private leaves](2026-09-30-the-cluster-service-is-one-package-over-private-leaves.md) | local-server | Accepted |
| 2026-09-30 | [A supervisor run may bring its next run forward, never push it back](2026-09-30-a-run-may-bring-its-next-run-forward.md) | local-server | Accepted |
| 2026-09-30 | [The kubeconfig fingerprint digests the whole file](2026-09-30-the-kubeconfig-fingerprint-digests-the-whole-file.md) | local-server | Accepted |
| 2026-10-02 | [The sandbox's zones are Kubetail's lists, and its environment one table](2026-10-02-the-sandboxs-zones-are-kubetails-lists.md) | local-server | Accepted |
| 2026-10-02 | [Bound a sandboxed run's processes with resource limits set inside the run](2026-10-02-process-limits-are-set-inside-the-run.md) | local-server | Accepted |
| 2026-10-03 | [Authorization is binary, and a prompt is a denial the user may lift](2026-10-03-authorization-is-binary-and-a-prompt-is-a-denial-the-user-may-lift.md) | local-server | Accepted |
| 2026-10-04 | [Run the login shell in the sandbox](2026-10-04-the-login-shell-runs-in-the-sandbox.md) | local-server | Superseded by [2026-12-10-the-login-shell-runs-outside-the-sandbox](2026-12-10-the-login-shell-runs-outside-the-sandbox.md) |
| 2026-10-05 | [A monitor run is a run of the chat service](2026-10-05-a-monitor-run-is-a-run-of-the-chat-service.md) | local-server | Accepted |
| 2026-10-06 | [Group Local-Server's packages into services, lib and the rest](2026-10-06-local-server-packages-group-into-services-lib-and-the-rest.md) | local-server | Accepted |
| 2026-10-06 | [Remove cloud settings sync until settings have a design](2026-10-06-remove-cloud-settings-sync.md) | local-server | Accepted |
| 2026-10-06 | [Build every service into one runtime, in order, and never hand it to a service](2026-10-06-the-runtime-is-built-in-order.md) | local-server | Accepted |
| 2026-10-07 | [Group Local-Server's packages into layers](2026-10-07-local-server-folders-are-layers.md) | local-server | Accepted |
| 2026-10-13 | [A macOS run leads its own session, so no run reads another process's launch strings](2026-10-13-a-macos-run-leads-its-own-session-so-no-run-reads-another-processs-launch-strings.md) | local-server | Accepted |
| 2026-10-13 | [Local-Server's own mirror reads keep their connections](2026-10-13-the-local-servers-own-mirror-reads-keep-their-connections.md) | local-server | Accepted |
| 2026-10-13 | [A cache reading is one snapshot](2026-10-13-a-cache-reading-is-one-snapshot.md) | local-server | Accepted |
| 2026-10-17 | [Keep a cluster cache's log lines in a file of its own, evicted by read](2026-10-17-the-log-cache.md) | local-server | Accepted |
| 2026-10-17 | [A head read never links, and a line carries the hole before it](2026-10-17-a-head-read-never-links.md) | local-server | Accepted |
| 2026-10-17 | [Record a bash stop as the runner's act, and kill at once on a cancel](2026-10-17-a-bash-stop-is-the-runners-record.md) | local-server | Accepted |
| 2026-10-17 | [A discovered model is listed only on its catalog's word](2026-10-17-a-discovered-model-is-listed-on-its-catalogs-word.md) | local-server | Accepted |
| 2026-10-17 | [Bound a model stream by wire silence, per dialect](2026-10-17-a-model-stream-is-bounded-by-wire-silence.md) | local-server | Accepted |
| 2026-10-17 | [Reclaim a gone Local-Server's run directories by its lock, not its pid](2026-10-17-a-run-directory-is-reclaimed-by-its-local-servers-lock.md) | local-server | Accepted |
| 2026-10-17 | [Give a sandboxed run a kubeconfig whose server is fixed and whose proxy holds the token](2026-10-17-a-sandboxed-kubeconfig-names-a-fixed-server.md) | local-server | Accepted |
| 2026-10-17 | [Refuse a send the chat cannot fit, from the provider's own count](2026-10-17-a-send-the-chat-cannot-fit-is-refused-from-the-providers-count.md) | local-server | Accepted |
| 2026-10-17 | [Ollama is local, and OLLAMA_HOST says where](2026-10-17-ollama-is-local-and-ollama-host-says-where.md) | local-server | Superseded by [keep-ollama-off-until-the-user-turns-it-on](2026-12-01-keep-ollama-off-until-the-user-turns-it-on.md) |
| 2026-10-17 | [The cluster proxy reads a request as the API server will](2026-10-17-the-cluster-proxy-reads-a-request-as-the-api-server-does.md) | local-server | Accepted |
| 2026-10-17 | [Read the login shell's answer by markers, from a session of its own](2026-10-17-the-login-shell-is-read-by-markers-in-a-session-of-its-own.md) | local-server | Accepted |
| 2026-10-17 | [Mark the prompt cache for an hour, and only where a provider needs marks](2026-10-17-the-messages-wire-caches-the-prompt-for-an-hour.md) | local-server | Accepted |
| 2026-10-18 | [Backward log reads assume normal logs, and stop clearly where normal ends](2026-10-18-backward-reads-assume-normal-logs.md) | local-server | Accepted |
| 2026-10-25 | [A tool call records its tool's contract beside its stored JSON](2026-10-25-a-tool-call-records-its-tools-contract.md) | local-server | Accepted |
| 2026-10-25 | [Local-Server's own mirror statements compile once per file](2026-10-25-the-local-servers-own-mirror-statements-compile-once-per-file.md) | local-server | Accepted |
| 2026-11-03 | [A kind reads Stale only when its watch stops sending bookmarks](2026-11-03-a-kind-reads-stale-only-when-its-bookmarks-stop.md) | local-server | Accepted |
| 2026-11-03 | [A Connecting cache answers KubeQuery from the kinds that have listed](2026-11-03-a-connecting-cache-answers-from-the-kinds-that-have-listed.md) | local-server | Accepted |
| 2026-11-12 | [A model may override its provider's default dialect](2026-11-12-a-model-may-override-its-providers-default-dialect.md) | local-server | Accepted |
| 2026-11-17 | [A sandboxed command reaches a cloud platform through a proxy on its run's one relay](2026-11-17-a-sandboxed-command-reaches-a-cloud-platform-through-a-proxy-on-its-runs-one-relay.md) | local-server | Accepted |
| 2026-11-17 | [A sandboxed command reaches AWS through a re-signing proxy](2026-11-17-a-sandboxed-command-reaches-aws-through-a-re-signing-proxy.md) | local-server | Accepted |
| 2026-11-17 | [A sandboxed command reaches Azure through a token-injecting proxy](2026-11-17-a-sandboxed-command-reaches-azure-through-a-token-injecting-proxy.md) | local-server | Accepted |
| 2026-11-17 | [A sandboxed command reaches GitHub over plain HTTP at gh's own host name](2026-11-17-a-sandboxed-command-reaches-github-over-plain-http-at-ghs-own-host-name.md) | local-server | Accepted |
| 2026-11-17 | [Google Cloud is reached with the active gcloud account's token](2026-11-17-google-cloud-is-reached-with-the-active-gcloud-accounts-token.md) | local-server | Accepted |
| 2026-11-18 | [Every cloud platform is on until the user turns it off](2026-11-18-every-cloud-platform-is-on-until-the-user-turns-it-off.md) | local-server | Accepted |
| 2026-11-18 | [A run's AWS identity follows its chat's cluster](2026-11-18-a-runs-aws-identity-follows-its-chats-cluster.md) | local-server | Accepted |
| 2026-11-18 | [An OAuth connection is a row in app.db matched to its keyring entry](2026-11-18-an-oauth-connection-is-a-row-matched-to-its-keyring-entry.md) | local-server | Accepted |
| 2026-11-18 | [A provider's credential is a key or a signer](2026-11-18-a-providers-credential-is-a-key-or-a-signer.md) | local-server | Accepted |
| 2026-11-18 | [A signed-in provider's catalog follows its connection](2026-11-18-a-signed-in-providers-catalog-follows-its-connection.md) | local-server | Accepted |
| 2026-11-19 | [A connector is an OAuth session or a granted key](2026-11-19-a-connector-is-an-oauth-session-or-a-granted-key.md) | local-server | Accepted |
| 2026-11-19 | [The Kubetail sign-in is a connector on the OAuth engine](2026-11-19-the-kubetail-sign-in-is-a-connector-on-the-oauth-engine.md) | local-server | Accepted |
| 2026-11-19 | [The AWS connector is AWS login with a DPoP-bound session](2026-11-19-the-aws-connector-is-aws-login-with-a-dpop-bound-session.md) | local-server | Accepted |
| 2026-11-19 | [The GitHub connector signs in with GitHub's device flow](2026-11-19-the-github-connector-signs-in-with-githubs-device-flow.md) | local-server | Accepted |
| 2026-11-19 | [The Google connector signs Vertex AI in the user's project](2026-11-19-the-google-connector-signs-vertex-ai-in-the-users-project.md) | local-server | Accepted |
| 2026-11-20 | [Keep a setting with a cluster scope as rows in app.db](2026-11-20-a-setting-with-scopes-is-rows.md) | local-server | Accepted |
| 2026-11-21 | [Keep the tool settings as rows in app.db](2026-11-21-tool-settings-are-rows-in-app-db.md) | local-server | Accepted |
| 2026-11-22 | [Paths are compared as files](2026-11-22-paths-are-compared-as-files.md) | local-server | Accepted |
| 2026-11-23 | [Treat two mounts of one folder as one PATH folder](2026-11-23-two-mounts-of-one-folder-are-one-path-folder.md) | local-server | Accepted |
| 2026-11-24 | [A folder grant is its own row, and a mode and a rule belong to a cluster](2026-11-24-a-folder-grant-is-its-own-row-and-a-mode-and-a-rule-belong-to-a-cluster.md) | local-server | Accepted |
| 2026-11-24 | [Keep every setting as rows in app.db](2026-11-24-settings-are-rows-in-app-db.md) | local-server | Accepted |
| 2026-11-28 | [Keep each integration behind one interface, under a core that knows none](2026-11-28-the-monitor-core-knows-no-integration.md) | local-server | Accepted |
| 2026-11-28 | [Let an integration list its targets, and keep their rows in the core](2026-11-28-an-integration-lists-its-targets-and-the-core-keeps-their-rows.md) | local-server | Accepted |
| 2026-11-28 | [Make an incident a target, a subject and a signal, holding occurrences](2026-11-28-an-incident-is-a-target-a-subject-and-a-signal-and-holds-occurrences.md) | local-server | Accepted |
| 2026-11-28 | [Keep what every incident has in columns, and the rest in the subject's attributes](2026-11-28-incidents-hold-what-every-incident-has-and-the-subjects-attributes-the-rest.md) | local-server | Accepted |
| 2026-11-28 | [Give a target one UID at a time, and an incident the UID it opened under](2026-11-28-a-target-holds-one-uid-and-an-incident-belongs-to-the-uid-it-opened-under.md) | local-server | Accepted |
| 2026-11-28 | [End an occurrence as resolved, stopped or stale](2026-11-28-an-occurrence-ends-as-resolved-stopped-or-stale.md) | local-server | Accepted |
| 2026-11-30 | [Record phase, condition and container history in place of a status summary](2026-11-30-record-phase-condition-and-container-history-in-place-of-a-status-summary.md) | local-server | Accepted |
| 2026-11-30 | [Keep a deleted object and its history in a table of its own](2026-11-30-keep-a-deleted-object-and-its-history-in-a-table-of-its-own.md) | local-server | Accepted |
| 2026-11-30 | [Record each spec change as a diff, masked when it is written](2026-11-30-record-each-spec-change-as-a-diff.md) | local-server | Accepted |
| 2026-11-30 | [Store a keyed fingerprint of each redacted value, under one key per install](2026-11-30-store-a-keyed-fingerprint-of-each-redacted-value.md) | local-server | Accepted |
| 2026-11-30 | [Keep a deleted event in a table of its own](2026-11-30-keep-a-deleted-event-in-a-table-of-its-own.md) | local-server | Superseded by [2026-11-30-key-a-deleted-event-by-its-uid-and-search-events-with-like](2026-11-30-key-a-deleted-event-by-its-uid-and-search-events-with-like.md) |
| 2026-11-30 | [Key a deleted event by its uid, and search events with LIKE](2026-11-30-key-a-deleted-event-by-its-uid-and-search-events-with-like.md) | local-server | Accepted |
| 2026-11-30 | [Vacuum a cache file above a floor, and drain it in bites the janitor wakes itself for](2026-11-30-vacuum-a-cache-file-above-a-floor-and-drain-it-in-bites.md) | local-server | Accepted |
| 2026-12-01 | [Judge the cache size limit on the pages in use](2026-12-01-judge-the-cache-size-limit-on-the-pages-in-use.md) | local-server | Accepted |
| 2026-12-01 | [Clear a kind and prune a relist a batch per transaction](2026-12-01-clear-a-kind-and-prune-a-relist-a-batch-per-transaction.md) | local-server | Accepted |
| 2026-12-01 | [Show each object's status in KubeQuery's objects view](2026-12-01-show-each-objects-status-in-kubequerys-objects-view.md) | local-server | Accepted |
| 2026-12-01 | [Keep Ollama off until the user turns it on, and dial it where OLLAMA_HOST says](2026-12-01-keep-ollama-off-until-the-user-turns-it-on.md) | local-server | Accepted |
| 2026-12-01 | [Drop the server UID from memories](2026-12-01-drop-the-server-uid-from-memories.md) | local-server | Accepted |
| 2026-12-05 | [Local-Server binds a macOS run's port and hands its forwarder the listener](2026-12-05-the-local-server-binds-a-macos-runs-port-and-hands-its-forwarder-the-listener.md) | local-server | Accepted |
| 2026-12-07 | [A monitor signal reports an object only under an agreeing status verdict](2026-12-07-a-monitor-signal-reports-an-object-only-under-an-agreeing-status-verdict.md) | local-server | Accepted |
| 2026-12-07 | [Open a monitor incident for a failing object no signal covers](2026-12-07-open-a-monitor-incident-for-a-failing-object-no-signal-covers.md) | local-server | Accepted |
| 2026-12-07 | [Read a crash loop's retry as recovering until it proves itself](2026-12-07-read-a-crash-loops-retry-as-recovering.md) | local-server | Accepted |
| 2026-12-07 | [A Pending Pod being deleted opens no pod_pending incident](2026-12-07-a-pending-pod-being-deleted-opens-no-pod-pending-incident.md) | local-server | Accepted |
| 2026-12-07 | [A Pod recovering from a crash loop is the crash loop's](2026-12-07-a-pod-recovering-from-a-crash-loop-is-the-crash-loops.md) | local-server | Accepted |
| 2026-12-07 | [Hold a recovering Pod for the crash loop only after a back-off](2026-12-07-hold-a-recovering-pod-for-the-crash-loop-only-after-a-back-off.md) | local-server | Superseded by [2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times](2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times.md) |
| 2026-12-07 | [Name a cache column after its Kubernetes field, by one convention](2026-12-07-name-a-cache-column-after-its-kubernetes-field-by-one-convention.md) | local-server | Superseded by [2026-12-07-name-a-sqlite-column-by-one-convention-in-all-three-databases](2026-12-07-name-a-sqlite-column-by-one-convention-in-all-three-databases.md) |
| 2026-12-07 | [Name a SQLite column by one convention in all three databases](2026-12-07-name-a-sqlite-column-by-one-convention-in-all-three-databases.md) | local-server | Accepted |
| 2026-12-07 | [Open a monitor incident for an object that stays pending too long](2026-12-07-open-a-monitor-incident-for-an-object-that-stays-pending-too-long.md) | local-server | Accepted |
| 2026-12-08 | [Keep a crash-loop incident open while its Pod reads as recovering](2026-12-08-keep-a-crash-loop-incident-open-while-its-pod-reads-as-recovering.md) | local-server | Accepted |
| 2026-12-08 | [Judge a crash loop's retry in the monitor, from the last run's times the cache stores](2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times.md) | local-server | Accepted |
| 2026-12-08 | [Give the folder_grants table one owning service](2026-12-08-give-the-folder-grants-table-one-owning-service.md) | local-server | Accepted |
| 2026-12-10 | [Run the login shell outside the sandbox](2026-12-10-the-login-shell-runs-outside-the-sandbox.md) | local-server | Accepted |
| 2026-12-10 | [The macOS Local-Server calls system APIs through cgo](2026-12-10-the-macos-local-server-calls-system-apis-through-cgo.md) | local-server | Accepted |
| 2026-12-10 | [A macOS credential is bound to the signed Local-Server](2026-12-10-a-macos-credential-is-bound-to-the-signed-local-server.md) | local-server | Accepted |
| 2026-12-10 | [Start every process outside the sandbox through one function](2026-12-10-start-every-process-outside-the-sandbox-through-one-function.md) | local-server | Accepted |
| 2026-12-10 | [The forwarder of a command outside the sandbox lives in outside](2026-12-10-the-forwarder-of-a-command-outside-the-sandbox-lives-in-outside.md) | local-server | Accepted |
| 2026-12-10 | [Let a folder grant open what it names](2026-12-10-let-a-folder-grant-open-what-it-names.md) | local-server | Accepted |
| 2026-12-10 | [Only a trusted shell runs outside the sandbox](2026-12-10-only-a-trusted-shell-runs-outside-the-sandbox.md) | local-server | Accepted |
| 2026-12-10 | [Start every process outside the sandbox disclaimed on macOS](2026-12-10-start-every-process-outside-the-sandbox-disclaimed.md) | local-server | Accepted |
| 2026-12-14 | [Pin the shared folder layout by its fixture, and keep the layout package internal](2026-12-14-pin-the-shared-folder-layout-by-its-fixture-and-keep-the-layout-package-internal.md) | host-contract | Accepted |
| 2026-12-17 | [Call it Local-Server in prose](2026-12-17-call-it-local-server-in-prose.md) | local-server | Accepted |
| 2026-12-18 | [Give each cache clear a new file](2026-12-18-give-each-cache-clear-a-new-file.md) | local-server | Accepted |
| 2026-12-18 | [Fold a cache's health by its worst kind](2026-12-18-fold-a-caches-health-by-its-worst-kind.md) | local-server | Accepted |
| 2026-12-18 | [Read a cache's verdicts when asked](2026-12-18-read-a-caches-verdicts-when-asked.md) | local-server | Accepted |
| 2026-12-20 | [Read the machine's time zone in Local-Server](2026-12-20-read-the-machines-time-zone-in-local-server.md) | local-server | Accepted |
| 2026-12-21 | [Share the macOS folder watch through internal/lib/kqueue](2026-12-21-share-the-macos-folder-watch-through-kqueue.md) | local-server | Accepted |
| 2026-12-22 | [A tail reads by instance, in restart order](2026-12-22-a-tail-reads-by-instance-in-restart-order.md) | local-server | Superseded by [send-a-tails-instances-as-they-are-read](2027-01-01-send-a-tails-instances-as-they-are-read.md) |
| 2026-12-22 | [Show the previous and current runs of living pods](2026-12-22-show-the-previous-and-current-runs-of-living-pods.md) | local-server | Accepted |
| 2026-12-22 | [Saved logs leave the file only through the byte budget](2026-12-22-saved-logs-leave-the-file-only-through-the-byte-budget.md) | local-server | Accepted |
| 2026-12-22 | [Drop what a restart leaves unproven](2026-12-22-drop-what-a-restart-leaves-unproven.md) | local-server | Accepted |
| 2026-12-27 | [Step past a dense second before halving toward the point](2026-12-27-step-past-a-dense-second-before-halving.md) | local-server | Superseded by [size-a-backward-reads-windows-by-a-fixed-rule](2027-01-01-size-a-backward-reads-windows-by-a-fixed-rule.md) |
| 2026-12-31 | [A server move a read met ends its page or tail](2026-12-31-a-server-move-a-read-met-ends-its-page-or-tail.md) | local-server | Accepted |
| 2027-01-01 | [Drop from the next run's start when the clock was set back](2027-01-01-drop-from-the-next-runs-start-when-the-clock-was-set-back.md) | local-server | Accepted |
| 2027-01-01 | [Read logs through the kubelet alone](2027-01-01-read-logs-through-the-kubelet-alone.md) | local-server | Accepted |
| 2027-01-01 | [Size a backward read's windows by a fixed rule](2027-01-01-size-a-backward-reads-windows-by-a-fixed-rule.md) | local-server | Accepted |
| 2027-01-01 | [Keep no place or labels on a saved stream](2027-01-01-keep-no-place-or-labels-on-a-saved-stream.md) | local-server | Accepted |
| 2027-01-01 | [Send a tail's instances as they are read](2027-01-01-send-a-tails-instances-as-they-are-read.md) | local-server | Accepted |
| 2027-01-01 | [Hold unread lines, and evict by position](2027-01-01-hold-unread-lines-and-evict-by-position.md) | local-server | Accepted |
| 2027-01-01 | [Give each container a flat share of a page's budget](2027-01-01-give-each-container-a-flat-share-of-a-pages-budget.md) | local-server | Accepted |

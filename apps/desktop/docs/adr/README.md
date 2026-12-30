# Kubetail Desktop ADRs

These ADRs record the desktop app's decisions: the webview, the Tauri host and the tooling and jobs only the app has. Local-Server's decisions are in [`local-server/docs/adr/`](../../../../local-server/docs/adr/README.md); one that spans it and the desktop stays here. A decision that holds for the whole repo, the desktop included, goes in the repo's [`docs/adr/`](../../../../docs/adr/README.md), whose README sets the rules both sequences follow: filenames, frontmatter, sections, status and the exemption from "describe the present". [`TEMPLATE.md`](TEMPLATE.md) is this sequence's copy of the template.

What differs here:

- **`scope`** is one of `cross-cutting`, `frontend`, `host`, `proto` or `repo`, with `local-server` beside a desktop part for a decision that spans both. Here `repo` means the desktop's own tooling and jobs: its signing, packaging, release files, platform splits and the security model.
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
| 2026-08-09 | [Resync via fan-out poke, not cascade](2026-08-09-poke-resync-fanout.md) | cross-cutting | Accepted |
| 2026-08-14 | [Report a dead watch as a terminal GraphQL error](2026-08-14-watch-failure-reporting.md) | cross-cutting | Accepted |
| 2026-09-02 | [Let the profile ACL protect the cache files on Windows](2026-09-02-windows-cache-files-rely-on-the-profile-acl.md) | cross-cutting | Accepted |
| 2026-09-03 | [Status mirrors the kubeconfig; the frontend draws the verdicts](2026-09-03-status-mirrors-the-kubeconfig.md) | cross-cutting | Accepted |
| 2026-09-03 | [No GraphQL operation allowlist; the shipped set converges on the schema](2026-09-03-no-graphql-operation-allowlist.md) | cross-cutting | Accepted |
| 2026-09-03 | [The schema's breadth is held by review; the capability file is pinned](2026-09-03-schema-breadth-is-held-by-review.md) | cross-cutting | Accepted |
| 2026-09-05 | [Track the advisories Tauri's dependency graph pins](2026-09-05-tauri-pinned-transitive-advisories.md) | host | Accepted |
| 2026-09-08 | [Two processes, two log files](2026-09-08-two-processes-two-log-files.md) | cross-cutting | Accepted |
| 2026-09-08 | [JSON in both log files, text rendered by the host](2026-09-08-json-logs-rendered-by-the-host.md) | cross-cutting | Accepted |
| 2026-09-08 | [Webview records get their own log file](2026-09-08-webview-records-get-their-own-log-file.md) | host | Accepted |
| 2026-09-11 | [The cluster is the app's scope](2026-09-11-the-cluster-is-the-apps-scope.md) | frontend, local-server | Accepted |
| 2026-09-16 | [A cluster is a row in app.db, mirrored into a runtime object](2026-09-16-clusters-are-rows-mirrored-into-beehive.md) | cross-cutting | Accepted |
| 2026-09-17 | [A turn is a run over its message, filed in one transaction](2026-09-17-a-turn-is-a-run-over-its-message.md) | cross-cutting | Accepted |
| 2026-09-20 | [The wire a chat is pinned to is an LLM dialect](2026-09-20-the-pin-is-an-llm-dialect.md) | cross-cutting | Accepted |
| 2026-09-23 | [A tool call shows itself from its arguments, and an approval is only the decision](2026-09-23-a-tool-call-shows-itself-from-its-arguments.md) | cross-cutting | Accepted |
| 2026-09-24 | [Memory is rows, one fact each, scoped to a cluster or every cluster](2026-09-24-memory-is-rows-scoped-to-a-cluster-or-every-cluster.md) | cross-cutting | Accepted |
| 2026-09-25 | [An agent runs in the background, as a task of the chat that owns its rows](2026-09-25-an-agent-runs-in-the-background.md) | cross-cutting | Accepted |
| 2026-09-25 | [A chat can switch to any model, and each run records the dialect it ran on](2026-09-25-a-chat-can-switch-to-any-model.md) | cross-cutting | Accepted |
| 2026-09-27 | [Keep each file in the platform's directory for its kind](2026-09-27-kubetails-files-follow-the-platforms-directory-kinds.md) | cross-cutting | Accepted |
| 2026-09-28 | [Ship Kubetail's own bwrap, with Ubuntu's profile for it](2026-09-28-kubetail-ships-its-own-bwrap.md) | cross-cutting | Accepted |
| 2026-09-28 | [The sandbox is the gate for a sandboxed command](2026-09-28-the-sandbox-is-the-gate-for-a-sandboxed-command.md) | cross-cutting | Accepted |
| 2026-09-29 | [A sandboxed command asks for each cluster write](2026-09-29-a-sandboxed-command-asks-for-each-cluster-write.md) | cross-cutting | Accepted |
| 2026-09-30 | [Leaving the sandbox is the user's switch for a chat, never the model's flag](2026-09-30-leaving-the-sandbox-is-the-users-switch-for-a-chat.md) | cross-cutting | Accepted |
| 2026-10-04 | [A prompt names the action and offers a duration](2026-10-04-a-prompt-names-the-action-and-offers-a-duration.md) | cross-cutting | Accepted |
| 2026-10-04 | [Network is the user's switch](2026-10-04-network-is-the-users-switch.md) | cross-cutting | Accepted |
| 2026-10-04 | [Ship Kubetail's own pasta, with passt's profile for it](2026-10-04-kubetail-ships-its-own-pasta.md) | cross-cutting | Accepted |
| 2026-10-04 | [A folder grant is a rule, and the file tools walk it by handle](2026-10-04-a-folder-grant-is-a-rule.md) | cross-cutting | Accepted |
| 2026-10-05 | [Secret data is a permissioned read](2026-10-05-secret-data-is-a-permissioned-read.md) | cross-cutting | Accepted |
| 2026-10-08 | [A tool whose action is what its run showed records it at the run](2026-10-08-a-shown-tool-records-its-action-at-the-run.md) | cross-cutting | Accepted |
| 2026-10-17 | [Split tests by platform file, take seams as parameters, and never sleep](2026-10-17-tests-split-by-platform-take-seams-as-parameters-and-never-sleep.md) | cross-cutting | Accepted |
| 2026-10-17 | [Let the virtual table correct its own scroll position](2026-10-17-the-virtual-table-owns-its-scroll-anchoring.md) | frontend | Accepted |
| 2026-10-17 | [Keep the chrome's shape as an app-wide default in localStorage](2026-10-17-chrome-shape-is-an-app-wide-default-in-localstorage.md) | frontend | Accepted |
| 2026-10-17 | [Hold each chat's draft and send in an outbox above the routes](2026-10-17-the-chat-outbox-holds-each-chats-send-above-the-routes.md) | frontend | Accepted |
| 2026-10-18 | [A rich view is a tool call's action](2026-10-18-a-rich-view-is-a-tool-calls-action.md) | cross-cutting | Accepted |
| 2026-10-23 | [A log read is a window over a range](2026-10-23-a-log-read-is-a-window-over-a-range.md) | cross-cutting | Accepted |
| 2026-10-24 | [A bounded log window reads its dropped lines back from a moment](2026-10-24-a-bounded-log-window-reads-dropped-lines-back.md) | cross-cutting | Accepted |
| 2026-10-26 | [Serve GraphQL and gRPC over one socket with the standard library's h2c](2026-10-26-single-socket-h2c-from-the-standard-library.md) | cross-cutting | Accepted |
| 2026-10-28 | [Tauri signs the macOS bundle in the job that installs its dependencies](2026-10-28-tauri-signs-the-macos-bundle-beside-its-dependencies.md) | repo | Accepted |
| 2026-10-29 | [Each persisted format carries its own version stamp, and a downgrade is refused only where it would break](2026-10-29-each-persisted-format-carries-its-own-version-stamp.md) | cross-cutting | Accepted |
| 2026-10-29 | [The omnibox is the cluster picker](2026-10-29-the-omnibox-is-the-cluster-picker.md) | frontend | Accepted |
| 2026-10-30 | [TypeScript coverage is measured without the React compiler](2026-10-30-typescript-coverage-is-measured-without-the-react-compiler.md) | frontend | Accepted |
| 2026-11-02 | [A series is a third kind of stream, and the pool owns its clock](2026-11-02-a-series-is-a-third-kind-of-stream-and-the-pool-owns-its-clock.md) | cross-cutting | Accepted |
| 2026-11-03 | [Connected carries the probe's class of failure as its reason](2026-11-03-connected-carries-the-probes-class-of-failure.md) | cross-cutting | Accepted |
| 2026-11-03 | [A failed kind sync carries its class of failure beside its reason](2026-11-03-a-failed-sync-carries-its-class-of-failure.md) | cross-cutting | Accepted |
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
| 2026-11-12 | [The dashboard nav groups kinds by scope and API group, and lists every kind flat](2026-11-12-the-dashboard-nav-groups-kinds-by-scope-and-api-group.md) | frontend | Accepted |
| 2026-11-12 | [The dashboard's namespace scope is a search param](2026-11-12-the-namespace-scope-is-a-search-param.md) | frontend | Accepted |
| 2026-11-15 | [designsync reads Figma over the REST API](2026-11-15-designsync-reads-figma-over-the-rest-api.md) | repo | Accepted |
| 2026-11-18 | [Accept picomatch's ReDoS advisory in dev tooling](2026-11-18-accept-picomatchs-redos-advisory-in-dev-tooling.md) | repo | Accepted |
| 2026-11-18 | [The ChatGPT connector signs in with ChatGPT's dynamic registration](2026-11-18-the-chatgpt-connector-signs-in-with-chatgpts-dynamic-registration.md) | cross-cutting | Accepted |
| 2026-11-19 | [A connector is one package, and its machinery is internal](2026-11-19-a-connector-is-one-package-and-its-machinery-is-internal.md) | cross-cutting | Accepted |
| 2026-11-20 | [A provider's credential follows one order](2026-11-20-a-providers-credential-follows-one-order.md) | cross-cutting | Accepted |
| 2026-11-20 | [The user's variables reach commands on either side of the sandbox](2026-11-20-the-users-variables-reach-commands-on-either-side-of-the-sandbox.md) | local-server, webview | Accepted |
| 2026-11-20 | [Every provider is one row, signed by one service](2026-11-20-every-provider-is-one-row-signed-by-one-service.md) | cross-cutting | Accepted |
| 2026-11-20 | [A launch restores keyring credentials in the background](2026-11-20-a-launch-restores-keyring-credentials-in-the-background.md) | cross-cutting | Accepted |
| 2026-11-21 | [Keep host.json in the Kubetail config directory](2026-11-21-host-json-lives-under-the-kubetail-config-directory.md) | host | Accepted |
| 2026-11-21 | [Linux folders follow XDG](2026-11-21-linux-folders-follow-xdg.md) | host | Accepted |
| 2026-11-22 | [Each folder kind has its own folder on every platform](2026-11-22-each-folder-kind-has-its-own-folder-on-every-platform.md) | host | Accepted |
| 2026-11-23 | [Local-Server places Kubetail's folders itself](2026-11-23-the-local-server-places-kubetails-folders-itself.md) | cross-cutting | Accepted |
| 2026-11-24 | [Follow a link to a Kubetail folder once, at start, and refuse one below it](2026-11-24-follow-a-link-to-a-kubetail-folder-once-at-start-and-refuse-one-below-it.md) | cross-cutting | Accepted |
| 2026-11-24 | [A sandboxed command's PATH is one setting the user writes](2026-11-24-the-sandbox-path-is-one-setting-the-user-writes.md) | local-server, webview | Accepted |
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
| 2026-11-28 | [Raise an alert from the host, with fixed text](2026-11-28-the-host-raises-an-alert-with-fixed-text.md) | cross-cutting | Superseded by [raise-an-os-notification-from-the-host-with-text-fixed-per-event-type](2026-12-02-raise-an-os-notification-from-the-host-with-text-fixed-per-event-type.md) |
| 2026-11-28 | [Gate detection with the target's switch, and unattended runs with the triage setting](2026-11-28-the-target-switch-gates-detection-and-the-triage-setting-gates-unattended-runs.md) | cross-cutting | Accepted |
| 2026-11-30 | [Serve the Dashboard Overview from one Local-Server read, over a stored pod status](2026-11-30-serve-the-dashboard-overview-from-one-local-server-read.md) | cross-cutting | Accepted |
| 2026-12-01 | [Judge each object's status in Local-Server, with one set of verdicts for every kind](2026-12-01-judge-each-objects-status-in-the-local-server.md) | cross-cutting | Superseded by [2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds](2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md) |
| 2026-12-01 | [Name a model provider ModelProvider where it is saved or on the wire](2026-12-01-name-a-model-provider-modelprovider-where-it-is-saved-or-on-the-wire.md) | cross-cutting | Accepted |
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
| 2026-12-05 | [Enforce Trusted Types where the engine has them](2026-12-05-enforce-trusted-types-where-the-engine-has-them.md) | cross-cutting | Accepted |
| 2026-12-05 | [The PPA publishes for Ubuntu 26.10 and drops 25.10](2026-12-05-the-ppa-publishes-for-ubuntu-26-10-and-drops-25-10.md) | repo | Accepted |
| 2026-12-06 | [The updater trusts ML-DSA-87 and ECDSA P-384 pairs, and a manifest signed at publication](2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md) | cross-cutting | Accepted |
| 2026-12-06 | [Judge each object's status in Local-Server, with labels and verdicts that agree across kinds](2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md) | cross-cutting | Accepted |
| 2026-12-06 | [Keep an object's status in one label, with no detail column](2026-12-06-keep-an-objects-status-in-one-label.md) | cross-cutting | Accepted |
| 2026-12-07 | [An open incident marks its object's status and never changes it](2026-12-07-an-open-incident-marks-its-objects-status-and-never-changes-it.md) | frontend | Accepted |
| 2026-12-07 | [Read a status per container, and a pod's from its worst](2026-12-07-read-a-status-per-container-and-the-pods-from-its-worst.md) | cross-cutting | Accepted |
| 2026-12-07 | [Alert at an incident's first occurrence, with no baseline](2026-12-07-alert-at-an-incidents-first-occurrence-with-no-baseline.md) | cross-cutting | Accepted |
| 2026-12-09 | [Grant a folder to every chat on one cluster](2026-12-09-grant-a-folder-to-every-chat-on-one-cluster.md) | cross-cutting | Accepted |
| 2026-12-11 | [Open every Local-Server connection with a challenge the host echoes](2026-12-11-every-local-server-connection-opens-with-a-challenge.md) | cross-cutting | Accepted |
| 2026-12-11 | [The COPR package builds for rawhide, EPEL 10 and Mageia](2026-12-11-the-copr-package-builds-for-rawhide-epel-10-and-mageia.md) | repo | Accepted |
| 2026-12-11 | [CI builds the COPR package on each chroot it publishes for](2026-12-11-ci-builds-the-copr-package-on-each-chroot-it-publishes-for.md) | repo | Accepted |
| 2026-12-11 | [The host checks for updates on every platform, and the webview shows its offer](2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md) | cross-cutting | Accepted |
| 2026-12-11 | [An install a package manager owns makes no update check](2026-12-11-an-install-a-package-manager-owns-makes-no-update-check.md) | repo | Accepted |
| 2026-12-11 | [Sync a localStorage key across windows where every window must agree](2026-12-11-sync-a-localstorage-key-across-windows-where-every-window-must-agree.md) | frontend | Accepted |
| 2026-12-12 | [Sign update manifests in a DSSE envelope and describe them with JSON Schema](2026-12-12-sign-update-manifests-in-a-dsse-envelope-and-describe-them-with-json-schema.md) | cross-cutting | Accepted |
| 2026-12-13 | [The updater trusts a list of update key pairs](2026-12-13-the-updater-trusts-a-list-of-update-key-pairs.md) | cross-cutting | Accepted |
| 2026-12-14 | [Each component keeps its files in a subfolder of the shared roots](2026-12-14-each-component-keeps-its-files-in-a-subfolder-of-the-shared-roots.md) | cross-cutting | Accepted |
| 2026-12-15 | [Count each kind's failing objects on read](2026-12-15-count-each-kinds-failing-objects-on-read.md) | cross-cutting | Accepted |
| 2026-12-15 | [Name Local-Server's binary kubetail-local-server](2026-12-15-name-the-local-server-binary-kubetail-local-server.md) | cross-cutting | Accepted |
| 2026-12-16 | [Keep the dashboard chat's open tabs per window, outside the URL](2026-12-16-keep-the-dashboard-chats-open-tabs-per-window-outside-the-url.md) | frontend | Accepted |
| 2026-12-17 | [Say how a subscription failed, and give its readers one phase](2026-12-17-say-how-a-subscription-failed-and-give-its-readers-one-phase.md) | cross-cutting | Accepted |
| 2026-12-17 | [Key a new chat's outbox entry by cluster](2026-12-17-key-a-new-chats-outbox-entry-by-cluster.md) | frontend | Accepted |
| 2026-12-17 | [End a tab's wait when its pane finds the chat deleted](2026-12-17-end-a-tabs-wait-when-its-pane-finds-the-chat-deleted.md) | frontend | Accepted |
| 2026-12-17 | [Build the Windows binaries without Control Flow Guard](2026-12-17-build-the-windows-binaries-without-control-flow-guard.md) | repo | Accepted |
| 2026-12-18 | [Hold a watch's last result at the fold](2026-12-18-hold-a-watchs-last-result-at-the-fold.md) | frontend | Accepted |
| 2026-12-19 | [A window names its cluster by ID in the URL](2026-12-19-a-window-names-its-cluster-by-id-in-the-url.md) | frontend | Accepted |
| 2026-12-19 | [A collection watch frame carries its item whole](2026-12-19-a-collection-watch-frame-carries-its-item-whole.md) | cross-cutting | Accepted |
| 2026-12-19 | [A send is refused by the server, and the composer draws why](2026-12-19-a-send-is-refused-by-the-server-and-the-composer-draws-why.md) | cross-cutting | Superseded by [2026-12-19-a-send-is-refused-by-the-server-and-the-view-that-sent-it-draws-why](2026-12-19-a-send-is-refused-by-the-server-and-the-view-that-sent-it-draws-why.md) |
| 2026-12-19 | [A send is refused by the server, and the view that sent it draws why](2026-12-19-a-send-is-refused-by-the-server-and-the-view-that-sent-it-draws-why.md) | cross-cutting | Accepted |
| 2026-12-19 | [A new chat starts where its switch says](2026-12-19-a-new-chat-starts-where-its-switch-says.md) | cross-cutting | Accepted |
| 2026-12-20 | [Draw a window's first times in the last timestamp settings seen](2026-12-20-draw-a-windows-first-times-in-the-last-timestamp-settings-seen.md) | frontend | Accepted |
| 2026-12-21 | [A chat's settings are its session's, and the Settings panel's modes start new chats](2026-12-21-a-chats-settings-are-its-sessions-and-the-settings-panels-modes-start-new-chats.md) | cross-cutting | Accepted |
| 2026-12-21 | [Open a chat's log views only in log windows](2026-12-21-open-a-chats-log-views-only-in-log-windows.md) | cross-cutting | Accepted |
| 2026-12-22 | [A chat's sandbox is one live record, and its options sleep outside it](2026-12-22-a-chats-sandbox-is-one-live-record-and-its-options-sleep-outside-it.md) | cross-cutting | Accepted |
| 2026-12-22 | [A sandbox is one stored record of a switch and its capabilities](2026-12-22-a-sandbox-is-one-stored-record-of-a-switch-and-its-capabilities.md) | cross-cutting | Accepted |
| 2026-12-22 | [A run holds the settings it started with](2026-12-22-a-run-holds-the-settings-it-started-with.md) | cross-cutting | Accepted |
| 2026-12-22 | [A sandbox's capabilities start at their scope's default](2026-12-22-a-sandboxs-capabilities-start-at-their-scopes-default.md) | cross-cutting | Accepted |
| 2026-12-23 | [The network switch is full network access](2026-12-23-the-network-switch-is-full-network-access.md) | cross-cutting | Accepted |
| 2026-12-23 | [Draw the log viewer in a chat's newest live card](2026-12-23-draw-the-log-viewer-in-a-chats-newest-live-card.md) | frontend | Accepted |
| 2026-12-23 | [Keep the permission mode on screen while it may be out of date](2026-12-23-keep-the-permission-mode-on-screen-while-it-may-be-out-of-date.md) | frontend | Accepted |
| 2026-12-23 | [Refuse a create from sandbox defaults that have changed](2026-12-23-refuse-a-create-from-sandbox-defaults-that-have-changed.md) | cross-cutting | Accepted |
| 2026-12-26 | [Keep what the user applies in a log window in its URL](2026-12-26-keep-what-the-user-applies-in-a-log-window-in-its-url.md) | cross-cutting | Accepted |
| 2026-12-27 | [A tool call records the sandbox it ran in as one record](2026-12-27-a-tool-call-records-the-sandbox-it-ran-in-as-one-record.md) | cross-cutting | Accepted |
| 2026-12-27 | [Set a running task's settings, and stop it, from its card in the context panel](2026-12-27-set-a-running-tasks-settings-and-stop-it-from-its-card-in-the-context-panel.md) | cross-cutting | Accepted |
| 2026-12-27 | [List a chat's own grants in no composer](2026-12-27-list-a-chats-own-grants-in-no-composer.md) | frontend | Accepted |
| 2026-12-28 | [Dock the approval request above the composer](2026-12-28-dock-the-approval-request-above-the-composer.md) | frontend | Accepted |
| 2026-12-28 | [Draw each scope's rule in the scope menu](2026-12-28-draw-each-scopes-rule-in-the-scope-menu.md) | frontend | Accepted |
| 2026-12-28 | [Start the scope menu on Once and keep a chat's last pick](2026-12-28-start-the-scope-menu-on-once-and-keep-a-chats-last-pick.md) | frontend | Accepted |
| 2026-12-30 | [Ask a Get only the user changes again on window focus](2026-12-30-ask-a-get-only-the-user-changes-again-on-window-focus.md) | frontend | Accepted |

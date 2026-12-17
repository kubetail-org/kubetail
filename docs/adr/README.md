# Architecture Decision Records

An ADR records **why** a design is the way it is: the forces, the alternatives rejected, and what the decision costs. The `CLAUDE.md` guides record **what is true now**: invariants, conventions, commands, traps. Keeping the two apart is the point. Rationale is read once; the guides are read on every task.

Rule of thumb: a paragraph in a `CLAUDE.md` that explains *why* rather than *what*, or names an option we didn't take, belongs here. So does a code comment that argues for a choice.

## Filenames

```
docs/adr/YYYY-MM-DD-short-slug.md
```

The date is the day the ADR was **written**. For a decision made earlier, the body says roughly when it was made. Several ADRs can share a date. There is one flat sequence for the whole repo, with no per-area directories: the decisions with the most reasoning behind them cross areas and would have no natural home. Scope is a frontmatter field instead.

The desktop app and Local-Server are the exceptions: each keeps its decisions in a sequence of its own, in [`apps/desktop/docs/adr/`](../../apps/desktop/docs/adr/README.md) and [`local-server/docs/adr/`](../../local-server/docs/adr/README.md). A decision about one of them goes there; one that holds for the whole repo goes here.

## Frontmatter

```yaml
---
title: Reach the Cluster API through the aggregation layer   # an imperative phrase
date: 2026-11-09
scope: cross-cutting
status: Accepted
amended_by: 2026-12-01-some-later-decision.md                # only when a later ADR replaces part of this one
---
```

`scope` is one of `cross-cutting`, `web`, `dashboard`, `cluster-api`, `cli`, `go-common`, `cluster-agent`, `proto` or `repo`. ADRs written before the move to one folder per component use `dashboard-ui` for `web` and `shared` for `go-common`, and keep those names.

## Sections

Context, Decision, Alternatives considered, Consequences, and Revisit when. Copy [`TEMPLATE.md`](TEMPLATE.md) and keep it to about a page. Prefer prose where the reasoning is a chain.

**Alternatives considered is required.** An ADR with no rejected option is documentation, and belongs in a `CLAUDE.md`.

## Referencing an ADR

Link by path and name it by its title or slug, never by date alone:

```markdown
→ [ADR: reach the Cluster API through the aggregation layer](docs/adr/2026-11-09-reach-the-cluster-api-through-the-aggregation-layer.md)
```

The path is relative to the file that holds the link, so a nested guide climbs to the root (`../../docs/adr/…` from `cluster/api/CLAUDE.md`). The `AGENTS.md` symlinks resolve it the same way.

## Status

- **`Accepted`**: in force. The only status a `CLAUDE.md` may link.
- **`Superseded by [<slug>](<path>)`**: kept for the record. Nothing outside `docs/adr/` links it.

Superseding is a normal change. Write a new ADR, flip the old one's status, and **repoint every `CLAUDE.md` link in the same commit**. A guide that links a superseded ADR is the one way this system rots.

**A later ADR may replace part of an accepted one.** The newer names what it replaces. The older keeps its status, since the rest of it is still in force, and gains an `amended_by` pointer, a list when there are several. Adding the pointer is a metadata edit, like flipping a status; the decision itself is never rewritten. A rename is not an amendment. When the whole decision goes, supersede it.

**A renamed path or name is edited in place.** A path, identifier, product or component name, job or target name, or link the code has moved away from is updated in the ADR, as are a typo and a factual error. Anything that changes what was decided, its scope or why gets a new ADR, including a deliberate change of term when the term was the decision.

## Exemption from "describe the present"

The root `CLAUDE.md` asks code comments and docs to describe only the current code. **`docs/adr/` is the one exemption.** ADRs are an append-only record: what we rejected, what we replaced and what we believed at the time is what they are for. Edit an accepted ADR only as *Status* allows. A decision that changed gets a new ADR.

## Index

| Date | ADR | Scope | Status |
| --- | --- | --- | --- |
| 2026-10-26 | [A pull request fails only for the advisories it brings in](2026-10-26-a-pull-request-fails-only-for-the-advisories-it-brings-in.md) | repo | Accepted |
| 2026-11-09 | [Record architecture decisions as ADRs](2026-11-09-record-architecture-decisions.md) | repo | Accepted |
| 2026-11-09 | [Commit generated Go and TypeScript, generate Rust at build time](2026-11-09-commit-generated-go-and-typescript-generate-rust-at-build-time.md) | cross-cutting | Accepted |
| 2026-11-09 | [Embed the UI by a copy step and render from the Vite manifest](2026-11-09-embed-the-ui-by-a-copy-step-and-render-from-the-vite-manifest.md) | cross-cutting | Accepted |
| 2026-11-09 | [Forward the caller's identity hop by hop](2026-11-09-forward-the-callers-identity-hop-by-hop.md) | cross-cutting | Accepted |
| 2026-11-09 | [GraphQL for user-facing APIs, gRPC to the agent](2026-11-09-graphql-for-user-facing-apis-grpc-to-the-agent.md) | cross-cutting | Accepted |
| 2026-11-09 | [One implementation per environment behind an interface](2026-11-09-one-implementation-per-environment-behind-an-interface.md) | cross-cutting | Accepted |
| 2026-11-09 | [Reach the Cluster API through the aggregation layer](2026-11-09-reach-the-cluster-api-through-the-aggregation-layer.md) | cross-cutting | Accepted |
| 2026-11-09 | [Read logs through two backends behind LogFetcher](2026-11-09-read-logs-through-two-backends-behind-logfetcher.md) | cross-cutting | Accepted |
| 2026-11-09 | [Authenticate the front proxy in middleware](2026-11-09-authenticate-the-front-proxy-in-middleware.md) | cluster-api | Accepted |
| 2026-11-09 | [Defend against CSRF in two layers](2026-11-09-defend-against-csrf-in-two-layers.md) | dashboard | Accepted |
| 2026-11-09 | [Check hook dependencies in the dashboard UI](2026-11-09-check-hook-dependencies-in-the-dashboard-ui.md) | dashboard-ui | Accepted |
| 2026-11-09 | [Forbid any in the dashboard UI outside tests](2026-11-09-forbid-any-in-the-dashboard-ui-outside-tests.md) | dashboard-ui | Accepted |
| 2026-11-09 | [Lint the dashboard UI with oxlint's categories and a chosen rule list](2026-11-09-lint-the-dashboard-ui-with-oxlints-categories-and-a-chosen-rule-list.md) | dashboard-ui | Accepted |
| 2026-11-09 | [Override the codegen client preset's v6 defaults](2026-11-09-override-the-codegen-client-presets-v6-defaults.md) | dashboard-ui | Accepted |
| 2026-11-09 | [Require switches over a union to list every member](2026-11-09-require-switches-over-a-union-to-list-every-member.md) | dashboard-ui | Accepted |
| 2026-11-09 | [Dependabot moves dependencies, and a person merges every update](2026-11-09-dependabot-moves-dependencies-and-a-person-merges-every-update.md) | repo | Accepted |
| 2026-11-09 | [Each Go module builds without go.work](2026-11-09-each-go-module-builds-without-go-work.md) | repo | Accepted |
| 2026-11-09 | [Each component owns its config](2026-11-09-each-component-owns-its-config.md) | repo | Accepted |
| 2026-11-09 | [Gate PRs on changed lines with Codecov's merged result](2026-11-09-gate-prs-on-changed-lines-with-codecovs-merged-result.md) | repo | Accepted |
| 2026-11-09 | [Keep the sandbox's build outputs off the host mount](2026-11-09-keep-the-sandboxs-build-outputs-off-the-host-mount.md) | repo | Accepted |
| 2026-11-09 | [Measure Go coverage across the workspace](2026-11-09-measure-go-coverage-across-the-workspace.md) | repo | Superseded by [measure-and-gate-coverage-per-area](2026-11-19-measure-and-gate-coverage-per-area.md) |
| 2026-11-09 | [Pin fsnotify to v1.8.0](2026-11-09-pin-fsnotify-to-v1-8-0.md) | repo | Accepted |
| 2026-11-09 | [Release each component by its own tag](2026-11-09-release-each-component-by-its-own-tag.md) | repo | Accepted |
| 2026-11-10 | [Attest build provenance in the release jobs](2026-11-10-attest-build-provenance-in-the-release-jobs.md) | repo | Accepted |
| 2026-11-10 | [Check generated code in CI by regenerating it](2026-11-10-check-generated-code-in-ci-by-regenerating-it.md) | repo | Accepted |
| 2026-11-10 | [Pin each toolchain to one version that CI and the images share](2026-11-10-pin-each-toolchain-to-one-version-that-ci-and-the-images-share.md) | repo | Accepted |
| 2026-11-10 | [Run each OS once on a PR and the other platforms on main](2026-11-10-run-each-os-once-on-a-pr-and-the-other-platforms-on-main.md) | repo | Accepted |
| 2026-11-10 | [Run the riscv64 jobs weekly](2026-11-10-run-the-riscv64-jobs-weekly.md) | repo | Accepted |
| 2026-11-10 | [Test each component on the platforms it ships for, or record why not](2026-11-10-test-each-component-on-the-platforms-it-ships-for.md) | repo | Accepted |
| 2026-11-09 | [Tests sit beside their files, never sleep, and take seams as parameters](2026-11-09-tests-sit-beside-their-files-never-sleep-and-take-seams-as-parameters.md) | repo | Accepted |
| 2026-11-10 | [Write release notes with a skill over deterministic tooling](2026-11-10-write-release-notes-with-a-skill-over-deterministic-tooling.md) | repo | Accepted |
| 2026-11-15 | [Agent guides sit beside the components they describe](2026-11-15-agent-guides-sit-beside-the-components-they-describe.md) | repo | Accepted |
| 2026-11-17 | [Keep one folder per component](2026-11-17-one-folder-per-component.md) | repo | Accepted |
| 2026-11-17 | [Define the CI runner matrix in one runners.json file](2026-11-17-define-the-ci-runner-matrix-in-one-runners-json-file.md) | repo | Accepted |
| 2026-11-17 | [Keep specs off main and build them on a wip branch](2026-11-17-keep-specs-off-main-and-build-them-on-a-wip-branch.md) | repo | Accepted |
| 2026-11-19 | [Require CI to merge to main](2026-11-19-require-ci-to-merge-to-main.md) | repo | Superseded by [report-ci-and-coverage-without-requiring-them-to-merge](2026-11-19-report-ci-and-coverage-without-requiring-them-to-merge.md) |
| 2026-11-19 | [Report CI and coverage without requiring them to merge](2026-11-19-report-ci-and-coverage-without-requiring-them-to-merge.md) | repo | Accepted |
| 2026-11-19 | [Measure and gate coverage per area](2026-11-19-measure-and-gate-coverage-per-area.md) | repo | Accepted |
| 2026-11-19 | [Run CI as one workflow per area](2026-11-19-run-ci-as-one-workflow-per-area.md) | repo | Accepted |
| 2026-11-19 | [Run each area's own checks locally, with CI as the backstop](2026-11-19-run-each-areas-own-checks-locally-with-ci-as-the-backstop.md) | repo | Accepted |
| 2026-11-19 | [Name workflow jobs verb first](2026-11-19-name-workflow-jobs-verb-first.md) | repo | Accepted |
| 2026-11-19 | [Run coverage and CodeQL on a push to a wip branch](2026-11-19-run-coverage-and-codeql-on-a-push-to-a-wip-branch.md) | repo | Accepted |
| 2026-11-20 | [Lint Tailwind classes in a run of their own](2026-11-20-lint-tailwind-classes-in-a-run-of-their-own.md) | web | Accepted |
| 2026-11-25 | [Keep a runner set per area in runners.json](2026-11-25-keep-a-runner-set-per-area-in-runners-json.md) | repo | Accepted |
| 2026-11-25 | [Leave Local-Server outside the fsnotify pin](2026-11-25-leave-the-local-server-outside-the-fsnotify-pin.md) | repo | Accepted |
| 2026-11-26 | [Run the stress tests as one workflow per area](2026-11-26-run-the-stress-tests-as-one-workflow-per-area.md) | repo | Accepted |
| 2026-11-26 | [Scope local test and vet runs to what a change reaches](2026-11-26-scope-local-test-and-vet-runs-to-what-a-change-reaches.md) | repo | Accepted |
| 2026-11-27 | [Hold agents to the -changed targets with a hook](2026-11-27-hold-agents-to-the-changed-targets-with-a-hook.md) | repo | Superseded by [scope-the-bare-vet-test-and-cover-targets-and-run-the-full-check-with-full-1](2026-11-28-scope-the-bare-vet-test-and-cover-targets-and-run-the-full-check-with-full-1.md) |
| 2026-11-28 | [Scope the bare vet, test and cover targets, and run the full check with FULL=1](2026-11-28-scope-the-bare-vet-test-and-cover-targets-and-run-the-full-check-with-full-1.md) | repo | Accepted |
| 2026-11-29 | [Run every CI check through make or a script](2026-11-29-run-every-ci-check-through-make-or-a-script.md) | repo | Accepted |
| 2026-11-29 | [Run only the changed scripts' bats files on Windows and macOS on a PR](2026-11-29-run-only-the-changed-scripts-bats-files-on-windows-and-macos-on-a-pr.md) | repo | Accepted |
| 2026-12-04 | [Build and install the desktop's Linux packages on every push to main](2026-12-04-build-and-install-the-desktops-linux-packages-on-every-push-to-main.md) | repo | Superseded by [run-the-build-checks-daily](2026-12-04-run-the-build-checks-daily.md) |
| 2026-12-04 | [Call the package workflows from packages.yml with a concurrency group](2026-12-04-call-the-package-workflows-from-packages-yml-with-a-concurrency-group.md) | repo | Superseded by [run-the-build-checks-daily](2026-12-04-run-the-build-checks-daily.md) |
| 2026-12-04 | [Let the releaser judge the desktop's Linux packages before tagging](2026-12-04-let-the-releaser-judge-the-desktops-linux-packages-before-tagging.md) | repo | Accepted |
| 2026-12-04 | [Run the build checks daily](2026-12-04-run-the-build-checks-daily.md) | repo | Accepted |
| 2026-12-04 | [Move the repo to Go 1.27](2026-12-04-move-the-repo-to-go-1-27.md) | repo | Accepted |
| 2026-12-05 | [Spell out a job's matrix values in its name](2026-12-05-spell-out-a-jobs-matrix-values-in-its-name.md) | repo | Accepted |
| 2026-12-06 | [Sign releases with ML-DSA-87](2026-12-06-sign-releases-with-ml-dsa-87.md) | repo | Accepted |
| 2026-12-11 | [Run the publish workflows from one caller](2026-12-11-run-the-publish-workflows-from-one-caller.md) | repo | Accepted |
| 2026-12-11 | [Keep the packages' Go floor apart from the CI pin](2026-12-11-keep-the-packages-go-floor-apart-from-the-ci-pin.md) | repo | Accepted |
| 2026-12-12 | [Pass secrets to the called publish workflows](2026-12-12-pass-secrets-to-the-called-publish-workflows.md) | repo | Accepted |
| 2026-12-12 | [Give the CLI update key pairs of its own](2026-12-12-give-the-cli-update-key-pairs-of-its-own.md) | cli | Accepted |
| 2026-12-13 | [Know a managed install by a marker or its path](2026-12-13-know-a-managed-install-by-a-marker-or-its-path.md) | cli | Accepted |
| 2026-12-13 | [Check a signed manifest in the background and only notify](2026-12-13-check-a-signed-manifest-in-the-background-and-only-notify.md) | cli | Accepted |
| 2026-12-13 | [Show no update notice in the Dashboard and check no chart](2026-12-13-show-no-update-notice-in-the-dashboard-and-check-no-chart.md) | cross-cutting | Accepted |
| 2026-12-14 | [Give Local-Server a top-level folder](2026-12-14-give-the-local-server-a-top-level-folder.md) | repo | Accepted |
| 2026-12-14 | [Keep each server's contract in the server's folder](2026-12-14-keep-each-servers-contract-in-the-servers-folder.md) | repo | Accepted |
| 2026-11-09 | [Share informers and gate each caller with an access review](2026-11-09-share-informers-and-gate-each-caller-with-an-access-review.md) | shared | Accepted |

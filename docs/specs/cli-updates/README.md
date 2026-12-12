# CLI update notice

Replaces the CLI's update check with the desktop's design: a signed manifest on `updates.kubetail.com`, checked only by installs no package manager owns, shown as a quiet notice.

Answers #2310. Built on `wip/cli-updates`.

## Goal

Today `cli/internal/updatecheck` asks the GitHub API for the repo's latest release around every command, for every install, and prints a warning on stderr each time. A stale cache makes the command wait at exit for up to 10 seconds. The same package lists Helm releases to warn about the cluster's chart. The Dashboard has a second checker of its own: `cliLatestVersion` calls GitHub uncached, and `apps/web` keeps its own cache and dismissal.

When this lands:

- **The CLI is the one checker**, and it trusts only a manifest signed by both keys of a pair built into it.
- **An install a package manager owns makes no request and shows nothing.**
- **A direct install sees one line, at most once a day per version across successive commands**, naming the version and its release page. The CLI never installs anything.
- **The check can be turned off.**
- **The Dashboard and the web UI show no update notice.** `kubetail serve` and the Dashboard it embeds are to be removed in favour of the desktop app, so nothing new is built for them.
- **Nothing checks the cluster's chart**: not the CLI, the Dashboard or the web UI. It comes back later as work of its own.

## Decisions

Settled before these specs. Each step's *When it lands* names the ADR that records its own.

| Decision | Choice | Step |
|---|---|---|
| Keys | A CLI update pair of its own, current and standby, apart from the desktop's and the release's | 1a |
| Who checks | Direct installs. A managed install is one with a marker file or under a package manager's own directory | 1b |
| Notice or self-update | Notice only | 2b |
| Chart check | Removed from the CLI, the Dashboard and the web UI | 0, 3 |
| The Dashboard's notice | Removed, not rebuilt: `kubetail serve` is leaving | 3 |
| What the notice promises | A courtesy: no lock, the cache is the last fetch's answer and may lag the channel by one fetch, and the network can delay it as it can the desktop's | 2b |

## Steps

Every step in a wave can be built at the same time. Each is one PR into `wip/cli-updates`.

| Step | Spec | Needs | Status |
|---|---|---|---|
| 0 | [Remove the check](0-remove-the-check.md) | — | Planned |
| 1a | [Verifier and keys](1a-verifier-and-keys.md) | 0 | Planned |
| 1b | [Install channel](1b-install-channel.md) | 0 | Planned |
| 2a | [Publication](2a-publication.md) | 1a | Planned |
| 2b | [The check](2b-check.md) | 1a, 1b | Planned |
| 3 | [Dashboard and web](3-dashboard-and-web.md) | 0 | Planned |

## By hand

A maintainer does these. The first two come before `wip/cli-updates` lands, since `release-cli.yml` refuses placeholder keys from step 1a on.

1. Generate both pairs and commit their public keys (`apps/desktop/docs/update-keys.md`, *Set up the keys*).
2. Create the `cli-update-signing` environment and set its two secrets.
3. Give the `updates` environment's AWS role what the upload job uses, scoped to the CLI's prefix: `s3:ListBucket` on the bucket for the listing the job sends, whose prefix is `cli/stable/latest-`, and `s3:GetObject`, `s3:PutObject` and `s3:DeleteObject` on `cli/stable/latest-*.json`. A condition that admits only `cli/stable/` refuses that listing. The job lists and downloads the live envelopes before it plans, and deletes retired ones. Run the listing with the role, on the empty prefix, before the first publication.
4. After the first signed final is published, remove step 2a's bootstrap condition from the daily check, and set step 1b's first version in `check-channels-cli.yml` to that final.

## Rollout

The endpoint starts absent, which a check reads as no update. `cli/v0.18.3`, the latest final, was released before `release-cli.yml` signed `SHA512SUMS`, so step 2a's signer refuses it and nothing seeds the endpoint by hand. The first final released after this lands carries both the check and the signed lists, and its publication writes the first envelope. No step makes an exception to a signature check.

## When it lands

The `wip/cli-updates` PR deletes this README, the last file of the sequence, and closes #2310.

# Step 3: Dashboard and web

Removes the update notices from the Dashboard and the web UI: the CLI's and the chart's. `kubetail serve` and the Dashboard it embeds are to be removed in favour of the desktop app, so the Dashboard gains no new notice. A user of `kubetail serve` sees the CLI's notice in the terminal.

Needs: step 2b, landed on `wip/cli-updates`, after which the CLI no longer imports `libs/go-common/versioncheck`.

## Design

Everything below goes, in both environments:

- **Dashboard**: the `cliLatestVersion` and `clusterVersionStatus` queries and the `VersionStatus` type, their resolvers, the resolver's version checker and Helm release lister, and its read of `KUBETAIL_CHART_VERSION`. `helmListReleases` has a resolver of its own and stays.
- **Web UI**: `update-notifications.tsx` and `UpdateBanner.tsx`; the `CLI_LATEST_VERSION` and `CLUSTER_VERSION_STATUS` operations in `ops.ts`; `UpdateNotificationProvider` in `main.tsx`, whose `RouterProvider` child and the separate `KubeConfigEffect` stay; what `AppLayout.tsx` and `ServerStatus.tsx` draw from them; and `NotificationsPopover.tsx` with its bell in `Footer.tsx`, which shows nothing else.
- **The CLI's version in the page**: `CLIVersion` in `dashboard/pkg/config`, `cliVersion` in the page's runtime config and `app-config.ts`, and its assignment in `cli/cmd/serve.go`, if nothing else reads them.
- **`libs/go-common`**: the `versioncheck` package and its mock, and `helm.OldestChartVersion` and `helm.IsUpdateAvailable` if nothing else calls them.

The schema change needs `make generate` and `make vet-web`. Neither `hack/tilt/kubetail.yaml` nor `e2e/manifests/base.yaml.tmpl` sets `KUBETAIL_CHART_VERSION`. The Helm chart may stop setting it: say so in the PR.

## Tasks

1. Remove the two queries and the type from the schema together with the web operations that ask for them and everything that uses those, and the tests and mocks of each: the banner's, the provider's, the popover's and the two resolvers'. Then regenerate. `make generate` runs the web codegen against both the schema and `apps/web/src/lib/graphql/dashboard/*.ts`, so neither half is green alone. The Go resolver interface and model and the TypeScript documents change in the same commit.
2. Remove the resolvers' checker and lister and the CLI's version in the page, each with its tests.
3. Remove `libs/go-common/versioncheck` and the helpers nothing calls.

## Acceptance

- The Dashboard's schema has no `cliLatestVersion`, `clusterVersionStatus` or `VersionStatus`.
- `helmListReleases` answers as it did.
- Nothing in the CLI, the Dashboard or the web UI requests a release list from GitHub.
- The web UI renders its layout, settings and server status in both environments, with no bell and no update notice.
- `make check-generated` passes.

## When it lands

- **`dashboard/CLAUDE.md`** and **`apps/web/CLAUDE.md`**, where they describe the resolvers or the notices.
- **`cli/CLAUDE.md`**: where it says `loadServerConfig` supplies the CLI's version.
- **`libs/go-common/CLAUDE.md`**: its lines naming `versioncheck/github_test.go` and `versioncheck/mock`.
- **`libs/graphql/CLAUDE.md`**, if it names a removed query.
- **ADR** in `docs/adr/`: nothing checks the cluster's chart, and the Dashboard shows no update notice. It says which part of [release each component by its own tag](../../adr/2026-11-09-release-each-component-by-its-own-tag.md) it changes, the chart notice, and that `cliVersion` leaves the runtime config [embed the UI by a copy step](../../adr/2026-11-09-embed-the-ui-by-a-copy-step-and-render-from-the-vite-manifest.md) describes.
- Delete this spec and its row in the README.

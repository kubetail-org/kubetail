# Step 0: Remove the check

Removes the CLI's update check and its chart check, so the steps that follow build `cli/internal/updatecheck` from an empty package.

Needs: nothing.

## Design

Everything below goes:

- **`cli/internal/updatecheck`**: the package and its tests, with the GitHub check, the Helm release lister and their caches.
- **`cli/cmd/root.go`**: `PersistentPreRunE`, `PersistentPostRunE`, `resolveUpdateCheckOptions`, `cachedUpdateOpts` and `waitForRefresh`. `colorizeWarning` stays: `logs` uses it.

The CLI then imports `libs/go-common/versioncheck` no more. The Dashboard still does, until step 3.

Until step 2b lands, a build of `wip/cli-updates` checks nothing. Nothing ships from the branch before it merges whole.

The cache files the old check wrote stay on users' machines. Step 2b deletes them.

## Tasks

1. Remove the package and its wiring in `root.go`.

## Acceptance

- No command makes a request to GitHub or lists Helm releases, before or after it runs.
- `cli` imports neither `cli/internal/updatecheck` nor `libs/go-common/versioncheck`.

## When it lands

- **`cli/CLAUDE.md`**: drop the update check's line in *Commands* and `updatecheck.Options` from the seams line in *Tests*.
- Delete this spec and its row in the README.

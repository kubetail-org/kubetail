#!/usr/bin/env bash
# Passes once the desktop's Linux packages have passed on a commit: a
# packages.yml run on it whose desktop jobs all succeeded, or a dispatched
# packages-desktop.yml run on it that succeeded. Fails once a desktop job or a
# dispatched run fails, and waits while a run on the commit is in progress.
#
# When no run on the commit holds a verdict, as when a newer push replaced its
# pending packages.yml run, it dispatches packages-desktop.yml on <ref>, which
# must point at <sha>, and waits for that run. The caller bounds the wait.
#
#   bash scripts/check-desktop-packages.sh <sha> <ref>
#
# Needs GH_TOKEN with actions: write, and GITHUB_REPOSITORY. POLL_SECONDS sets
# the time between polls (default 60).
set -euo pipefail

sha=$1
ref=$2
poll_seconds=${POLL_SECONDS:-60}
api="repos/$GITHUB_REPOSITORY/actions"

# Judges a packages.yml run by its desktop jobs alone, so another component's
# failure blocks no desktop release. A run replaced before it started, or
# cancelled, holds no verdict.
# shellcheck disable=SC2016 # $status is jq's.
desktop_jobs='
  map(select(.name | startswith("desktop / ")))
  | if any(.conclusion == "failure" or .conclusion == "timed_out") then "fail"
    elif $status != "completed" then "pending"
    elif any(.conclusion == "success")
      and all(.conclusion == "success" or .conclusion == "skipped") then "pass"
    else "none" end'

# Prints one verdict per run on the commit: pass, fail, pending or none.
verdicts() {
	gh api "$api/workflows/packages.yml/runs?head_sha=$sha&per_page=100" \
		--jq '.workflow_runs[] | [.id, .status] | @tsv' |
		while IFS="$(printf '\t')" read -r id status; do
			# -b: a Windows jq ends lines with CRLF without it.
			gh api --paginate "$api/runs/$id/jobs?per_page=100" --jq '.jobs[]' |
				jq -brs --arg status "$status" "$desktop_jobs"
		done
	gh api "$api/workflows/packages-desktop.yml/runs?head_sha=$sha&event=workflow_dispatch&per_page=100" \
		--jq '.workflow_runs[]
			| if .status != "completed" then "pending"
			  elif .conclusion == "success" then "pass"
			  else "fail" end'
}

dispatched=
while :; do
	v="$(verdicts)"
	if grep -qx pass <<<"$v"; then
		echo "the desktop's packages passed on $sha"
		exit 0
	elif grep -qx pending <<<"$v"; then
		echo "waiting for the run on $sha"
	elif grep -qx fail <<<"$v"; then
		echo "the desktop's packages failed on $sha" >&2
		exit 1
	elif [ -z "$dispatched" ]; then
		echo "no run on $sha holds a verdict: dispatching packages-desktop.yml on $ref"
		gh workflow run packages-desktop.yml --repo "$GITHUB_REPOSITORY" --ref "$ref"
		dispatched=1
	else
		echo "waiting for the dispatched run to start"
	fi
	sleep "$poll_seconds"
done

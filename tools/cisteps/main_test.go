// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// workflow returns a workflow whose job id runs one step: the marker line,
// when not empty, then the step's run.
func workflow(job, marker, run string) string {
	var b strings.Builder
	b.WriteString("jobs:\n  " + job + ":\n    runs-on: ubuntu-24.04\n    steps:\n")
	b.WriteString("      - uses: actions/checkout@v7\n")
	if marker != "" {
		b.WriteString("      " + marker + "\n")
	}
	b.WriteString("      - name: Step\n        run: " + run + "\n")
	return b.String()
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name   string
		yaml   string
		passes bool
	}{
		{"a go command", workflow("test", "", "go test ./..."), false},
		{"a script run by sh", workflow("lint", "", "sh scripts/check-license-headers.sh cli dashboard"), false},
		{"a script outside scripts/", workflow("lint", "", "bash e2e/scripts/build.sh"), false},
		{"a path that leaves scripts/", workflow("lint", "", "bash scripts/../e2e/scripts/build.sh"), false},
		{"a test of a command's output", workflow("lint", "", `test -z "$(gofmt -l cli dashboard)"`), false},
		{"an assertion", workflow("check", "", `test "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns)" = 1`), false},
		{"a go command with a marker and no reason", workflow("test", "# ci-inline:", "go test ./..."), false},
		{"a script with a marker and no reason", workflow("lint", "# ci-inline: ", "sh scripts/check-license-headers.sh cli dashboard"), false},
		{"a test with a marker and no reason", workflow("lint", "# ci-inline:", `test -z "$(gofmt -l cli dashboard)"`), false},
		{"an assertion with a marker and no reason", workflow("check", "# ci-inline:", `test "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns)" = 1`), false},
		{"a command chained to make", workflow("lint", "", "make lint-cli && go test ./..."), false},
		{"make piped to another command", workflow("lint", "", "make lint-cli | tee out"), false},
		{"make in a command substitution", workflow("lint", "", "make lint-cli $(go env GOOS)"), false},
		{"a make target", workflow("lint", "", "make lint-cli"), true},
		{"make after assignments", workflow("e2e", "", "KIND_NODE_IMAGE=… make test-e2e FULL=1"), true},
		{"make with a quoted variable", workflow("coverage", "", `make test-cli FULL=1 OUT="$OUT"`), true},
		{"a script", workflow("stress", "", "bash scripts/stress.sh cli"), true},
		{"a script with a quoted argument", workflow("coverage", "", `bash scripts/cover-profile.sh cli "$OUT"`), true},
		{"a script after assignments", workflow("coverage", "", `LEG=linux bash scripts/cover-profile.sh desktop-sidecar "$OUT"`), true},
		{"a command chained to a script", workflow("stress", "", "bash scripts/stress.sh cli && go test ./..."), false},
		{"a script piped to another command", workflow("stress", "", "bash scripts/stress.sh cli | tee out"), false},
		{"a script in a command substitution", workflow("coverage", "", "bash scripts/cover-profile.sh cli $(go env GOOS)"), false},
		{"a script named by a prefix", workflow("lint", "", "bash scripts/stress.shx cli"), false},
		{"a marked step with a reason", workflow("check", "# ci-inline: asserts the runner restricts user namespaces", `test "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns)" = 1`), true},
		{"a marker above other comments", "jobs:\n  check:\n    steps:\n      # ci-inline: setup, not a check\n      # Installs bats.\n      - name: Step\n        run: brew install bats-core\n", true},
		{"a marker on a step before", "jobs:\n  check:\n    steps:\n      # ci-inline: setup, not a check\n      - name: One\n        run: brew install bats-core\n      - name: Two\n        run: go test ./...\n", false},
		{"a plan job's true", workflow("plan", "", `"true"`), true},
		{"another job's true", workflow("lint", "", `"true"`), false},
		{"a script of make lines", workflow("lint", "", "|\n          make lint-cli\n\n          GOOS=windows make vet-cli FULL=1"), true},
		{"make after a single-quoted assignment", workflow("test", "", "LABEL='desktop host' make test-desktop-host FULL=1"), false},
		{"make after a double-quoted assignment", workflow("test", "", `LABEL="desktop host" make test-desktop-host FULL=1`), false},
		{"a quoted assignment hiding a chain", workflow("test", "", "LABEL='a;b' make lint-cli && go test ./..."), false},
		{"make after an escaped space in an assignment", workflow("test", "", `LABEL=one\ make printf verified`), false},
		{"make with a comment after a tab", workflow("test", "", "|\n          make lint-cli\t# comment"), false},
		{"make inside a quoted assignment", workflow("test", "", "LABEL='use make here' go test ./..."), false},
		{"make inside a double-quoted assignment", workflow("test", "", `LABEL="use make here" go test ./...`), false},
		{"an operator inside a quoted assignment", workflow("test", "", "LABEL='a;b' make lint-cli"), false},
		{"a quoted assignment, then a chained command", workflow("test", "", "LABEL='desktop host' make lint-cli && go vet ./..."), false},
		{"make with a trailing comment", workflow("test", "", "|\n          make test-tools # vet and test"), false},
		{"a plan step reused by alias in another job", "jobs:\n  plan:\n    steps:\n      - &noop\n        run: \"true\"\n  test:\n    steps:\n      - *noop\n", false},
		{"a run reused by alias in another job", "jobs:\n  plan:\n    steps:\n      - run: &noop \"true\"\n  test:\n    steps:\n      - run: *noop\n", false},
		{"a make step reused by alias", "jobs:\n  a:\n    steps:\n      - &lint\n        run: make lint-cli\n  b:\n    steps:\n      - *lint\n", true},
		{"a marked step reused by alias with no marker", "jobs:\n  a:\n    steps:\n      # ci-inline: setup, not a check\n      - &install\n        run: brew install bats-core\n  b:\n    steps:\n      - *install\n", false},
		{"a script of make and script lines", workflow("lint", "", "|\n          make lint-cli\n          bash scripts/stress.sh cli"), true},
		{"a script with one other line", workflow("lint", "", "|\n          make lint-cli\n          go vet ./..."), false},
		{"steps with no run", "jobs:\n  build:\n    steps:\n      - uses: actions/checkout@v7\n  call:\n    uses: ./.github/workflows/x.yml\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems, err := check([]byte(tt.yaml))
			if err != nil {
				t.Fatal(err)
			}
			if tt.passes && len(problems) > 0 {
				t.Errorf("problems = %q, want none", problems)
			}
			if !tt.passes && len(problems) == 0 {
				t.Error("passes, want a problem")
			}
		})
	}
}

func TestCheck_NamesTheLineJobAndStep(t *testing.T) {
	problems, err := check([]byte(workflow("lint", "", "go vet ./...")))
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || !strings.HasPrefix(problems[0], `6: job lint, step "Step": `) {
		t.Fatalf("problems = %q, want one at line 6", problems)
	}
}

func TestCheck_SaysAMarkerNeedsAReason(t *testing.T) {
	problems, err := check([]byte(workflow("lint", "# ci-inline:", "go vet ./...")))
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "reason") {
		t.Fatalf("problems = %q, want one naming the missing reason", problems)
	}
}

func TestRun_ChecksTheAreaWorkflowsAlone(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"ci-a.yml":       workflow("lint", "", "go vet ./..."),
		"coverage-a.yml": workflow("measure", "", "go test ./..."),
		"stress-a.yml":   workflow("stress", "", "go test ./..."),
		"release-a.yml":  workflow("release", "", "go build ./..."),
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	err := run(dir)
	if err == nil {
		t.Fatal("passes, want each area workflow to fail")
	}
	for _, name := range []string{"ci-a.yml", "coverage-a.yml", "stress-a.yml"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("err = %v, want it to name %s", err, name)
		}
	}
	if strings.Contains(err.Error(), "release-a.yml") {
		t.Errorf("checks a workflow outside the areas: %v", err)
	}
}

// The repo's own workflows pass.
func TestRun_Workflows(t *testing.T) {
	if err := run("../../.github/workflows"); err != nil {
		t.Error(err)
	}
}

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

// Command cisteps checks that every step of a ci-*.yml, coverage-*.yml or
// stress-*.yml workflow that runs a script runs make or one of the repo's
// scripts, so the Makefile and scripts/ are the one record of what CI checks.
// A step passes when each line of its script is a make command or a
// `bash scripts/<name>.sh` command, after any VAR=value assignments, chained
// to nothing. A value may be quoted; a line with a comment fails, so a
// comment goes above the step. A step that must run something else carries a marker, with its
// reason, among the comments above its first key:
//
//	# ci-inline: runs the image this job just built
//
// A plan job's `run: true` is the one other step that passes.
// `make lint-repo-yaml` runs it.
//
//	go run ./cisteps ../.github/workflows
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"
)

// The workflows whose steps run checks.
var patterns = []string{"ci-*.yml", "coverage-*.yml", "stress-*.yml"}

var (
	// A bare value takes no quote, so a quoted value is matched whole and a
	// word inside it is never read as the command.
	commandLine = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*=('[^']*'|"[^"]*"|[^\s'"]*)\s+)*(make|bash scripts/[A-Za-z0-9_-]+\.sh)(\s|$)`)
	marker      = regexp.MustCompile(`^#\s*ci-inline:(.*)$`)
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: cisteps <workflows dir>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dir string) error {
	var errs []error
	for _, pattern := range patterns {
		paths, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			return err
		}
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			problems, err := check(data)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			for _, p := range problems {
				errs = append(errs, fmt.Errorf("%s:%s", path, p))
			}
		}
	}
	return errors.Join(errs...)
}

// check returns a problem, prefixed by its line, per step of the workflow
// that runs something other than make or a script with no marker to say why.
func check(data []byte) ([]string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	jobs := value(resolve(doc.Content[0]), "jobs")
	if jobs == nil {
		return nil, nil
	}
	lines := strings.Split(string(data), "\n")
	var problems []string
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		job := jobs.Content[i].Value
		steps := value(jobs.Content[i+1], "steps")
		if steps == nil {
			continue
		}
		for _, step := range steps.Content {
			// A step reused by alias is checked where it is reused: as a
			// step of this job, under the comments above the alias.
			line := step.Line
			step = resolve(step)
			problem := stepProblem(job, step, line, lines)
			if problem == "" {
				continue
			}
			where := "job " + job
			if n := value(step, "name"); n != nil {
				where += fmt.Sprintf(", step %q", n.Value)
			}
			problems = append(problems, fmt.Sprintf("%d: %s: %s", line, where, problem))
		}
	}
	return problems, nil
}

// stepProblem returns what is wrong with a step of job, or "" when it passes.
// lines are the workflow's, for the comments above line, where the step sits.
func stepProblem(job string, step *yaml.Node, line int, lines []string) string {
	script := value(step, "run")
	if script == nil {
		return ""
	}
	if job == "plan" && script.Value == "true" {
		return ""
	}
	reason, marked := markerAbove(lines, line)
	switch {
	case marked && reason == "":
		return "its ci-inline marker gives no reason"
	case marked || runsCommand(script.Value):
		return ""
	}
	return "runs something other than make or a script: run it through a make target or `bash scripts/<name>.sh`, or mark it `# ci-inline: <reason>`"
}

// value returns the value of key in a mapping node, or nil, with any alias
// resolved.
func value(node *yaml.Node, key string) *yaml.Node {
	node = resolve(node)
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return resolve(node.Content[i+1])
		}
	}
	return nil
}

// resolve returns the node an alias names, or the node itself.
func resolve(node *yaml.Node) *yaml.Node {
	for node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

// markerAbove reports whether the comment lines just above line, which
// counts from 1, hold a ci-inline marker, and its reason.
func markerAbove(lines []string, line int) (reason string, marked bool) {
	for i := line - 2; i >= 0; i-- {
		text := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(text, "#") {
			break
		}
		if m := marker.FindStringSubmatch(text); m != nil {
			return strings.TrimSpace(m[1]), true
		}
	}
	return "", false
}

// runsCommand reports whether each line of a script is a make command or a
// `bash scripts/<name>.sh` command, after any VAR=value assignments, with no
// other command chained to it.
func runsCommand(script string) bool {
	found := false
	for line := range strings.Lines(script) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !commandLine.MatchString(line) || strings.ContainsAny(line, "&|;<>`") || strings.Contains(line, "$(") || strings.Contains(line, " #") {
			return false
		}
		found = true
	}
	return found
}

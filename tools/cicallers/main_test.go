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

func TestCheck(t *testing.T) {
	areas := []string{"ci-a.yml", "ci-b.yml"}
	tests := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{"passes", `
jobs:
  a: {uses: ./.github/workflows/ci-a.yml}
  b: {uses: ./.github/workflows/ci-b.yml}
`, ""},
		{"misses an area", `
jobs:
  a: {uses: ./.github/workflows/ci-a.yml}
  other: {runs-on: ubuntu-24.04}
`, "no job calls ci-b.yml"},
		{"no jobs", `on: push`, "no jobs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := check([]byte(tt.yaml), areas)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestRun_NamesTheCaller(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"ci.yml":               "jobs:\n  other: {runs-on: ubuntu-24.04}\n",
		"ci-a.yml":             "on: workflow_call\n",
		"coverage.yml":         "jobs:\n  a: {uses: ./.github/workflows/coverage-a.yml}\n",
		"coverage-a.yml":       "on: workflow_call\n",
		"check-builds.yml":     "jobs:\n  a: {uses: ./.github/workflows/check-builds-a.yml}\n",
		"check-builds-a.yml":   "on: workflow_call\n",
		"check-channels.yml":   "jobs:\n  a: {uses: ./.github/workflows/check-channels-a.yml}\n",
		"check-channels-a.yml": "on: workflow_call\n",
		"publish.yml":          "jobs:\n  a: {uses: ./.github/workflows/publish-a.yml}\n",
		"publish-a.yml":        "on: workflow_call\n",
		"stress.yml":           "jobs:\n  a: {uses: ./.github/workflows/stress-a.yml}\n",
		"stress-a.yml":         "on: workflow_call\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	err := run(dir)
	if err == nil || !strings.Contains(err.Error(), "ci.yml: no job calls ci-a.yml") {
		t.Fatalf("err = %v, want ci.yml to miss ci-a.yml", err)
	}
	for _, other := range []string{"coverage.yml", "check-builds.yml", "check-channels.yml", "publish.yml", "stress.yml"} {
		if strings.Contains(err.Error(), other) {
			t.Errorf("blames %s: %v", other, err)
		}
	}
}

// A check-channels-*.yml that check-channels.yml does not call fails.
func TestRun_ChecksTheChannelsCaller(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"ci.yml":               "jobs:\n  a: {uses: ./.github/workflows/ci-a.yml}\n",
		"ci-a.yml":             "on: workflow_call\n",
		"coverage.yml":         "jobs:\n  a: {uses: ./.github/workflows/coverage-a.yml}\n",
		"coverage-a.yml":       "on: workflow_call\n",
		"check-builds.yml":     "jobs:\n  a: {uses: ./.github/workflows/check-builds-a.yml}\n",
		"check-builds-a.yml":   "on: workflow_call\n",
		"check-channels.yml":   "jobs:\n  a: {uses: ./.github/workflows/check-channels-a.yml}\n",
		"check-channels-a.yml": "on: workflow_call\n",
		"check-channels-b.yml": "on: workflow_call\n",
		"publish.yml":          "jobs:\n  a: {uses: ./.github/workflows/publish-a.yml}\n",
		"publish-a.yml":        "on: workflow_call\n",
		"stress.yml":           "jobs:\n  a: {uses: ./.github/workflows/stress-a.yml}\n",
		"stress-a.yml":         "on: workflow_call\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	err := run(dir)
	if err == nil || !strings.Contains(err.Error(), "check-channels.yml: no job calls check-channels-b.yml") {
		t.Fatalf("err = %v, want check-channels.yml to miss check-channels-b.yml", err)
	}
}

// A publish-*.yml that publish.yml does not call fails, except
// publish-cli-updates.yml and publish-desktop-updates.yml, which it
// dispatches.
func TestRun_ChecksThePublishCaller(t *testing.T) {
	tests := []struct {
		name    string
		area    string
		wantErr string
	}{
		{"misses a channel", "publish-b.yml", "publish.yml: no job calls publish-b.yml"},
		{"skips the desktop's updates", "publish-desktop-updates.yml", ""},
		{"skips the CLI's updates", "publish-cli-updates.yml", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{
				"ci.yml":               "jobs:\n  a: {uses: ./.github/workflows/ci-a.yml}\n",
				"ci-a.yml":             "on: workflow_call\n",
				"coverage.yml":         "jobs:\n  a: {uses: ./.github/workflows/coverage-a.yml}\n",
				"coverage-a.yml":       "on: workflow_call\n",
				"check-builds.yml":     "jobs:\n  a: {uses: ./.github/workflows/check-builds-a.yml}\n",
				"check-builds-a.yml":   "on: workflow_call\n",
				"check-channels.yml":   "jobs:\n  a: {uses: ./.github/workflows/check-channels-a.yml}\n",
				"check-channels-a.yml": "on: workflow_call\n",
				"publish.yml":          "jobs:\n  a: {uses: ./.github/workflows/publish-a.yml}\n",
				"publish-a.yml":        "on: workflow_call\n",
				tt.area:                "on: workflow_dispatch\n",
				"stress.yml":           "jobs:\n  a: {uses: ./.github/workflows/stress-a.yml}\n",
				"stress-a.yml":         "on: workflow_call\n",
			}
			for name, body := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			err := run(dir)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// The repo's own workflows pass.
func TestRun_Workflows(t *testing.T) {
	if err := run("../../.github/workflows"); err != nil {
		t.Error(err)
	}
}

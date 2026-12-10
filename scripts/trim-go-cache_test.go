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

//go:build ignore

// Run from the repo root:
//
//	go test scripts/trim-go-cache.go scripts/trim-go-cache_test.go
package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

var cutoff = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

// entry creates a cache entry under dir, a file or, as an executable is, a
// directory holding one, last modified at mtime.
func entry(t *testing.T, dir, name string, isDir bool, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if isDir {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(path, "exe")
		if err := os.WriteFile(exe, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Older than the cutoff: only the directory's own time counts.
		if err := os.Chtimes(exe, cutoff.Add(-time.Hour), cutoff.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestTrim(t *testing.T) {
	dir := t.TempDir()
	before := cutoff.Add(-time.Second)
	after := cutoff.Add(time.Second)

	deleted := []string{
		entry(t, dir, "ab/old-a", false, before),
		entry(t, dir, "0f/old-d", true, before),
	}
	kept := []string{
		entry(t, dir, "ab/at-a", false, cutoff),
		entry(t, dir, "ab/new-a", false, after),
		entry(t, dir, "0f/new-d", true, after),
		// Not two hex digits: not the cache's entries.
		entry(t, dir, "fuzz/old", false, before),
		entry(t, dir, "AB/old", false, before),
		entry(t, dir, "abc/old", false, before),
		entry(t, dir, "trim.txt", false, before),
	}

	if err := trim(dir, cutoff); err != nil {
		t.Fatal(err)
	}
	for _, path := range deleted {
		if exists(path) {
			t.Errorf("%s was kept, want deleted", path)
		}
	}
	for _, path := range kept {
		if !exists(path) {
			t.Errorf("%s was deleted, want kept", path)
		}
	}
}

func TestTrimMissingDir(t *testing.T) {
	if err := trim(filepath.Join(t.TempDir(), "missing"), cutoff); err != nil {
		t.Errorf("trim of a missing dir: %v", err)
	}
}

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

// Deletes from each Go build cache named the entries this job did not use, so
// a cache saved after restoring the last one does not grow with every save:
//
//	go run scripts/trim-go-cache.go <restored-at> <dir>...
//
// restored-at is when the job restored the caches, in Unix seconds. The go
// command, and staticcheck's copy of its cache, set an entry's modification
// time when it is used, but only when that time is an hour old or more. So an
// entry used since restored-at was last modified after restored-at less an
// hour, and an entry modified before then was not used. It keeps some unused
// entries, the ones saved within the hour before the restore, and never
// deletes a used one.
//
// An entry is a file or a directory, an executable, two levels down, in a
// directory named by two hex digits. It is Go rather than shell so it runs on
// the Windows runners too.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: go run scripts/trim-go-cache.go <restored-at> <dir>...")
		os.Exit(2)
	}
	restoredAt, err := strconv.ParseInt(os.Args[1], 10, 64)
	if err != nil {
		fmt.Fprintf(os.Stderr, "restored-at: %v\n", err)
		os.Exit(2)
	}
	cutoff := time.Unix(restoredAt, 0).Add(-time.Hour)
	for _, dir := range os.Args[2:] {
		if err := trim(dir, cutoff); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

// trim deletes the entries of the cache in dir last modified before cutoff.
func trim(dir string, cutoff time.Time) error {
	subdirs, err := filepath.Glob(filepath.Join(dir, "[0-9a-f][0-9a-f]"))
	if err != nil {
		return err
	}
	var kept, deleted int
	var freed int64
	for _, subdir := range subdirs {
		entries, err := os.ReadDir(subdir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.ModTime().Before(cutoff) {
				kept++
				continue
			}
			if err := os.RemoveAll(filepath.Join(subdir, entry.Name())); err != nil {
				return err
			}
			deleted++
			freed += info.Size()
		}
	}
	fmt.Printf("%s: deleted %d unused entries (%d MB), kept %d\n", dir, deleted, freed>>20, kept)
	return nil
}

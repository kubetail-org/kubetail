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

//go:build !windows

package updatecheck

import (
	"cmp"
	"os"
	"path/filepath"
	"syscall"
)

// pathRules are the package managers known by where they install the
// program, each at its documented default unless its variable moves it.
func pathRules(getenv func(string) string, resolve func(string) (string, error)) []pathRule {
	home := getenv("HOME")
	return []pathRule{
		{"homebrew", inDirectories("Cellar")},
		{"nix", under("/nix/store", resolve)},
		{"snap", under("/snap", resolve)},
		{"krew", under(cmp.Or(getenv("KREW_ROOT"), filepath.Join(home, ".krew")), resolve)},
		{"asdf", under(cmp.Or(getenv("ASDF_DATA_DIR"), filepath.Join(home, ".asdf")), resolve)},
	}
}

// resolvePath returns path with its symlinks resolved.
func resolvePath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

func sameName(a, b string) bool {
	return a == b
}

// openMarker opens the marker without following a symlink, without waiting
// on a FIFO's writer, and without taking a terminal as the controlling one.
func openMarker(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_NOCTTY, 0)
}

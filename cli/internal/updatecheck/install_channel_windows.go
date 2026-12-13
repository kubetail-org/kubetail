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

package updatecheck

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
)

// pathRules are the package managers known by where they install the
// program, each at its documented default unless its variable moves it.
func pathRules(getenv func(string) string, resolve func(string) (string, error)) []pathRule {
	home := getenv("USERPROFILE")
	programData := getenv("ProgramData")
	return []pathRule{
		{"krew", under(cmp.Or(getenv("KREW_ROOT"), filepath.Join(home, ".krew")), resolve)},
		{"winget", inDirectories("WinGet", "Packages")},
		{"chocolatey", under(cmp.Or(getenv("ChocolateyInstall"), `C:\ProgramData\chocolatey`), resolve)},
		{"scoop", under(cmp.Or(getenv("SCOOP"), filepath.Join(home, "scoop")), resolve)},
		{"scoop", under(cmp.Or(getenv("SCOOP_GLOBAL"), filepath.Join(programData, "scoop")), resolve)},
	}
}

// sameName compares names as Windows does, ignoring case.
func sameName(a, b string) bool {
	return strings.EqualFold(a, b)
}

// openMarker opens the marker. Windows keeps named pipes out of the
// filesystem, and only a privileged user can create a symlink.
func openMarker(path string) (*os.File, error) {
	return os.Open(path)
}

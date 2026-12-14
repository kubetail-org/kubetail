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

package devprofile

import (
	"errors"
	"slices"
	"strings"
)

// CheckTauriFlags refuses what in args, `tauri dev`'s arguments, would undo
// the dev profile. --release builds a release, which opens an installed
// release's folders and keyring entries. --config would be merged after the
// overlay and could take back its identifier or dev server; the overlay
// cannot go last, since a runner argument takes every flag after it. Grouped
// short options are refused whole: one may carry -c, and a value glued to a
// short option cannot be told from more options.
func CheckTauriFlags(args []string) error {
	flags := args
	if i := slices.Index(args, "--"); i >= 0 {
		flags = args[:i]
	}
	for _, arg := range flags {
		switch {
		case arg == "--release":
			return errors.New("--release builds a release, which ignores the dev profile")
		case arg == "--config", strings.HasPrefix(arg, "--config="), strings.HasPrefix(arg, "-c"):
			return errors.New("--config would override the dev profile's overlay; edit src-tauri/tauri.conf.json instead")
		case len(arg) > 2 && arg[0] == '-' && arg[1] != '-':
			return errors.New(arg + ": pass each short option on its own")
		}
	}
	return nil
}

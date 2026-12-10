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

// Package shellfiles names the files and folders each shell reads as it
// starts.
package shellfiles

// list is files and folders that shells read as they start. A path starting
// with ~/ is under the user's home. A shell reads a path only as what its
// list names it: a file as a regular file, never as a folder.
type list struct {
	Shells  []string // the shells' base names; none is every shell
	Files   []string
	Folders []string
}

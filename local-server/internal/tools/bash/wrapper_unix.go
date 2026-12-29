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

package bash

import (
	"fmt"
	"io/fs"
)

// umaskLine sets umask in a shell. Local-Server's own is owner-only, and a child
// inherits it; set in the shell alone, what Kubetail makes for a run stays
// owner-only.
func umaskLine(umask fs.FileMode) string { return fmt.Sprintf("umask %04o\n", umask) }

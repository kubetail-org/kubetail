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

package foldercheck

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTmpIsAFixedMountOnLinux(t *testing.T) {
	f := newGrantFixture(t)
	for _, p := range []string{"/tmp", "/tmp/x", "/proc", "/proc/1/root", "/dev", "/dev/pts"} {
		for _, access := range []Access{Read, Write} {
			assert.Equal(t, "fixed", ruleOf(t, Check(p, access, f.boundaries, nil)), p)
		}
	}
	assert.EqualError(t, Check("/proc/1/root", Read, f.boundaries, nil),
		"Every sandboxed command has its own /proc; it cannot be granted.")
}

// The folder the homes sit in is granted read-only like any other folder:
// no rule refuses it for the homes it holds.
func TestTheHomesFolderCanBeGrantedReadOnly(t *testing.T) {
	f := newGrantFixture(t)
	assert.NoError(t, Check("/home", Read, f.boundaries, nil))
}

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

//go:build darwin && cgo

package outsidetest

/*
#include <errno.h>
#include <sys/types.h>

// Private API with no header, exported by libSystem since macOS 10.14.
extern pid_t responsibility_get_pid_responsible_for_pid(pid_t pid)
	__attribute__((weak_import));

static pid_t responsible_for(pid_t pid) {
	if (responsibility_get_pid_responsible_for_pid == NULL) {
		errno = ENOSYS;
		return -1;
	}
	return responsibility_get_pid_responsible_for_pid(pid);
}
*/
import "C"

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// ResponsibleFor is the process macOS charges pid to for privacy permissions
// (TCC): pid itself for a process started disclaimed, else the one its
// starter is charged to.
func ResponsibleFor(t *testing.T, pid int) int {
	t.Helper()
	r, err := C.responsible_for(C.pid_t(pid))
	require.Greater(t, int(r), 0, "the process responsible for %d: %v", pid, err)
	return int(r)
}

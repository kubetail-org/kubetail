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

//go:build darwin && !cgo

package outside

import (
	"errors"
	"syscall"
)

// errNoCgo refuses a start outside the sandbox: disclaiming a process needs
// cgo, which every shipped macOS build has, and a process started otherwise
// would hold Kubetail's privacy permissions.
var errNoCgo = errors.New("a macOS build without cgo cannot start a process apart from Kubetail's privacy permissions")

// forkExecOutside refuses, as execDisclaimed does.
func forkExecOutside(string, []string, *syscall.ProcAttr) (int, error) { // coverage:ignore every macOS test run has cgo
	return 0, errNoCgo
}

// startDisclaimed refuses, as execDisclaimed does.
func startDisclaimed(string, []string) (int, error) { // coverage:ignore every macOS test run has cgo
	return 0, errNoCgo
}

// execDisclaimed refuses: see errNoCgo.
func execDisclaimed(string, []string, []string) error { // coverage:ignore every macOS test run has cgo
	return errNoCgo
}

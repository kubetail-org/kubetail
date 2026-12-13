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

// Package devprofile names a worktree's dev profile, for
// scripts/run-tauri-dev.go, which runs a dev build under it, and
// scripts/clean-dev-data.go, which deletes it.
package devprofile

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"path/filepath"
	"strconv"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/layout"
)

// Root is the worktree the scripts run in, three folders above the sidecar
// module that `go -C sidecar run` makes the working directory. Its links are
// resolved, so each spelling of one worktree names one profile.
func Root() (string, error) {
	dir, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

// ID is the dev ID of the worktree at root: the first hex digits of its
// path's SHA-256. A sandbox that mounts a worktree at the host's path takes
// the host's ID, and so its profile.
func ID(root string) string {
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:])[:layout.DevIDLen]
}

// Port is the dev server port of a worktree's dev build, picked by its ID
// from basePort's range, so the webview's origin, and with it its
// localStorage, stays the same from one launch to the next. Two IDs can share
// one.
func Port(id string) int {
	n, _ := strconv.ParseUint(id, 16, 64) // a dev ID is hex
	return basePort + int(n%portRange)
}

// basePort and portRange keep Port below every OS's ephemeral range.
const (
	basePort  = 20000
	portRange = 10000
)

// Answers reports whether something accepts connections at localhost:port
// now. Tauri opens whatever answers at the dev server's address once it does,
// so a port that already answers would load another program's page, such as
// another worktree's dev server, under this profile.
func Answers(port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("localhost", strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

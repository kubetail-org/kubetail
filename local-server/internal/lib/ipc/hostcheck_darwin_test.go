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

//go:build darwin && cgo && !debug

package ipc

import (
	"net"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// connectToSelf answers the server side of a Unix socket this process dialed,
// so its peer is this process.
func connectToSelf(t *testing.T) net.Conn {
	t.Helper()
	path := testEndpoint(t)
	ln, err := Listen(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	accepted := acceptOne(ln)
	client, err := dialEndpoint(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	conn := testutil.Recv(t, accepted, "the connection")
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// connectFromNC answers the server side of a Unix socket /usr/bin/nc
// dialed, so its peer is a program Apple signed and this test binary is not.
func connectFromNC(t *testing.T) net.Conn {
	t.Helper()
	path := testEndpoint(t)
	ln, err := Listen(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	accepted := acceptOne(ln)

	nc := exec.Command("/usr/bin/nc", "-U", path)
	stdin, err := nc.StdinPipe() // held open, so nc stays connected
	require.NoError(t, err)
	require.NoError(t, nc.Start())
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = nc.Process.Kill()
		_ = nc.Wait()
	})
	conn := testutil.Recv(t, accepted, "nc's connection")
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// checkPeer names the peer by its audit token and checks the peer's code,
// not the Local Server's own: nc meets "anchor apple", which this test binary,
// signed ad hoc or not at all, does not.
func TestCheckPeerChecksThePeersCodeAgainstTheRequirement(t *testing.T) {
	conn := connectFromNC(t)
	require.NoError(t, checkPeer(conn, "anchor apple"))
	assert.ErrorContains(t, checkPeer(conn, "never"), "the peer is not the Kubetail app")

	self := connectToSelf(t)
	assert.Error(t, checkPeer(self, "anchor apple"))
}

// A requirement Security.framework cannot parse refuses the peer.
func TestCheckPeerRefusesOnAnInvalidRequirement(t *testing.T) {
	conn := connectToSelf(t)
	assert.ErrorContains(t, checkPeer(conn, "not a requirement (("), "checking the peer's signature: OSStatus")
}

// A connection with no socket under it is refused.
func TestCheckPeerRefusesAConnectionWithNoSocket(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	assert.ErrorContains(t, checkPeer(a, "always"), "no socket under")
}

// The Local Server reads its own signature, and Security.framework and the kernel
// agree on it: a test binary, which the linker signs ad hoc, or which is
// unsigned, keeps the pid check alone.
func TestATestBinaryKeepsThePIDCheckAlone(t *testing.T) {
	sig, err := ownSignature()
	require.NoError(t, err)
	t.Logf("own signature: %+v", sig)
	assert.Nil(t, hostVerifier())
}

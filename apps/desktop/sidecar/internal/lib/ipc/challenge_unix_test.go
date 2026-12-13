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

package ipc

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// The attack the challenge stops: a process connects and queues requests,
// then execs the host, whose pid passes every check at accept. The queued
// bytes come first and are not the challenge, so the connection closes and
// serves none of them. Unix alone: a Windows named pipe holds a write until
// the server reads, so the bytes cannot be queued first.
func TestAChallengedConnectionRefusesBytesQueuedBeforeTheChallenge(t *testing.T) {
	verified := make(chan struct{})
	ln, path := listenAuth(t, Policy{HostPID: os.Getpid(), Verified: verified})
	accepted := acceptOne(ln)
	client, err := dialEndpoint(path)
	require.NoError(t, err)
	defer client.Close()

	// Written in full before the server reads, as the queued requests are.
	queued := bytes.Repeat([]byte("POST /graphql HTTP/1.1\r\n"), 4)
	_, err = client.Write(queued)
	require.NoError(t, err)
	drained := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, client)
		close(drained)
	}()

	server := testutil.Recv(t, accepted, "accepted")
	defer server.Close()
	n, err := server.Read(make([]byte, len(queued)))
	assert.ErrorIs(t, err, errChallengeFailed)
	assert.Zero(t, n)
	testutil.Wait(t, drained, "the connection closed")
	assertNotPassed(t, verified)
}

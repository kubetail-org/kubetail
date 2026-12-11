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

package ipc

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// challenged wraps the server end of a pipe, and reports when its peer passes.
func challenged(t *testing.T) (*challengedConn, net.Conn, <-chan struct{}) {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	passed := make(chan struct{})
	conn := &challengedConn{Conn: server, passed: func() { close(passed) }, writeTimeout: testutil.Timeout}
	return conn, client, passed
}

// assertNotPassed checks that the peer never passed, after the connection
// was refused.
func assertNotPassed(t *testing.T, passed <-chan struct{}) {
	t.Helper()
	select {
	case <-passed:
		t.Fatal("a peer that did not echo the challenge passed")
	default:
	}
}

// A peer that echoes the challenge is served what it sends next, and passes.
func TestAChallengedConnectionServesAPeerThatEchoesTheChallenge(t *testing.T) {
	conn, client, passed := challenged(t)
	go func() {
		if AnswerChallenge(client) == nil {
			_, _ = client.Write([]byte("request"))
		}
	}()

	buf := make([]byte, 16)
	n, err := conn.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "request", string(buf[:n]))
	testutil.Wait(t, passed, "the peer passed")
}

// A wrong echo closes the connection, and nothing is read or written on it.
func TestAChallengedConnectionRefusesAWrongEcho(t *testing.T) {
	conn, client, passed := challenged(t)
	go func() {
		challenge := make([]byte, challengeLen)
		if _, err := io.ReadFull(client, challenge); err == nil {
			challenge[0] ^= 1
			_, _ = client.Write(challenge)
		}
	}()

	n, err := conn.Read(make([]byte, 1))
	assert.ErrorIs(t, err, errChallengeFailed)
	assert.Zero(t, n)
	_, err = conn.Write([]byte("x"))
	assert.ErrorIs(t, err, errChallengeFailed, "a refused connection writes nothing")
	_, err = client.Write([]byte("x"))
	assert.ErrorIs(t, err, io.ErrClosedPipe, "the connection is closed")
	assertNotPassed(t, passed)
}

// A peer that never reads the challenge is refused once the write's deadline
// passes, rather than holding the connection's goroutine.
func TestAChallengedConnectionRefusesAPeerThatNeverReads(t *testing.T) {
	conn, _, passed := challenged(t)
	conn.writeTimeout = time.Millisecond
	_, err := conn.Read(make([]byte, 1))
	assert.ErrorIs(t, err, errChallengeFailed)
	assertNotPassed(t, passed)
}

// A peer gone before the challenge, or before its echo, is refused.
func TestAChallengedConnectionRefusesAPeerThatDoesNotAnswer(t *testing.T) {
	t.Run("gone before the challenge", func(t *testing.T) {
		conn, client, passed := challenged(t)
		require.NoError(t, client.Close())
		_, err := conn.Write([]byte("x"))
		assert.ErrorIs(t, err, errChallengeFailed)
		assertNotPassed(t, passed)
	})
	t.Run("gone before the echo", func(t *testing.T) {
		conn, client, passed := challenged(t)
		go func() {
			_, _ = io.ReadFull(client, make([]byte, challengeLen))
			_ = client.Close()
		}()
		_, err := conn.Read(make([]byte, 1))
		assert.ErrorIs(t, err, errChallengeFailed)
		assertNotPassed(t, passed)
	})
}

// On a pinned connection the echo is read through the pin: a child handed
// the socket cannot answer the challenge for the host.
func TestTheEchoMustComeFromThePinnedPid(t *testing.T) {
	verified := make(chan struct{})
	ln, path := listenAuth(t, Policy{HostPID: os.Getpid(), Verified: verified})
	auth := ln.(*authListener)
	auth.verifyHost = func(net.Conn) error { return nil }
	// The pid passes at accept, then another process is the socket's last user.
	calls := 0
	auth.peerOf = func(net.Conn) (peer, error) {
		calls++
		if calls == 1 {
			return peer{pid: os.Getpid(), uid: os.Getuid()}, nil
		}
		return peer{pid: os.Getpid() + 1, uid: os.Getuid()}, nil
	}

	accepted := acceptOne(ln)
	client, err := dialEndpoint(path)
	require.NoError(t, err)
	defer client.Close()
	go func() { _ = AnswerChallenge(client) }()

	server := testutil.Recv(t, accepted, "accepted")
	defer server.Close()
	_, err = server.Read(make([]byte, 1))
	assert.ErrorIs(t, err, errChallengeFailed)
	assertNotPassed(t, verified)
}

// AnswerChallenge reports a sidecar that closed before its challenge, and a
// connection it cannot echo on.
func TestAnswerChallengeReportsAFailedExchange(t *testing.T) {
	server, client := net.Pipe()
	require.NoError(t, server.Close())
	assert.ErrorContains(t, AnswerChallenge(client), "reading the challenge")

	err := AnswerChallenge(readOnly{bytes.NewReader(make([]byte, challengeLen))})
	assert.ErrorContains(t, err, "echoing the challenge")
}

// readOnly is a connection whose writes fail.
type readOnly struct{ io.Reader }

func (readOnly) Write([]byte) (int, error) { return 0, errors.New("read only") }

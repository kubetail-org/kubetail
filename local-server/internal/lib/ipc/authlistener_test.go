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
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// listenAuth binds a real endpoint (UDS or named pipe) behind the policy, and
// returns the wrapped listener with the address a client dials.
func listenAuth(t *testing.T, p Policy) (net.Listener, string) {
	t.Helper()
	path := testEndpoint(t)
	base, err := Listen(path)
	require.NoError(t, err)
	ln := Authenticated(base, p)
	t.Cleanup(func() { _ = ln.Close() })
	return ln, path
}

// The point of the whole package: a process that is not the host gets its
// connection closed before it can speak a byte of GraphQL or gRPC.
func TestAuthenticated_RejectsForeignPeer(t *testing.T) {
	ln, path := listenAuth(t, Policy{HostPID: os.Getpid() + 1})

	// A served peer would get the byte back; a rejected one gets a closed
	// connection. Either way the Read below returns, so nothing waits on a clock.
	accepted := acceptOne(ln)
	client, err := dialEndpoint(path)
	require.NoError(t, err)
	defer client.Close()
	go func() {
		if conn, ok := <-accepted; ok {
			_, _ = conn.Write([]byte{42})
		}
	}()

	_, err = client.Read(make([]byte, 1))
	assert.Error(t, err, "rejected peer must not be served")
}

// A rejection is not a listener error: returning it from Accept would let any
// unauthorized process kill the Local Server's serving loop.
func TestAuthenticated_KeepsAcceptingAfterRejection(t *testing.T) {
	ln, path := listenAuth(t, Policy{HostPID: os.Getpid()})

	// Reject the first peer only, so the second exercises the recovery path.
	first := true
	ln.(*authListener).peerOf = func(net.Conn) (peer, error) {
		if first {
			first = false
			return peer{pid: os.Getpid() + 1, uid: os.Getuid()}, nil
		}
		return peer{pid: os.Getpid(), uid: os.Getuid()}, nil
	}

	// One Accept call spans both connections: it rejects the first and returns
	// the second.
	accepted := acceptOne(ln)

	rejected, err := dialEndpoint(path)
	require.NoError(t, err)
	defer rejected.Close()

	assertRoundTrip(t, accepted, path)

	_, err = rejected.Read(make([]byte, 1))
	assert.Error(t, err, "first peer should have been rejected")
}

func TestAuthenticated_AcceptsHostPeer(t *testing.T) {
	ln, path := listenAuth(t, Policy{HostPID: os.Getpid()})
	assertRoundTrip(t, acceptOne(ln), path)
}

// A standalone Local Server run has no host pid to pin, and falls back to the uid.
func TestAuthenticated_WithoutHostPIDAcceptsSameUID(t *testing.T) {
	ln, path := listenAuth(t, Policy{})
	assertRoundTrip(t, acceptOne(ln), path)
}

// A closed listener still reports its error, so Serve can exit.
func TestAuthenticated_PropagatesListenerClose(t *testing.T) {
	ln, _ := listenAuth(t, Policy{})
	require.NoError(t, ln.Close())

	_, err := ln.Accept()
	require.Error(t, err)
	assert.True(t, errors.Is(err, net.ErrClosed), "got %v", err)
}

// assertRoundTrip dials the endpoint and checks a byte survives the trip, i.e.
// the connection was accepted and handed to the server.
func assertRoundTrip(t *testing.T, accepted <-chan net.Conn, path string) {
	t.Helper()
	client, err := dialEndpoint(path)
	require.NoError(t, err)
	defer client.Close()
	// Failsafe: a read that never lands means the wrong connection was served,
	// which would otherwise hang instead of failing.
	require.NoError(t, client.SetReadDeadline(time.Now().Add(testutil.Timeout)))

	server, ok := <-accepted
	require.True(t, ok, "connection should have been accepted")
	defer server.Close()

	// Written from its own goroutine: a Windows named pipe holds the write until someone
	// reads, and the reader is this goroutine. The server's first write runs the
	// challenge.
	written := make(chan error, 1)
	go func() {
		_, err := server.Write([]byte{42})
		written <- err
	}()

	require.NoError(t, AnswerChallenge(client))
	buf := make([]byte, 1)
	_, err = client.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, byte(42), buf[0])
	require.NoError(t, <-written)
}

// A peer is refused on anything it cannot prove: credentials the kernel would not
// give, or another account, whatever its pid.
func TestRejectNamesWhyAPeerIsRefused(t *testing.T) {
	refuse := func(p peer, err error) string {
		l := &authListener{peerOf: func(net.Conn) (peer, error) { return p, err }}
		_, reason := l.reject(nil)
		return reason
	}

	assert.Equal(t, "peer credentials unavailable: no creds", refuse(peer{}, errors.New("no creds")))
	assert.Equal(t, "uid mismatch", refuse(peer{pid: os.Getpid(), uid: os.Getuid() + 1}, nil))
	assert.Empty(t, refuse(peer{pid: os.Getpid(), uid: os.Getuid()}, nil))
}

// A peer that passes the uid and pid checks but fails the signature check is
// refused and verifies no host, so a signed Local Server started by hand with
// --host-pid naming its caller serves nothing and reads no keyring. The next
// peer passes, is served and verifies the host.
func TestAuthenticated_RejectsAPeerThatFailsTheSignatureCheck(t *testing.T) {
	verified := make(chan struct{})
	ln, path := listenAuth(t, Policy{HostPID: os.Getpid(), Verified: verified})
	first := true
	ln.(*authListener).verifyHost = func(net.Conn) error {
		if first {
			first = false
			return errors.New("not the host")
		}
		return nil
	}

	accepted := acceptOne(ln)
	rejected, err := dialEndpoint(path)
	require.NoError(t, err)
	defer rejected.Close()

	assertClosed(t, rejected)
	select {
	case <-verified:
		t.Fatal("a refused peer verified the host")
	default:
	}

	assertRoundTrip(t, accepted, path)
	testutil.Wait(t, verified, "the host verified")
	assertRoundTrip(t, acceptOne(ln), path)
}

// The signature check's error names the refusal.
func TestRejectNamesAFailedSignature(t *testing.T) {
	l := &authListener{
		peerOf:     func(net.Conn) (peer, error) { return peer{pid: os.Getpid(), uid: os.Getuid()}, nil },
		verifyHost: func(net.Conn) error { return errors.New("not the host") },
	}
	_, reason := l.reject(nil)
	assert.Equal(t, "host signature: not the host", reason)
}

// A connection whose signature was checked serves the peer that passed, and
// only while the peer's socket is used by that pid: once another process
// writes to it, as a child handed the socket by a process that then exec'd
// the host would, the read returns none of the data and closes the
// connection.
func TestAPinnedConnectionRefusesDataAnotherProcessSent(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	pid := 42
	conn := &pinnedConn{Conn: server, pid: 42, peerOf: func(net.Conn) (peer, error) { return peer{pid: pid}, nil }}

	go func() { _, _ = client.Write([]byte("host")) }()
	buf := make([]byte, 8)
	n, err := conn.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "host", string(buf[:n]))

	pid = 43
	go func() { _, _ = client.Write([]byte("child")) }()
	n, err = conn.Read(buf)
	assert.ErrorIs(t, err, errPeerChanged)
	assert.Zero(t, n)
	_, err = client.Write([]byte("x"))
	assert.ErrorIs(t, err, io.ErrClosedPipe, "the connection is closed")
}

// A pinned connection whose peer can no longer be read is closed too.
func TestAPinnedConnectionRefusesDataFromAnUnknownPeer(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	conn := &pinnedConn{Conn: server, pid: 42, peerOf: func(net.Conn) (peer, error) { return peer{}, errors.New("gone") }}
	go func() { _, _ = client.Write([]byte("x")) }()
	n, err := conn.Read(make([]byte, 1))
	assert.ErrorIs(t, err, errPeerChanged)
	assert.Zero(t, n)
}

// A read that returns no data has nothing to attribute, so the pin passes its
// error through without asking for the peer.
func TestAPinnedConnectionPassesAnEmptyReadThrough(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	conn := &pinnedConn{Conn: server, pid: 42, peerOf: func(net.Conn) (peer, error) {
		t.Error("asked for the peer of an empty read")
		return peer{}, nil
	}}
	require.NoError(t, client.Close())
	n, err := conn.Read(make([]byte, 1))
	assert.ErrorIs(t, err, io.EOF)
	assert.Zero(t, n)
}

// Only a connection whose signature was checked is pinned.
func TestOnlyASignatureCheckedConnectionIsPinned(t *testing.T) {
	accept := func(verifyHost func(net.Conn) error) net.Conn {
		ln, path := listenAuth(t, Policy{HostPID: os.Getpid()})
		ln.(*authListener).verifyHost = verifyHost
		accepted := acceptOne(ln)
		client, err := dialEndpoint(path)
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })
		conn := testutil.Recv(t, accepted, "accepted")
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	underChallenge := func(conn net.Conn) net.Conn {
		challenged, ok := conn.(*challengedConn)
		require.True(t, ok, "every accepted connection opens with a challenge")
		return challenged.Conn
	}
	assert.IsType(t, &pinnedConn{}, underChallenge(accept(func(net.Conn) error { return nil })))
	_, pinned := underChallenge(accept(nil)).(*pinnedConn)
	assert.False(t, pinned)
}

// assertClosed checks that the Local Server closed conn: a read that times out
// instead means the peer was accepted and is waiting to be served.
func assertClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(testutil.Timeout)))
	_, err := conn.Read(make([]byte, 1))
	require.Error(t, err, "the peer must not be served")
	var netErr net.Error
	require.False(t, errors.As(err, &netErr) && netErr.Timeout(), "the peer was not closed: %v", err)
}

// halfClosable is a connection that records a half-close.
type halfClosable struct {
	net.Conn
	closedWrite bool
}

func (c *halfClosable) CloseWrite() error {
	c.closedWrite = true
	return nil
}

// http.Server half-closes a connection it ends with a request unread, so the
// host reads the response rather than a reset. Neither wrapper hides that,
// and over a connection that cannot half-close it does nothing.
func TestTheWrappersForwardAHalfClose(t *testing.T) {
	inner := &halfClosable{}
	conn := &challengedConn{Conn: &pinnedConn{Conn: inner}}
	require.NoError(t, conn.CloseWrite())
	assert.True(t, inner.closedWrite)

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	assert.NoError(t, (&challengedConn{Conn: server}).CloseWrite())
}

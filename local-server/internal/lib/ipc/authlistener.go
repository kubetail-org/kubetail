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
	"log/slog"
	"net"
	"os"
	"sync"
)

// peer identifies the process on the other end of an accepted connection.
type peer struct {
	pid int
	uid int
}

// Policy states who may speak to the endpoint. The socket's file mode (or the
// pipe's DACL) already keeps other users out; the pid is what additionally
// keeps *other processes of this user* out, which is the whole point.
type Policy struct {
	// HostPID is the process allowed to connect. Zero disables the pid check —
	// a standalone Local Server run has no host to pin, and falls back to the uid.
	HostPID int
	// Verified, when set, closes when the first peer echoes its challenge:
	// until then no verified host has connected.
	Verified chan struct{}
}

// Authenticated rejects any connection whose peer the policy disallows. A
// rejected peer is closed and accepting continues: an unauthorized process
// must not be able to end the serving loop.
//
// The kernel reports the pid, so a client cannot claim another's. It goes
// stale only if the host dies and its pid is reused, which the Local Server's own
// exit-on-stdin-EOF bounds.
//
// Where the Local Server's own signature carries a Team ID (a signed macOS
// release), the peer must also be the host signed by that team, whatever the
// policy's pid: any process can start the signed Local Server and name itself the
// host. macOS reports the pid, and the audit token the signature check reads,
// of the process that last used the peer's socket, not the one that
// connected: a process can connect, hand the socket to a child and exec the
// host, which then passes the check while the child speaks. So a connection
// whose signature was checked is pinned to its pid, and every read checks the
// pid again: the child's write makes it the last user.
//
// A pid survives exec, so neither check tells data the process wrote before
// its own exec from the host's. Every accepted connection therefore opens
// with a challenge (challengedConn): the first bytes the peer sends must echo
// it, and bytes queued before it was written cannot.
func Authenticated(ln net.Listener, p Policy) net.Listener {
	return &authListener{Listener: ln, policy: p, peerOf: peerOf, verifyHost: hostVerifier()}
}

type authListener struct {
	net.Listener
	policy Policy
	// Seam for tests, which cannot spawn a process with a chosen pid.
	peerOf func(net.Conn) (peer, error)
	// verifyHost checks the peer's code signature; nil checks none. A field,
	// so tests can fail a peer that an unsigned test binary cannot.
	verifyHost   func(net.Conn) error
	verifiedOnce sync.Once
}

func (l *authListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		p, reason := l.reject(conn)
		if reason != "" {
			slog.Warn("rejected IPC peer", "reason", reason)
			_ = conn.Close()
			continue
		}
		// Pinned under the challenge, so the echo is checked against the pid.
		if l.verifyHost != nil {
			conn = &pinnedConn{Conn: conn, pid: p.pid, peerOf: l.peerOf}
		}
		return &challengedConn{Conn: conn, passed: l.markVerified, writeTimeout: challengeWriteTimeout}, nil
	}
}

// markVerified closes the policy's Verified, once.
func (l *authListener) markVerified() {
	if l.policy.Verified != nil {
		l.verifiedOnce.Do(func() { close(l.policy.Verified) })
	}
}

// reject answers the peer and why it is not allowed, or "" if it is.
func (l *authListener) reject(conn net.Conn) (peer, string) {
	p, err := l.peerOf(conn)
	if err != nil {
		return p, "peer credentials unavailable: " + err.Error()
	}
	if p.uid != os.Getuid() {
		return p, "uid mismatch"
	}
	if l.policy.HostPID != 0 && p.pid != l.policy.HostPID {
		return p, "pid mismatch"
	}
	if l.verifyHost != nil {
		if err := l.verifyHost(conn); err != nil {
			return p, "host signature: " + err.Error()
		}
	}
	return p, ""
}

// errPeerChanged is a read refused because another process used the peer's
// socket.
var errPeerChanged = errors.New("ipc: another process used the peer's socket")

// pinnedConn is a connection whose peer passed the signature check as pid.
// Each read that returns data checks the peer's pid again, and closes the
// connection, returning none of the data, when another process sent it.
type pinnedConn struct {
	net.Conn
	pid    int
	peerOf func(net.Conn) (peer, error)
}

func (c *pinnedConn) CloseWrite() error { return closeWrite(c.Conn) }

// closeWrite half-closes conn where it can. http.Server half-closes a
// connection it ends with a request unread, so the peer reads the response
// rather than a reset: a wrapper must not hide it.
func closeWrite(conn net.Conn) error {
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (c *pinnedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n == 0 {
		return n, err
	}
	if p, perr := c.peerOf(c.Conn); perr != nil || p.pid != c.pid {
		slog.Warn("rejected IPC peer", "reason", "another process used the peer's socket")
		_ = c.Conn.Close()
		return 0, errPeerChanged
	}
	return n, err
}

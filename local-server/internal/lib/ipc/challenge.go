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
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"
)

// challengeLen is the length of the challenge. The host reads as many:
// CHALLENGE_LEN in src-tauri/src/services/server/ipc.rs.
const challengeLen = 32

// challengeWriteTimeout bounds the challenge's write: a named pipe holds a
// write until the peer reads, and the server's read deadline does not reach
// it. ReadHeaderTimeout bounds the echo's read.
const challengeWriteTimeout = 5 * time.Second

// errChallengeFailed is a connection refused because its peer did not echo
// the challenge.
var errChallengeFailed = errors.New("ipc: the peer did not echo the challenge")

// challengedConn serves a connection only once its peer has echoed a random
// challenge, written after the peer passed every check at accept. Bytes the
// peer sent before then cannot hold the challenge, so requests a process
// queues before it execs the host, under a pid that then passes the pid and
// signature checks, close the connection unserved.
//
// The challenge runs on the first Read or Write, on the server's goroutine for
// the connection, so a peer that never answers holds up no other.
type challengedConn struct {
	net.Conn
	// passed runs once the peer has echoed the challenge.
	passed func()
	// writeTimeout bounds the challenge's write; a field, so tests can shorten it.
	writeTimeout time.Duration
	once         sync.Once
	err          error
}

func (c *challengedConn) Read(b []byte) (int, error) {
	if err := c.challengeOnce(); err != nil {
		return 0, err
	}
	return c.Conn.Read(b)
}

func (c *challengedConn) Write(b []byte) (int, error) {
	if err := c.challengeOnce(); err != nil {
		return 0, err
	}
	return c.Conn.Write(b)
}

func (c *challengedConn) CloseWrite() error { return closeWrite(c.Conn) }

// challengeOnce runs the challenge on the first call, and answers how it
// ended.
func (c *challengedConn) challengeOnce() error {
	c.once.Do(c.challenge)
	return c.err
}

func (c *challengedConn) challenge() {
	want := make([]byte, challengeLen)
	_, _ = rand.Read(want) // crypto/rand.Read never fails
	_ = c.Conn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	if _, err := c.Conn.Write(want); err != nil {
		c.refuse("writing the challenge: " + err.Error())
		return
	}
	// Cleared, so a long-lived stream's writes are not cut off.
	_ = c.Conn.SetWriteDeadline(time.Time{})
	got := make([]byte, challengeLen)
	if _, err := io.ReadFull(c.Conn, got); err != nil {
		c.refuse("reading the echo: " + err.Error())
		return
	}
	if subtle.ConstantTimeCompare(want, got) != 1 {
		c.refuse("the first bytes read are not the challenge")
		return
	}
	c.passed()
}

func (c *challengedConn) refuse(reason string) {
	slog.Warn("rejected IPC peer", "reason", reason)
	_ = c.Conn.Close()
	c.err = errChallengeFailed
}

// AnswerChallenge reads the challenge the Local Server writes on a new connection
// and echoes it, as the host does before anything else
// (src-tauri/src/services/server/ipc.rs).
func AnswerChallenge(conn io.ReadWriter) error {
	challenge := make([]byte, challengeLen)
	if _, err := io.ReadFull(conn, challenge); err != nil {
		return fmt.Errorf("reading the challenge: %w", err)
	}
	if _, err := conn.Write(challenge); err != nil {
		return fmt.Errorf("echoing the challenge: %w", err)
	}
	return nil
}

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

package sandbox

import (
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The forwarder's threads, which Linux counts against the run's process
// limit, stay within what the limit holds for them while it relays many
// connections at once.
func TestTheForwarderStaysUnderItsTasks(t *testing.T) {
	t.Parallel()

	cmd, port := relayingCmd(t, echoSocket(t), "cat")
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Wait() })
	// The forwarder holds the listener now. A copy left here would queue
	// connections for a forwarder that died starting, and none would answer.
	require.NoError(t, cmd.ExtraFiles[0].Close())

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(testutil.Timeout)
	echo := func() (net.Conn, error) {
		c, err := net.DialTimeout("tcp", addr, time.Until(deadline))
		if err != nil {
			return nil, err
		}
		if err := c.SetDeadline(deadline); err != nil {
			_ = c.Close()
			return nil, err
		}
		if _, err := c.Write([]byte("x")); err != nil {
			_ = c.Close()
			return nil, err
		}
		if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
			_ = c.Close()
			return nil, err
		}
		return c, nil
	}
	first, err := echo()
	require.NoError(t, err, "the forwarder relays")
	_ = first.Close()

	const relays = 256
	conns := make([]net.Conn, relays)
	var wg sync.WaitGroup
	for i := range conns {
		wg.Go(func() {
			c, err := echo()
			if assert.NoError(t, err) {
				conns[i] = c
			}
		})
	}
	wg.Wait()
	t.Cleanup(func() {
		for _, c := range conns {
			if c != nil {
				_ = c.Close()
			}
		}
	})

	threads := threadsOf(cmd.Process.Pid, strconv.Itoa(os.Getuid()))
	assert.Positive(t, threads)
	assert.LessOrEqual(t, threads, forwarderTasks)
}

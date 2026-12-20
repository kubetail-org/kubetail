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

package systemtimezone

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// Only localtime and timezone signal: a change of another entry of the folder
// does not.
func TestTheWatchSignalsTheZoneFilesAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	changes := watchFor(t, dir)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "hosts"), []byte("127.0.0.1 localhost\n"), 0o600))
	// A negative assertion: inotify delivers within microseconds.
	testutil.NoRecv(t, changes, 50*time.Millisecond, "a change of another entry")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "timezone"), []byte("Europe/Lisbon\n"), 0o600))
	testutil.Recv(t, changes, "the timezone file")
}

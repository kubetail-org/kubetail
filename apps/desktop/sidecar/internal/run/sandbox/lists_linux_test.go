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
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// System reads the system's folders, /etc whole and openSUSE's CA store, with
// /etc's secret files on Never.
func TestLinuxListsReadTheSystemAndHideItsSecrets(t *testing.T) {
	t.Parallel()

	for _, p := range []string{"/usr", "/etc", "/opt", "/nix/store", "/home/linuxbrew/.linuxbrew", "/snap", "/nix/var/nix/profiles", "/run/current-system", "/var/lib/ca-certificates"} {
		assert.Contains(t, platformLists.System, p)
	}
	for _, p := range []string{
		"/etc/ssh", "/etc/sudoers", "/etc/sudoers.d", "/etc/shadow", "/etc/gshadow", "/etc/krb5.conf", "/etc/krb5.keytab",
		"~/.local/share/keyrings", "~/.config/google-chrome", "~/.config/chromium", "~/.mozilla",
	} {
		assert.Contains(t, platformLists.Never, p)
	}
	assert.Equal(t, []string{"/home/linuxbrew/.linuxbrew/var"}, brewVar)
}

func TestLinuxNoWriteHoldsTheUserServices(t *testing.T) {
	t.Parallel()

	got := NoWrite("/home/me")
	for _, p := range []string{
		"/home/me/.config/systemd", "/home/me/.local/share/systemd/user", "/home/me/.config/environment.d", "/home/me/.config/autostart",
	} {
		assert.Contains(t, got, p)
	}
}

// A file with an ACL may be one the user writes by it, which neither its mode
// nor a read-only mount tells.
func TestAFileWithAnACLCountsAsWritable(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "zsh")
	require.NoError(t, os.WriteFile(file, nil, 0o500))
	require.False(t, hasACL(file))
	// The file is the test's own, so it is judged as another user's.
	other := os.Geteuid() + 1
	if os.Geteuid() != 0 { // root writes any file
		require.False(t, writableBy(file, other))
	}

	// user::r--, user:<uid>:r--, group::r--, mask::r--, other::r--
	acl := binary.LittleEndian.AppendUint32(nil, 2)
	for _, entry := range []struct {
		tag, perm uint16
		id        uint32
	}{{1, 4, ^uint32(0)}, {2, 4, uint32(os.Getuid())}, {4, 4, ^uint32(0)}, {0x10, 4, ^uint32(0)}, {0x20, 4, ^uint32(0)}} {
		acl = binary.LittleEndian.AppendUint16(acl, entry.tag)
		acl = binary.LittleEndian.AppendUint16(acl, entry.perm)
		acl = binary.LittleEndian.AppendUint32(acl, entry.id)
	}
	if err := syscall.Setxattr(file, "system.posix_acl_access", acl, 0); err != nil {
		t.Skip("the temp folder's filesystem keeps no ACL:", err)
	}

	assert.True(t, hasACL(file))
	assert.True(t, writableBy(file, other))
}

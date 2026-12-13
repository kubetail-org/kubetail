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

package userenv

import (
	"os/user"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside/outsidetest"
)

// fakeAccount is the system's account read by a fake dscl that answers shell
// for the current user, and for no one else.
func fakeAccount(t *testing.T, shell string) account {
	t.Helper()
	u, err := user.Current()
	require.NoError(t, err)
	return fakeDscl(t, "[ \"$1 $2 $3 $4\" = \"/Search -read /Users/"+u.Username+" UserShell\" ] || exit 56\n"+
		"echo 'UserShell: "+shell+"'\n")
}

// fakeDscl is the system's account read by a fake dscl running body.
func fakeDscl(t *testing.T, body string) account {
	t.Helper()
	a := systemAccount()
	a.lookupCommand = writeScript(t, "dscl", "#!/bin/sh\n"+body)
	return a
}

// dscl answers for a network account as well as a local one, so it is asked.
func TestAccountShellAsksDscl(t *testing.T) {
	shell := writeScript(t, "fish", "#!/bin/sh\nexit 0\n")
	got, f := anyAccountShell(fakeAccount(t, shell))(t.Context())
	require.Nil(t, f)
	require.Equal(t, shell, got)
}

// A dscl that fails, or reads no UserShell, is no record.
func TestRecordShellIsEmptyWithoutARecord(t *testing.T) {
	for name, body := range map[string]string{
		"fails":        "exit 56\n",
		"no UserShell": "echo 'NFSHomeDirectory: /Users/x'\n",
	} {
		require.Empty(t, fakeDscl(t, body).recordShell(t.Context()), name)
	}
}

// dscl holds none of Kubetail's privacy permissions.
func TestAnAccountLookupIsDisclaimed(t *testing.T) {
	outsidetest.RequireDisclaimed(t, "account lookup")
}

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
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The host is pinned by its identifier and the Local Server's own team, under an
// Apple anchor: an ad hoc or another team's signature fails it.
func TestHostRequirementPinsTheIdentifierAndTeam(t *testing.T) {
	assert.Equal(t,
		`anchor apple generic and identifier "com.kubetail.desktop" and certificate leaf[subject.OU] = "ABCDE12345"`,
		hostRequirement("ABCDE12345"))
}

// A signature the Local Server cannot read refuses every peer, rather than
// falling back to the pid check.
func TestTheHostCheckFailsClosedWhenTheOwnSignatureIsUnreadable(t *testing.T) {
	t.Parallel()
	verify := verifierFor(signature{team: "ABCDE12345"}, errors.New("boom"), nil)
	require.NotNil(t, verify)
	assert.ErrorContains(t, verify(nil), "the server's own signature is unreadable: boom")
}

// Without positive evidence that the Local Server is unsigned or ad hoc, a
// signature that names no team refuses every peer.
func TestASignatureWithNoTeamRefusesEveryPeer(t *testing.T) {
	t.Parallel()
	verify := verifierFor(signature{flags: 0x10000}, nil, nil)
	require.NotNil(t, verify)
	assert.ErrorContains(t, verify(nil), "names no team")
}

// Only a Local Server macOS reports unsigned, or whose flags mark it ad hoc,
// checks no signature.
func TestAnUnsignedOrAdHocServerKeepsThePIDCheckAlone(t *testing.T) {
	t.Parallel()
	assert.Nil(t, verifierFor(signature{unsigned: true}, nil, nil), "unsigned")
	assert.Nil(t, verifierFor(signature{flags: codeSignatureAdhoc}, nil, nil), "ad hoc")
}

// A Local Server whose signature names a team checks each peer against the host's
// requirement for that team, whatever else the signature reports.
func TestASignedServerChecksTheHostAgainstItsTeam(t *testing.T) {
	t.Parallel()
	for name, sig := range map[string]signature{
		"signed":   {flags: 0x10000, team: "ABCDE12345"},
		"ad hoc":   {flags: codeSignatureAdhoc, team: "ABCDE12345"},
		"unsigned": {unsigned: true, team: "ABCDE12345"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got string
			errNotHost := errors.New("not the host")
			verify := verifierFor(sig, nil, func(_ net.Conn, requirement string) error {
				got = requirement
				return errNotHost
			})
			require.NotNil(t, verify)
			assert.ErrorIs(t, verify(nil), errNotHost)
			assert.Equal(t, hostRequirement("ABCDE12345"), got)
		})
	}
}

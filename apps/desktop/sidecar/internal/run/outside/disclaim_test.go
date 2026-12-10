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

package outside

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDisclaimArgsNameTheProgramAfterTheDashes(t *testing.T) {
	assert.Equal(t, []string{disclaimSubcommand, "--carried", "KUBETAIL_DISCLAIM_X_", "--", "get-token", "--flag", "--"},
		disclaimArgs("get-token", []string{"--flag", "--"}, "KUBETAIL_DISCLAIM_X_"))
	assert.Equal(t, []string{disclaimSubcommand, "--", "get-token"}, disclaimArgs("get-token", nil, ""))
}

// Each sidecar carries under its own random prefix, the same for every wrap.
func TestTheCarrierPrefixIsRandomAndStable(t *testing.T) {
	p := carrierPrefix()
	assert.Equal(t, p, carrierPrefix())
	assert.Regexp(t, `^KUBETAIL_DISCLAIM_[A-Z2-7]{26}_$`, p)
}

// The subcommand starts nothing it was not plainly given, nor a program it
// cannot find, and takes no prefix that would carry every variable.
func TestTheDisclaimSubcommandRefusesWhatItCannotStart(t *testing.T) {
	for name, args := range map[string][]string{
		"no arguments":    nil,
		"no dashes":       {"sh"},
		"no command":      {"--"},
		"no such program": {"--", "kubetail-no-such-program"},
		"an empty prefix": {"--carried", "", "--", "sh"},
		"a bare prefix":   {"--carried", carrierPrefixStart, "--", "sh"},
		"another prefix":  {"--carried", "PATH", "--", "sh"},
	} {
		assert.Equal(t, initFailed, disclaimMain(args), name)
	}
}

// The program gets the variables carried for it under their own names, in
// place of the subcommand's, as client-go would have set them. A variable
// that looks like a carrier but is not this run's, inherited or named so by a
// kubeconfig, passes as it is; KUBERNETES_EXEC_INFO stays client-go's.
func TestTheDisclaimSubcommandGivesTheProgramItsOwnVariables(t *testing.T) {
	const p = "KUBETAIL_DISCLAIM_RUN_"
	environ := []string{
		"PATH=/sidecar", "A=1", execInfoEnv + "=fresh",
		"KUBETAIL_DISCLAIM_ENV_FOO=host",
		p + "PATH=/plugin",
		p + "DYLD_INSERT_LIBRARIES=x=y",
		p + "KUBETAIL_DISCLAIM_ENV_FOO=outer",
		p + "FOO=inner",
		p + execInfoEnv + "=stale",
		p + execInfoEnv + "=x=stale",
	}
	assert.Equal(t, []string{
		"A=1", execInfoEnv + "=fresh",
		"PATH=/plugin", "DYLD_INSERT_LIBRARIES=x=y", "KUBETAIL_DISCLAIM_ENV_FOO=outer", "FOO=inner",
	}, disclaimEnv(environ, p))
	assert.Equal(t, environ, disclaimEnv(environ, ""))
}

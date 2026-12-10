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
	assert.Equal(t, []string{disclaimSubcommand, "--env", "PATH", "--", "get-token", "--flag", "--"},
		disclaimArgs("get-token", []string{"--flag", "--"}, []string{"PATH"}))
}

// The subcommand starts nothing it was not plainly given, nor a program it
// cannot find, and restores no variable that is not itself.
func TestTheDisclaimSubcommandRefusesWhatItCannotStart(t *testing.T) {
	for name, args := range map[string][]string{
		"no arguments":                     nil,
		"no dashes":                        {"sh"},
		"no command":                       {"--"},
		"no such program":                  {"--", "kubetail-no-such-program"},
		"an empty name":                    {"--env", "", "--", "sh"},
		"a name with =":                    {"--env", "KUBERNETES_EXEC_INFO=x", "--", "sh"},
		"client-go's KUBERNETES_EXEC_INFO": {"--env", execInfoEnv, "--", "sh"},
	} {
		assert.Equal(t, initFailed, disclaimMain(args), name)
	}
}

// The program gets the variables its starter carried for it under their own
// names, in place of the subcommand's, after the subcommand looked it up on
// its own PATH. One under the prefix that it was not given, another
// starter's, inherited, passes as it is and replaces nothing.
func TestTheDisclaimSubcommandGivesTheProgramItsOwnVariables(t *testing.T) {
	environ := []string{
		"PATH=/sidecar", "A=1", execInfoEnv + "=fresh",
		disclaimEnvPrefix + "PATH=/plugin",
		disclaimEnvPrefix + "DYLD_INSERT_LIBRARIES=x=y",
		disclaimEnvPrefix + execInfoEnv + "=stale",
	}
	assert.Equal(t, []string{"A=1", execInfoEnv + "=fresh", disclaimEnvPrefix + execInfoEnv + "=stale", "PATH=/plugin", "DYLD_INSERT_LIBRARIES=x=y"},
		disclaimEnv(environ, []string{"PATH", "DYLD_INSERT_LIBRARIES"}))
	assert.Equal(t, environ, disclaimEnv(environ, nil))
}

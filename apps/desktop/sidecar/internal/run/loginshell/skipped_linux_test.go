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

//go:build linux && (amd64 || arm64)

package loginshell

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sourceIfReadable is a line of ~/.profile that sources file when it can be
// read, quietly, as a profile guarding an optional helper does.
func sourceIfReadable(file string) string {
	return "[ -r '" + file + "' ] && . '" + file + "' 2>/dev/null\n"
}

// A profile that quietly skips an ungranted script and sets PATH elsewhere
// answers its new PATH and the script's folder together; once the folder is
// granted, a refresh reads the script and offers nothing.
func TestASkippedStartupScriptIsReportedBesideTheNewPath(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	setup := f.write(t, "home/work/shell/setup.sh", "PATH=\"$PATH:/from-setup\"\n")
	f.profile(t, sourceIfReadable(setup)+"PATH=\"$PATH:/after\"\n")

	path, folders := f.resolveObserved(t, sb)

	assert.Contains(t, path, "/after")
	assert.NotContains(t, path, "/from-setup")
	assert.Equal(t, []string{filepath.Dir(setup)}, folders)

	path, folders = f.resolveObserved(t, sb, filepath.Dir(setup))

	assert.Contains(t, path, "/from-setup")
	assert.Empty(t, folders)
}

// A profile that touches only what a grant should not fix (Docker's init
// script, the kubeconfig, a history file, a Kubetail path, a PATH search
// candidate, an absent optional file and a Zsh dump cache) offers no folder.
// Add an ungranted startup script and only its folder is offered.
func TestRoutineDenialsOfferNoFolder(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	f.write(t, "home/work/bin/mytool", "#!/bin/sh\n")
	routine := sourceIfReadable(f.write(t, "home/.docker/init-bash.sh", "PATH=\"$PATH:/docker\"\n")) +
		sourceIfReadable(f.write(t, "home/.kube/config", "")) +
		sourceIfReadable(f.write(t, "home/.bash_history", "")) +
		sourceIfReadable(f.write(t, "data/app.db", "")) +
		"PATH=\"" + filepath.Join(f.home, "work", "bin") + ":$PATH\"\n" +
		"mytool 2>/dev/null\n" +
		sourceIfReadable(filepath.Join(f.home, ".optional")) +
		sourceIfReadable(f.write(t, "home/.zcompdump-host-5.9", "")) +
		"PATH=\"$PATH:/after\"\n"
	f.profile(t, routine)

	path, folders := f.resolveObserved(t, sb)

	assert.Contains(t, path, "/after")
	assert.Empty(t, folders)

	setup := f.write(t, "home/work/shell/setup.sh", "")
	f.profile(t, routine+sourceIfReadable(setup))

	_, folders = f.resolveObserved(t, sb)

	assert.Equal(t, []string{filepath.Dir(setup)}, folders)
}

// A lookup is reported from a process the shell started, relative to the
// working folder, and relative to a folder's descriptor.
func TestLookupsAreReportedFromChildrenAndRelativePaths(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	self, err := os.Executable()
	require.NoError(t, err)
	child := f.write(t, "home/work/child/setup.sh", "")
	relative := f.write(t, "home/work/relative/setup.sh", "")
	handle := f.write(t, "home/work/handle/setup.sh", "")
	f.profile(t, "/bin/sh -c '[ -r \"$1\" ]' sh '"+child+"'\n"+
		"cd '"+f.home+"' && [ -r work/relative/setup.sh ]\n"+
		"'"+self+"' "+openatCommand+" '"+f.home+"' work/handle/setup.sh\n")

	_, folders := f.resolveObserved(t, sb)

	assert.Equal(t, []string{filepath.Dir(child), filepath.Dir(relative), filepath.Dir(handle)}, folders)
}

// The observer's cost, against the same run unobserved, for a profile that
// checks fifty files and starts a few programs. Run with -v to read it; it
// must stay well inside the shell's timeout.
func TestTheObserverCostsLittleOfTheShellTimeout(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	f.profile(t, "for i in $(seq 1 50); do [ -r \"$HOME/work/f$i\" ] && . \"$HOME/work/f$i\"; done\n"+
		"for i in 1 2 3 4 5; do /bin/ls / >/dev/null; done\n")
	const runs = 5
	measure := func(observe bool) (time.Duration, int) {
		var total time.Duration
		calls := 0
		for range runs {
			var o *observer
			if observe {
				o = &observer{}
			}
			began := time.Now()
			resolvedPath(t, f.observed(t, sb, o))
			total += time.Since(began)
			if o != nil {
				calls += o.calls
			}
		}
		return total / runs, calls / runs
	}
	measure(false)

	plain, _ := measure(false)
	observed, calls := measure(true)

	t.Logf("mean of %d runs: unobserved %v, observed %v, %d lookups answered per run", runs, plain, observed, calls)
	assert.Less(t, observed, DefaultTimeout/4)
}

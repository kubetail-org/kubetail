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

//go:build !windows

package foldercheck

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellstartup"
)

// grantFixture is a home in miniature: a never-readable .ssh, a toolchain
// folder, a closed Documents, and a startup file, beside a system folder
// every run reads.
type grantFixture struct {
	base, home, system string
	boundaries         Boundaries
}

func newGrantFixture(t *testing.T) *grantFixture {
	t.Helper()
	base := testutil.GrantableDir(t)
	f := &grantFixture{base: base, home: filepath.Join(base, "home"), system: filepath.Join(base, "usr")}
	for _, d := range []string{"home/.ssh", "home/.local/bin", "home/Documents/project", "home/code/svc", "home/Library/Keychains", "usr/local/bin"} {
		require.NoError(t, os.MkdirAll(filepath.Join(base, d), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(f.home, ".zshrc"), nil, 0o644))
	f.boundaries = Boundaries{
		Never:   []string{f.in(".ssh"), f.in("Library/Keychains")},
		Open:    sandbox.FilePolicy{Read: []string{f.system, f.in(".local/bin")}, Deny: []string{f.in("Documents")}},
		Home:    f.home,
		NoWrite: []string{f.in(".zshrc"), f.in(".config/fish")},
	}
	return f
}

// in is rel under the fixture's home.
func (f *grantFixture) in(rel string) string { return filepath.Join(f.home, rel) }

// ruleOf is the check that refused a grant, "" when none did.
func ruleOf(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	var r Refusal
	require.ErrorAs(t, err, &r)
	assert.NotEmpty(t, r.Reason)
	return string(r.Rule)
}

func TestCheckFolderRefusesEachRule(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, os.Symlink(f.in(".ssh"), f.in("alias")))
	for _, c := range []struct {
		name, path string
		access     Access
		rule       string
	}{
		{"relative", "home/code", Read, "absolute"},
		{"a tilde", "~/code", Read, "absolute"},
		{"not clean", f.home + "/code/../code", Read, "absolute"},
		{"missing", f.in("nowhere"), Read, "exists"},
		{"a file", f.in(".zshrc"), Read, "exists"},
		{"the root", "/", Read, "root"},
		{"a link into .ssh", f.in("alias"), Read, "link"},
		{"never readable", f.in(".ssh"), Read, "never"},
		{"inside a never path", f.in("Library/Keychains"), Read, "never"},
		{"a closed folder", f.in("Documents"), Read, "closed"},
		{"a toolchain folder read-write", f.in(".local/bin"), Write, "tool"},
		{"a folder over a toolchain folder read-write", f.in(".local"), Write, "tool"},
		{"under a system read path read-write", filepath.Join(f.system, "local/bin"), Write, "tool"},
		{"over a never path read-write", f.in("Library"), Write, "over-never"},
		{"the home read-write", f.home, Write, "home"},
	} {
		assert.Equal(t, c.rule, ruleOf(t, Check(c.path, c.access, f.boundaries, nil)), c.name)
	}
	for _, c := range []struct {
		name, path string
		access     Access
	}{
		{"the home read-only", f.home, Read},
		{"a folder", f.in("code/svc"), Write},
		{"a toolchain folder read-only", f.in(".local/bin"), Read},
		{"a folder over a never path read-only", f.in("Library"), Read},
		{"inside a closed folder read-write", f.in("Documents/project"), Write},
	} {
		assert.NoError(t, Check(c.path, c.access, f.boundaries, nil), c.name)
	}
}

func TestANeverPathThatIsALinkIsCaughtAtItsTarget(t *testing.T) {
	f := newGrantFixture(t)
	dotfiles := f.in("dotfiles")
	require.NoError(t, os.MkdirAll(filepath.Join(dotfiles, "ssh"), 0o755))
	require.NoError(t, os.RemoveAll(f.in(".ssh")))
	require.NoError(t, os.Symlink(filepath.Join(dotfiles, "ssh"), f.in(".ssh")))

	assert.Equal(t, "never", ruleOf(t, Check(filepath.Join(dotfiles, "ssh"), Read, f.boundaries, nil)))
	assert.Equal(t, "over-never", ruleOf(t, Check(dotfiles, Write, f.boundaries, nil)))
	assert.NoError(t, Check(dotfiles, Read, f.boundaries, nil))
}

func TestAReadWriteGrantOverAClosedFolderIsRefused(t *testing.T) {
	f := newGrantFixture(t)
	// So neither the home's own rule nor its toolchain folder is what answers.
	f.boundaries.Home = f.in("elsewhere")
	f.boundaries.Open.Read = []string{f.system}
	assert.Equal(t, "over-closed", ruleOf(t, Check(f.home, Write, f.boundaries, nil)))
}

func TestALinkIsRefusedWithItsTarget(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, os.Symlink(f.home, f.in("code/home")))
	require.NoError(t, os.Symlink(f.in("code"), f.in("src")))
	for path, target := range map[string]string{
		f.in("code/home"): f.home,
		f.in("src/svc"):   f.in("code/svc"),
	} {
		err := Check(path, Read, f.boundaries, nil)
		var r Refusal
		require.ErrorAs(t, err, &r, path)
		assert.Equal(t, RuleLink, r.Rule)
		assert.Equal(t, target, r.Target)
		assert.Equal(t, path+" is a link to "+target+"; grant "+target+" instead.", r.Reason)
		assert.NoError(t, Check(target, Read, f.boundaries, nil), "the resolved path itself is accepted")
	}
}

func TestAMovedGrantIsRefused(t *testing.T) {
	f := newGrantFixture(t)
	svc := f.in("code/svc")
	require.NoError(t, CheckStored(svc, Read, f.boundaries, nil))

	require.NoError(t, os.RemoveAll(svc))
	require.NoError(t, os.Symlink(f.home, svc))
	err := CheckStored(svc, Read, f.boundaries, nil)
	assert.Equal(t, "moved", ruleOf(t, err))
	assert.Equal(t, "This folder has moved or become a link. Grant it again.", err.Error())
	assert.NoError(t, CheckStored(f.home, Read, f.boundaries, nil), "though the home itself would pass as a read grant")

	code := f.in("code")
	require.NoError(t, os.Rename(code, f.in("code-old")))
	require.NoError(t, os.MkdirAll(f.in("elsewhere/svc"), 0o755))
	require.NoError(t, os.Symlink(f.in("elsewhere"), code))
	assert.Equal(t, "moved", ruleOf(t, CheckStored(svc, Read, f.boundaries, nil)), "a parent replaced by a link")
}

func TestAFixedMountCannotBeGranted(t *testing.T) {
	f := newGrantFixture(t)
	for _, p := range []string{"/proc", "/proc/1/root", "/dev", "/dev/pts"} {
		for _, access := range []Access{Read, Write} {
			err := Check(p, access, f.boundaries, nil)
			require.Error(t, err, p)
			if sandbox.FixedMount(p) {
				assert.Equal(t, "fixed", ruleOf(t, err), p)
			}
		}
	}
}

// A PATH entry is the folder the shell searches. The kernel follows a link
// before a .., so the entry names the parent of the link's target: a write
// grant there is refused, and one on the folder beside the link is not.
func TestAPathEntryThroughALinkAndDotDotIsTheFolderSearched(t *testing.T) {
	f := newGrantFixture(t)
	for _, d := range []string{"opt/tool/v2", "opt/tool/bin", "work/bin"} {
		require.NoError(t, os.MkdirAll(f.in(d), 0o755))
	}
	require.NoError(t, os.Symlink(f.in("opt/tool/v2"), f.in("work/current")))
	entries := []string{f.in("work/current") + "/../bin"}

	assert.Equal(t, "tool", ruleOf(t, Check(f.in("opt/tool/bin"), Write, f.boundaries, entries)))
	assert.NoError(t, Check(f.in("work/bin"), Write, f.boundaries, entries))
}

// A boundary or PATH folder that cannot be followed holds nothing, so it shuts no
// other folder.
func TestAPathThatCannotBeFollowedShutsNoOtherFolder(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, os.MkdirAll(f.in("work"), 0o755))
	loop := f.in("loop")
	require.NoError(t, os.Symlink(loop, loop))
	bin := filepath.Join(loop, "bin")
	z := f.boundaries
	z.Never = append(slices.Clone(z.Never), bin)
	z.NoWrite = append(slices.Clone(z.NoWrite), bin)

	assert.NoError(t, Check(f.in("work"), Write, z, []string{bin}))
	assert.NoError(t, CheckStored(f.in("work"), Write, z, []string{bin, "relative"}))
}

func TestAWriteGrantOnCodeThatRunsIsRefused(t *testing.T) {
	f := newGrantFixture(t)
	pathNoWrite := []string{f.in("tools/bin")}
	for _, d := range append(pathNoWrite, f.in(".config/fish"), f.in("dotfiles")) {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.Remove(f.in(".zshrc")))
	require.NoError(t, os.WriteFile(f.in("dotfiles/zshrc"), nil, 0o644))
	require.NoError(t, os.Symlink(f.in("dotfiles/zshrc"), f.in(".zshrc")))

	for name, c := range map[string]struct {
		path, rule string
	}{
		"a PATH folder":                {pathNoWrite[0], "tool"},
		"over a PATH folder":           {f.in("tools"), "tool"},
		"under a system read path":     {filepath.Join(f.system, "local/bin"), "tool"},
		"a NoWrite folder":             {f.in(".config/fish"), "code"},
		"over a NoWrite folder":        {f.in(".config"), "code"},
		"a startup file's target repo": {f.in("dotfiles"), "code"},
	} {
		assert.Equal(t, c.rule, ruleOf(t, Check(c.path, Write, f.boundaries, pathNoWrite)), name)
		assert.NoError(t, Check(c.path, Read, f.boundaries, pathNoWrite), "%s, read-only", name)
	}
}

// Naming a folder lists nothing, so one under a folder that can be searched
// and not listed is granted.
func TestAFolderUnderOneThatCannotBeListedIsGranted(t *testing.T) {
	f := newGrantFixture(t)
	svc := f.in("locked/svc")
	require.NoError(t, os.MkdirAll(svc, 0o755))
	require.NoError(t, os.Chmod(f.in("locked"), 0o311))
	t.Cleanup(func() { os.Chmod(f.in("locked"), 0o755) })

	assert.NoError(t, Check(svc, Read, f.boundaries, nil))
	assert.NoError(t, CheckStored(svc, Write, f.boundaries, nil))
}

// A command that can write the folder holding a link Kubetail followed could
// repoint it, so that folder, and any above it, is granted read-only alone.
func TestAWriteGrantOnOrAboveALinkParentIsRefused(t *testing.T) {
	f := newGrantFixture(t)
	parent := f.in("big/cache")
	require.NoError(t, os.MkdirAll(parent, 0o755))
	link := filepath.Join(parent, "kubetail")
	require.NoError(t, os.Symlink(f.in("code/svc"), link))
	f.boundaries.Links = []realpath.Link{{Name: link, Parent: parent}}

	err := Check(parent, Write, f.boundaries, nil)
	assert.Equal(t, "link-parent", ruleOf(t, err))
	assert.Equal(t, "Kubetail follows the link "+link+", and a command that can write "+parent+" could repoint it. Grant it read-only.", err.Error())
	assert.Equal(t, "link-parent", ruleOf(t, Check(f.in("big"), Write, f.boundaries, nil)), "a folder above one")
	assert.Equal(t, "link-parent", ruleOf(t, CheckStored(parent, Write, f.boundaries, nil)), "a stored grant")
	assert.NoError(t, Check(parent, Read, f.boundaries, nil), "read-only")
	assert.NoError(t, Check(f.in("code"), Write, f.boundaries, nil), "a folder beside it")
}

// No folder grant may write what a shell runs as it starts: every startup
// path, and each shell's config folder whole.
func TestNoWriteHoldsEveryStartupPath(t *testing.T) {
	t.Parallel()

	home := "/home/ana"
	noWrite := NewBoundaries(nil, nil, sandbox.FilePolicy{}, home, nil, nil).NoWrite

	for _, p := range shellstartup.Paths(home, nil) {
		assert.Contains(t, noWrite, p)
	}
	for _, p := range []string{".zshrc", ".profile", ".oh-my-zsh", ".config/direnv", ".config/zsh", ".config/fish", ".config/nushell"} {
		assert.Contains(t, noWrite, filepath.Join(home, p))
	}
}

// No grant, new or stored, read-only or not, may hold another user's home
// by holding the folder the homes sit in or a folder between it and the
// user's home; a folder inside another user's home, or the user's own, may.
func TestAGrantThatHoldsTheHomesParentIsRefused(t *testing.T) {
	t.Parallel()
	base := testutil.GrantableDir(t)
	parent := filepath.Join(base, "homes")
	home := filepath.Join(parent, "company", "alice")
	specs := filepath.Join(parent, "company", "bo", "specs")
	for _, d := range []string{filepath.Join(home, "code"), specs} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	z := Boundaries{Home: home, HomesParent: parent}

	for _, p := range []string{parent, filepath.Join(parent, "company"), base} {
		assert.Equal(t, "homes", ruleOf(t, Check(p, Read, z, nil)), p)
		assert.Equal(t, "homes", ruleOf(t, CheckStored(p, Read, z, nil)), p)
	}
	assert.NoError(t, Check(specs, Read, z, nil))
	assert.NoError(t, Check(home, Read, z, nil))
	assert.NoError(t, Check(filepath.Join(home, "code"), Write, z, nil))
}

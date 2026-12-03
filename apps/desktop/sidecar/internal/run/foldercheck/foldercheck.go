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

// Package foldercheck is the rules a folder grant is judged by, and how
// overlapping grants resolve. It holds no state: the boundaries and the grants are
// its callers'.
package foldercheck

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellstartup"
)

// Access is what a grant lets a run do in its folder, spelled as the
// folder_grants table stores it.
type Access string

const (
	Read  Access = "read"
	Write Access = "write"
)

// Folder is one folder grant: a folder, canonical, and its access. Any Access
// but Write reads alone.
type Folder struct {
	Path   string
	Access Access
}

// Boundaries is what a PATH folder and a folder grant are judged by: Never, the
// paths no rule opens; Open, what every run reads, whose Read paths are the
// open folders and whose Deny paths close what lies under them again; Reads,
// Open's Read paths in the groups Settings draws; Home, which with its
// app-data folders no PATH folder may be or hold; HomesParent, the folder the
// users' homes sit in, "" for none, which no grant may be or hold; NoWrite,
// what something outside the sandbox runs, which no grant may write; and
// Links, the links Kubetail followed to its folders, whose parents no grant
// may write.
type Boundaries struct {
	Never       []string
	Open        sandbox.FilePolicy
	Reads       sandbox.Reads
	Home        string
	HomesParent string
	NoWrite     []string
	Links       []realpath.Link
	// Startup is what the login shell reads as it starts beside Reads, and
	// StartupLinks the folders its startup links lead into.
	Startup      []string
	StartupLinks []string
}

// NewBoundaries is the boundaries of a run in home: never with Kubetail's
// directories (kubetail), open, the folder the users' homes sit in, home's
// NoWrite with every shell's startup paths, where relocation moves them too,
// and the links Kubetail followed.
func NewBoundaries(never, kubetail []string, open sandbox.FilePolicy, home string, relocation shellstartup.Relocation, links []realpath.Link) Boundaries {
	noWrite := slices.Concat(sandbox.NoWrite(home), shellstartup.Paths(home, relocation))
	return Boundaries{Never: slices.Concat(never, kubetail), Open: open, Home: home, HomesParent: sandbox.HomesParent(), NoWrite: noWrite, Links: links}
}

// Rule names the check that refused a folder.
type Rule string

const (
	RuleAbsolute   Rule = "absolute"
	RuleRoot       Rule = "root"
	RuleFixed      Rule = "fixed"
	RuleExists     Rule = "exists"
	RuleUnreadable Rule = "unreadable"
	RuleMoved      Rule = "moved"
	RuleLink       Rule = "link"
	RuleSpelling   Rule = "spelling"
	RuleHomes      Rule = "homes"
	RuleNever      Rule = "never"
	RuleClosed     Rule = "closed"
	RuleHome       Rule = "home"
	RuleLinkParent Rule = "link-parent"
	RuleTool       Rule = "tool"
	RuleOverClosed Rule = "over-closed"
	RuleCode       Rule = "code"
	RuleOverNever  Rule = "over-never"
	// RuleNoSandbox and RuleTimeout are the refusals of a caller that cannot
	// run the checks: no sandbox, or a disk that did not answer in time.
	RuleNoSandbox Rule = "no-sandbox"
	RuleTimeout   Rule = "timeout"
)

// Refusal is why a folder cannot be granted, in the user's words. For
// RuleLink and RuleSpelling, Target is the folder to grant instead.
type Refusal struct {
	Rule   Rule
	Reason string
	Target string
}

func (r Refusal) Error() string { return r.Reason }

func refuse(rule Rule, reason string) error { return Refusal{Rule: rule, Reason: reason} }

// Check is nil when path can be granted with access, else a Refusal. It reads
// the disk: path is made canonical, and compared as a file with z and
// pathNoWrite, the PATH folders no write grant may reach. A link on or above
// path, or a spelling the disk is known not to use, is refused with the
// canonical path, so the folder the user reads is the folder the sandbox
// checks.
func Check(path string, access Access, z Boundaries, pathNoWrite []string) error {
	resolved, canonical, err := locate(path)
	switch {
	case err != nil:
		return err
	case resolved != path:
		return Refusal{Rule: RuleLink, Reason: path + " is a link to " + canonical + "; grant " + canonical + " instead.", Target: canonical}
	case canonical != path:
		// A case-insensitive filesystem opens either spelling, and the
		// sandbox's profile matches the one the volume stores.
		return Refusal{Rule: RuleSpelling, Reason: path + " is spelled " + canonical + " on disk; grant " + canonical + " instead.", Target: canonical}
	}
	return checkRules(path, access, z, pathNoWrite)
}

// CheckStored is Check for a grant already stored: one that resolves
// elsewhere than it did has moved, or had a link put in its place, since it
// was granted.
func CheckStored(path string, access Access, z Boundaries, pathNoWrite []string) error {
	resolved, canonical, err := locate(path)
	switch {
	case err != nil:
		return err
	case resolved != path || canonical != path:
		return refuse(RuleMoved, "This folder has moved or become a link. Grant it again.")
	}
	return checkRules(path, access, z, pathNoWrite)
}

// locate is resolve for a path checkSyntax passes.
func locate(path string) (resolved, canonical string, err error) {
	if err := checkSyntax(path); err != nil {
		return "", "", err
	}
	return resolve(path)
}

// checkSyntax refuses a path that names no folder a grant may hold, by its
// text alone.
func checkSyntax(path string) error {
	switch {
	case !filepath.IsAbs(path) || filepath.Clean(path) != path:
		return refuse(RuleAbsolute, "Name the folder by its full path.")
	case path == string(filepath.Separator):
		return refuse(RuleRoot, "The root cannot be granted.")
	case sandbox.FixedMount(path):
		return refuse(RuleFixed, "Every sandboxed command has its own "+fixedMountOf(path)+"; it cannot be granted.")
	}
	return nil
}

// resolve is the folder path names with its links followed, and that folder
// in the disk's spelling. It reads the disk.
func resolve(path string) (resolved, canonical string, err error) {
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return "", "", refuse(RuleExists, "This folder does not exist.")
	}
	resolved, err = filepath.EvalSymlinks(path)
	if err != nil { // coverage:ignore the Stat just found the folder; only a removal in between fails this
		return "", "", refuse(RuleExists, "This folder does not exist.")
	}
	canon, err := realpath.Canonical([]string{resolved})
	if err != nil { // coverage:ignore the folder was just followed; only a removal in between fails this
		// A run's check refuses a rule it cannot name, and the run with it.
		return "", "", refuse(RuleUnreadable, "Kubetail cannot read how the disk spells this folder, so it cannot be granted.")
	}
	return resolved, canon[0], nil
}

// checkRules is the read rules, then with Write the write rules, over a
// canonical path.
func checkRules(path string, access Access, z Boundaries, pathNoWrite []string) error {
	if err := checkRead(path, z); err != nil || access != Write {
		return err
	}
	return checkWrite(path, z, pathNoWrite)
}

// checkRead refuses a folder no grant may read.
func checkRead(path string, z Boundaries) error {
	switch {
	case holdsOtherHomes(path, z):
		return refuse(RuleHomes, "This folder holds other users' homes; grant a folder inside one of them.")
	case realpath.UnderAny(path, z.Never):
		return refuse(RuleNever, "This folder is never readable in the sandbox.")
	case slices.ContainsFunc(z.Open.Deny, func(d string) bool { return realpath.Same(d, path) }):
		// A closed folder's Deny is not outranked by a Read on the same path.
		return refuse(RuleClosed, "Grant a folder inside it.")
	}
	return nil
}

// holdsOtherHomes reports whether path is the folder the users' homes sit
// in, holds it, or sits between it and the user's home: a grant of it would
// read every home below it.
func holdsOtherHomes(path string, z Boundaries) bool {
	if z.HomesParent == "" {
		return false
	}
	if realpath.Under(z.HomesParent, path) {
		return true
	}
	return z.Home != "" && realpath.Under(path, z.HomesParent) && realpath.Under(z.Home, path) && !realpath.Same(z.Home, path)
}

// checkWrite refuses a folder no grant may write.
func checkWrite(path string, z Boundaries, pathNoWrite []string) error {
	if z.Home != "" && realpath.Same(path, z.Home) {
		// A command that can write a folder can rename what is under it.
		return refuse(RuleHome, "Your home can be granted read-only.")
	}
	for _, l := range z.Links {
		if realpath.Under(l.Parent, path) {
			return refuse(RuleLinkParent, "Kubetail follows the link "+l.Name+", and a command that can write "+path+" could repoint it. Grant it read-only.")
		}
	}
	if p, ok := overlapping(path, slices.Concat(z.Open.Read, absolute(pathNoWrite))); ok {
		return refuse(RuleTool, "Kubetail reads tools from "+p+"; grant it read-only, or a folder beside it.")
	}
	if p, ok := inside(path, z.Open.Deny); ok {
		return refuse(RuleOverClosed, p+" is closed in the sandbox; grant a folder inside it.")
	}
	if p, ok := overlapping(path, z.NoWrite); ok {
		return refuse(RuleCode, "Something outside the sandbox runs what is in "+p+"; grant it read-only.")
	}
	if p, ok := inside(path, z.Never); ok {
		return refuse(RuleOverNever, p+" is never readable in the sandbox, so this folder can be granted read-only.")
	}
	return nil
}

// overlapping is the first of dirs that path is on, under or over, as files.
func overlapping(path string, dirs []string) (string, bool) {
	for _, d := range dirs {
		if realpath.Under(path, d) || realpath.Under(d, path) {
			return d, true
		}
	}
	return "", false
}

// inside is the first of dirs that lies under path, as files, path itself
// left out.
func inside(path string, dirs []string) (string, bool) {
	for _, d := range dirs {
		if !realpath.Same(d, path) && realpath.Under(d, path) {
			return d, true
		}
	}
	return "", false
}

// fixedMountOf is the mount path is on or under: its outermost folder that is
// still a fixed mount.
func fixedMountOf(path string) string {
	for {
		parent := filepath.Dir(path)
		if parent == path || !sandbox.FixedMount(parent) {
			return path
		}
		path = parent
	}
}

// absolute is dirs less each that names no folder: a relative one, or one
// holding a NUL.
func absolute(dirs []string) []string {
	return slices.DeleteFunc(slices.Clone(dirs), func(p string) bool { return !filepath.IsAbs(p) || strings.ContainsRune(p, 0) })
}

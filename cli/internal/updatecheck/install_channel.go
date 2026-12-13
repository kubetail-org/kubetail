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

package updatecheck

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// Direct is the channel of an install no package manager owns.
const Direct = "direct"

// Unnamed is the channel of an install whose marker names none, such as one
// a user created by hand to silence the check.
const Unnamed = "unknown"

// markerPath is where, under the prefix of <prefix>/bin/kubetail, a package
// manager's package installs the marker: one line, naming its channel.
const markerPath = "lib/kubetail/install-channel"

// maxMarker bounds a marker's size. The prefix may be a directory others can
// write, such as /tmp.
const maxMarker = 256

// channelID is what a marker may name. The id is printed to a terminal.
var channelID = regexp.MustCompile(`^[A-Za-z0-9:/._@+-]+$`)

var errBadMarker = errors.New("the install-channel marker is not a regular file naming a channel")

// InstallChannel returns the channel that owns this program's install, or
// Direct. An error means the lookup could not tell, never that the install is
// direct.
func InstallChannel() (string, error) {
	exe, err := os.Executable()
	if err != nil { // coverage:ignore os.Executable fails only where the OS cannot name the program
		return "", fmt.Errorf("finding the program: %w", err)
	}
	return installChannel(exe, os.Getenv)
}

// installChannel returns the channel that owns the program at exe: the one
// its marker names, else the one whose directory holds it, else Direct.
func installChannel(exe string, getenv func(string) string) (string, error) {
	path, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("resolving the program's path: %w", err)
	}
	return channelAt(path, getenv)
}

// channelAt is installChannel for a program at path, whose symlinks are
// resolved. Only a program in a bin directory has a marker: another copy
// beside a package's prefix must not take on its channel.
func channelAt(path string, getenv func(string) string) (string, error) {
	if bin := filepath.Dir(path); sameName(filepath.Base(bin), "bin") {
		channel, err := readMarker(filepath.Join(filepath.Dir(bin), filepath.FromSlash(markerPath)))
		if err != nil {
			return "", err
		}
		if channel != "" {
			return channel, nil
		}
	}
	return pathChannel(path, getenv, filepath.EvalSymlinks)
}

// pathChannel returns the channel whose directory holds the program at path,
// else Direct. resolve resolves the symlinks of a rule's directory, as path's
// are resolved.
func pathChannel(path string, getenv func(string) string, resolve func(string) (string, error)) (string, error) {
	for _, rule := range pathRules(getenv, resolve) {
		owns, err := rule.owns(path)
		if err != nil {
			return "", err
		}
		if owns {
			return rule.channel, nil
		}
	}
	return Direct, nil
}

// readMarker returns the channel the marker at path names, Unnamed for an
// empty one, or "" when there is no marker. It checks the file it opened, not
// the path, which others may change in between.
func readMarker(path string) (string, error) {
	f, err := openMarker(path)
	// ENOTDIR is Unix's answer when a file sits where one of the marker's
	// directories would be.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading the install-channel marker: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil { // coverage:ignore fstat of an open file fails only on an I/O error
		return "", fmt.Errorf("reading the install-channel marker: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s: %w", path, errBadMarker)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxMarker+1))
	if err != nil {
		return "", fmt.Errorf("reading the install-channel marker: %w", err)
	}
	if len(data) > maxMarker {
		return "", fmt.Errorf("%s: %w", path, errBadMarker)
	}
	line, _, _ := strings.Cut(string(data), "\n")
	line = strings.TrimSpace(line)
	if line == "" {
		return Unnamed, nil
	}
	// Direct means no package manager owns the install, which a marker denies.
	if line == Direct || !channelID.MatchString(line) {
		return "", fmt.Errorf("%s: %w", path, errBadMarker)
	}
	return line, nil
}

// pathRule knows a package manager's install by where the program sits.
type pathRule struct {
	channel string
	owns    func(path string) (bool, error)
}

// under returns a check that a path is inside dir, once resolve has resolved
// dir's symlinks. A dir that is not absolute, such as one built from an unset
// variable, or that does not exist holds nothing. A dir that cannot be
// resolved otherwise leaves the answer unknown: an error.
func under(dir string, resolve func(string) (string, error)) func(path string) (bool, error) {
	return func(path string) (bool, error) {
		if !filepath.IsAbs(dir) {
			return false, nil
		}
		resolved, err := resolve(dir)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("resolving %s: %w", dir, err)
		}
		rel, err := filepath.Rel(resolved, path)
		inside := err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		return inside, nil
	}
}

// inDirectories returns a check that a path's directories include names, in
// order and next to each other.
func inDirectories(names ...string) func(path string) (bool, error) {
	return func(path string) (bool, error) {
		dirs := strings.Split(filepath.Dir(path), string(filepath.Separator))
		for i := range len(dirs) - len(names) + 1 {
			if slices.EqualFunc(dirs[i:i+len(names)], names, sameName) {
				return true, nil
			}
		}
		return false, nil
	}
}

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
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// pathRules are the package managers known by where they install the
// program, each at its documented default unless its variable moves it.
func pathRules(getenv func(string) string, resolve func(string) (string, error)) []pathRule {
	home := getenv("USERPROFILE")
	programData := getenv("ProgramData")
	return []pathRule{
		{"krew", under(cmp.Or(getenv("KREW_ROOT"), filepath.Join(home, ".krew")), resolve)},
		{"winget", inDirectories("WinGet", "Packages")},
		{"chocolatey", under(cmp.Or(getenv("ChocolateyInstall"), `C:\ProgramData\chocolatey`), resolve)},
		{"scoop", under(cmp.Or(getenv("SCOOP"), filepath.Join(home, "scoop")), resolve)},
		{"scoop", under(cmp.Or(getenv("SCOOP_GLOBAL"), filepath.Join(programData, "scoop")), resolve)},
	}
}

// resolvePath returns the path Windows itself resolves path to, through
// symlinks and junctions, in its \\?\ form. filepath.EvalSymlinks re-walks a
// junction's target, which fails for one such as Scoop's apps\<app>\current.
func resolvePath(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", &os.PathError{Op: "resolve", Path: path, Err: err}
	}
	// Access 0 reads no data; FILE_FLAG_BACKUP_SEMANTICS opens a directory.
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", &os.PathError{Op: "resolve", Path: path, Err: notExist(err)}
	}
	defer windows.CloseHandle(h)
	final, err := finalPath(h, volumeNameDOS)
	// coverage:ignore-start only a volume mounted without a drive letter has no DOS name
	if err != nil {
		final, err = finalPath(h, volumeNameGUID)
	}
	if err != nil {
		// %v: the file exists, so this is no ErrNotExist.
		return "", fmt.Errorf("naming %s: %v", path, err)
	}
	// coverage:ignore-stop
	return final, nil
}

// GetFinalPathNameByHandle's flags, which x/sys/windows does not name.
const (
	volumeNameDOS  = 0x0 // C:\...
	volumeNameGUID = 0x1 // Volume{...}\...
)

// finalPath returns the final path of the file h has open.
func finalPath(h windows.Handle, flags uint32) (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), flags)
	if err != nil { // coverage:ignore only a volume mounted without a drive letter has no DOS name
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// notExist reports a missing network share as fs.ErrNotExist, as Go reports a
// missing file, so a manager variable naming a removed share holds nothing.
func notExist(err error) error {
	if errors.Is(err, windows.ERROR_BAD_NET_NAME) {
		return fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}
	return err
}

// sameName compares names as Windows does, ignoring case.
func sameName(a, b string) bool {
	return strings.EqualFold(a, b)
}

// openMarker opens the marker. Windows keeps named pipes out of the
// filesystem, and only a privileged user can create a symlink.
func openMarker(path string) (*os.File, error) {
	return os.Open(path)
}

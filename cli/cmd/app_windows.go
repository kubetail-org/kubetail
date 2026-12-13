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

package cmd

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// desktopRegistryKey is where the desktop app's MSI, built from Tauri's WiX
// template, writes InstallDir under HKCU: Software\<publisher>\<productName>.
const desktopRegistryKey = `Software\kubetail\Kubetail`

// startDetached starts the program with no console, so it outlives the one
// kubetail ran in.
func startDetached(path string) error {
	cmd := exec.Command(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// desktopWindowsAppPath returns the app's executable from the install
// location the MSI wrote for this user, else from its default per-machine
// folder: an install another account ran, such as an elevated WinGet or
// Chocolatey, writes the registry value into that account's hive.
func desktopWindowsAppPath() (string, error) { // coverage:ignore wiring of the real registry and %ProgramFiles%
	return findDesktopExe(registryInstallDir(), filepath.Join(os.Getenv("ProgramFiles"), "Kubetail"))
}

// registryInstallDir returns the InstallDir the MSI wrote under HKCU, or "".
func registryInstallDir() string { // coverage:ignore reads the real registry, where no test can install the MSI
	key, err := registry.OpenKey(registry.CURRENT_USER, desktopRegistryKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	dir, _, _ := key.GetStringValue("InstallDir")
	return dir
}

// findDesktopExe returns the app's executable, named for its Cargo binary,
// in the first of dirs that holds it. An empty dir is skipped.
func findDesktopExe(dirs ...string) (string, error) {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		path := filepath.Join(dir, "kubetail-desktop.exe")
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", errors.New("the desktop app is not installed")
}

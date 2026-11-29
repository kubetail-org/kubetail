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

//go:build ignore

// Builds the Go sidecar and places it in src-tauri/binaries/ with the
// Tauri-required `<basename>-<target-triple>` filename so externalBin can pick
// it up. Run from apps/desktop/:
//
//	go run scripts/build-sidecar.go              # release build, untagged
//	go run scripts/build-sidecar.go -tags debug  # `make build-desktop-sidecar-dev`
//
// It is Go rather than shell because `tauri dev` runs it through cmd.exe on
// Windows, where there is no POSIX shell and `bash` is WSL's.
//
// KUBETAIL_HOST_TRIPLE names the Rust host triple, so CI can skip installing
// Rust; SIDECAR_VERSION, when set, is stamped into internal/lib/version.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const basename = "kubetail-sidecar"

func main() {
	// Empty by default, so the release path builds untagged and its endpoints
	// can only come from the host's arguments.
	tags := flag.String("tags", "", "Go build tags")
	flag.Parse()

	if err := build(*tags); err != nil {
		fmt.Fprintln(os.Stderr, "build-sidecar:", err)
		os.Exit(1)
	}
}

func build(tags string) error {
	if _, err := os.Stat(filepath.Join("sidecar", "go.mod")); err != nil {
		return fmt.Errorf("run from apps/desktop/: %w", err)
	}

	triple, err := hostTriple()
	if err != nil {
		return err
	}
	ext := ""
	if strings.Contains(triple, "windows") {
		ext = ".exe"
	}

	outDir, err := filepath.Abs(filepath.Join("src-tauri", "binaries"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	out := filepath.Join(outDir, basename+"-"+triple+ext)

	ldflags := "-s -w"
	if v := os.Getenv("SIDECAR_VERSION"); v != "" {
		ldflags += " -X github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/version.Version=" + v
	}

	// Built beside out, then renamed over it, so a cargo build reading out
	// sees the old binary or the new one whole, even while another build of
	// the sidecar runs under make -j.
	tmp, err := os.CreateTemp(outDir, "."+basename+"-*"+ext)
	if err != nil {
		return err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())

	fmt.Println("→ building", out)
	cmd := exec.Command("go", "build", "-trimpath", "-tags", tags, "-ldflags", ldflags, "-o", tmp.Name(), ".")
	cmd.Dir = "sidecar"
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), out); err != nil {
		return err
	}
	fmt.Println("✓", out)
	return nil
}

// Tauri names the binary by the *Rust* host triple, not the Go one.
func hostTriple() (string, error) {
	if t := os.Getenv("KUBETAIL_HOST_TRIPLE"); t != "" {
		return t, nil
	}
	// From src-tauri/ so rustup applies rust-toolchain.toml's pin rather
	// than its default toolchain, which may not be set.
	cmd := exec.Command("rustc", "-vV")
	cmd.Dir = "src-tauri"
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("rustc -vV: %w", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if t, ok := strings.CutPrefix(line, "host: "); ok {
			return strings.TrimSpace(t), nil
		}
	}
	return "", fmt.Errorf("rustc -vV printed no host line")
}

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
// Rust. The version stamped into internal/lib/version is
// KUBETAIL_SIDECAR_VERSION, or else the VERSION file beside scripts/, which
// only the vendored source archive carries.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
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

	version, err := sidecarVersion()
	if err != nil {
		return err
	}
	ldflags := "-s -w"
	if version != "" {
		ldflags += " -X github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/version.Version=" + version
	}

	// go build writes to built, which stays between runs, so it skips the
	// link when nothing changed. built is then published by a copy renamed
	// over out, so a cargo build reading out sees the old binary or the new
	// one whole while another build runs under make -j. Two builds that both
	// relink can still interleave their writes to built.
	built := filepath.Join(outDir, "."+basename+"-"+triple+ext+".build")
	fmt.Println("→ building", out)
	cmd := exec.Command("go", "build", "-trimpath", "-tags", tags, "-ldflags", ldflags, "-o", built, ".")
	cmd.Dir = "sidecar"
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	if err := publish(built, out); err != nil {
		return err
	}
	fmt.Println("✓", out)
	return nil
}

// sidecarVersion is KUBETAIL_SIDECAR_VERSION, or else the VERSION file, so a
// build farm's plain `go run` stamps the release it builds. A checkout has no
// VERSION file, so without KUBETAIL_SIDECAR_VERSION it is empty and the
// sidecar reports dev.
func sidecarVersion() (string, error) {
	if v := os.Getenv("KUBETAIL_SIDECAR_VERSION"); v != "" {
		return v, nil
	}
	b, err := os.ReadFile("VERSION")
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if v == "" || strings.ContainsAny(v, " \t\r\n") {
		return "", fmt.Errorf("VERSION holds no single version: %q", v)
	}
	return v, nil
}

// publish replaces out with a copy of built, in one rename. A copy, not a
// hard link, works on every filesystem a checkout can sit on, exFAT included.
func publish(built, out string) error {
	src, err := os.Open(built)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(out), filepath.Base(built)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), out)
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

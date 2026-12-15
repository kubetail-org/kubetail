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

// Builds the Local Server and places it in src-tauri/binaries/ with the
// Tauri-required `<basename>-<target-triple>` filename so externalBin can pick
// it up. Run from apps/desktop/:
//
//	go run scripts/build-server.go              # release build, untagged
//	go run scripts/build-server.go -tags debug  # `make build-desktop-server-dev`
//
// It is Go rather than shell because `tauri dev` runs it through cmd.exe on
// Windows, where there is no POSIX shell and `bash` is WSL's.
//
// The macOS Local Server is built with cgo, for the bundle's minimum macOS; every
// other is not. The Linux one is a PIE with full RELRO, as the host, bwrap and
// pasta are; Go builds macOS and Windows binaries as PIEs by default.
//
// KUBETAIL_HOST_TRIPLE names the Rust host triple, so CI can skip installing
// Rust. The version stamped into internal/lib/version is
// KUBETAIL_SERVER_VERSION, or else the VERSION file beside scripts/, which
// only the vendored source archive carries.
package main

import (
	"encoding/json"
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

const basename = "kubetail-local-server"

func main() {
	// Empty by default, so the release path builds untagged and its endpoints
	// can only come from the host's arguments.
	tags := flag.String("tags", "", "Go build tags")
	flag.Parse()

	if err := build(*tags); err != nil {
		fmt.Fprintln(os.Stderr, "build-server:", err)
		os.Exit(1)
	}
}

func build(tags string) error {
	if _, err := os.Stat(filepath.Join("..", "..", "local-server", "go.mod")); err != nil {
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

	version, err := serverVersion()
	if err != nil {
		return err
	}
	ldflags := "-s -w"
	if version != "" {
		ldflags += " -X github.com/kubetail-org/kubetail/local-server/internal/lib/version.Version=" + version
	}

	args := []string{"build", "-trimpath", "-tags", tags}
	if isLinux(triple) {
		// -bindnow binds every symbol at load, which makes the RELRO full.
		args = append(args, "-buildmode=pie")
		ldflags += " -bindnow"
	}

	// go build writes to built, which stays between runs, so it skips the
	// link when nothing changed. built is then published by a copy renamed
	// over out, so a cargo build reading out sees the old binary or the new
	// one whole while another build runs under make -j. Two builds that both
	// relink can still interleave their writes to built.
	built := filepath.Join(outDir, "."+basename+"-"+triple+ext+".build")
	fmt.Println("→ building", out)
	cmd := exec.Command("go", append(args, "-ldflags", ldflags, "-o", built, ".")...)
	cmd.Dir = filepath.Join("..", "..", "local-server")
	env := []string{"CGO_ENABLED=0"}
	if isMacOS(triple) {
		// The cgo link runs Xcode's linker, which otherwise stamps the
		// runner's macOS as the binary's minimum. The flags carry the minimum
		// into Go's build cache key, which MACOSX_DEPLOYMENT_TARGET alone
		// does not, so a changed minimum rebuilds.
		minimum, err := macOSMinimum()
		if err != nil {
			return err
		}
		minFlag := " -mmacosx-version-min=" + minimum
		env = []string{
			"CGO_ENABLED=1",
			"MACOSX_DEPLOYMENT_TARGET=" + minimum,
			"CGO_CFLAGS=" + cgoFlags("CGO_CFLAGS") + minFlag,
			"CGO_LDFLAGS=" + cgoFlags("CGO_LDFLAGS") + minFlag,
		}
	}
	cmd.Env = append(os.Environ(), env...)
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

// cgoFlags is the caller's value of the cgo flags variable name, or Go's
// default, which setting the variable would otherwise drop.
func cgoFlags(name string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return "-O2 -g"
}

// isMacOS reports whether triple is a macOS target, whose Local Server calls
// Security.framework through cgo. Each macOS architecture is built on a macOS
// runner of its own, so the host's clang is the target's.
func isMacOS(triple string) bool { return strings.HasSuffix(triple, "-apple-darwin") }

// isLinux reports whether triple is a Linux target. Each one Kubetail ships
// for, amd64 and arm64, links a PIE with Go's own linker, so without cgo.
func isLinux(triple string) bool { return strings.Contains(triple, "-linux-") }

// macOSMinimum is the oldest macOS the bundle supports,
// src-tauri/tauri.conf.json's bundle.macOS.minimumSystemVersion.
func macOSMinimum() (string, error) {
	b, err := os.ReadFile(filepath.Join("src-tauri", "tauri.conf.json"))
	if err != nil {
		return "", err
	}
	var conf struct {
		Bundle struct {
			MacOS struct {
				MinimumSystemVersion string `json:"minimumSystemVersion"`
			} `json:"macOS"`
		} `json:"bundle"`
	}
	if err := json.Unmarshal(b, &conf); err != nil {
		return "", fmt.Errorf("tauri.conf.json: %w", err)
	}
	if v := conf.Bundle.MacOS.MinimumSystemVersion; v != "" {
		return v, nil
	}
	return "", errors.New("tauri.conf.json names no bundle.macOS.minimumSystemVersion")
}

// serverVersion is KUBETAIL_SERVER_VERSION, or else the VERSION file, so a
// build farm's plain `go run` stamps the release it builds. A checkout has no
// VERSION file, so without KUBETAIL_SERVER_VERSION it is empty and the
// Local Server reports dev.
func serverVersion() (string, error) {
	if v := os.Getenv("KUBETAIL_SERVER_VERSION"); v != "" {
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

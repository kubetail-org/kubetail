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

package sandbox

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
)

// Lists is what the sandbox reads and hides on a platform, before a run adds
// its own paths. A path starting with ~/ is under the user's home; with no
// home, Toolchain, Startup, Closed and the ~/ paths of Never add nothing.
type Lists struct {
	System    []string   // readable by default
	Toolchain []Location // readable under the home by default, when present
	Startup   []Startup  // readable by the login shell alone, when present
	Never     []string   // denied always
	Closed    []string   // denied, but a grant inside one opens what it names
	NoWrite   []string   // run by something outside the sandbox: a Read rule may name one, a Write rule may not
}

// Startup is files and folders a login shell reads as it starts. The host
// runs them too, so each is also NoWrite. A path is read only as what its
// list names it: a file must be a regular file, so a folder in a file's
// place is never read whole. With Var, Files and Folders are names under the
// folder Var holds, else under Default.
type Startup struct {
	Shells  []string // the shells' base names; none is every shell
	Var     string   // a RelocatingVars name, or none
	Default string
	Files   []string
	Folders []string
}

// files and folders are l's Files and Folders: under r's folder for l.Var,
// else under l.Default.
func (l Startup) files(r Relocation) []string   { return l.under(r, l.Files) }
func (l Startup) folders(r Relocation) []string { return l.under(r, l.Folders) }

func (l Startup) under(r Relocation, names []string) []string {
	if l.Var == "" {
		return names
	}
	root := cmp.Or(r[l.Var], l.Default)
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = root + "/" + name
	}
	return out
}

// RelocatingVars is the variables that move a shell's startup files: zsh's
// ZDOTDIR, and the config root fish and Nushell read.
var RelocatingVars = []string{"ZDOTDIR", "XDG_CONFIG_HOME"}

// Relocation is each RelocatingVars variable the login environment sets, by
// name, to an absolute, clean path.
type Relocation map[string]string

// RelocationOf is getenv's Relocation: a value that is not an absolute,
// clean path is left out, so a shell would read its default.
func RelocationOf(getenv func(string) string) Relocation {
	r := Relocation{}
	for _, name := range RelocatingVars {
		if v := getenv(name); filepath.IsAbs(v) && filepath.Clean(v) == v {
			r[name] = v
		}
	}
	return r
}

// Location is a folder the user's tools live in. Env is set only when the
// first Read folder exists.
type Location struct {
	Name string            // shown in Settings, like "asdf"
	Read []string          // folders every run can read
	Env  map[string]string // variables that point the tool at them, since HOME is the workspace
}

// System is what every sandboxed run starts from.
type System struct {
	Files FilePolicy // what every run reads, and the folders it may not
	Reads Reads      // Files.Read, by where each folder comes from
	Env   []string   // each found location's Env, as NAME=value with ~ expanded
	Asdf  bool       // whether the asdf location was found
}

// Reads is what every run reads, in groups that Settings draws: System's
// Files.Read, in order, less what a run's policy drops of them (enforced).
type Reads struct {
	System     []string         // the System folders and this executable
	Toolchains []ToolchainReads // each Toolchain location, found or not
	Shell      []string         // the shell's folders that no other group reads
}

// ToolchainReads is one Toolchain location: every folder it looks in, with ~
// expanded, and those every run reads, none when it was not found.
type ToolchainReads struct {
	Name    string
	Folders []string
	Read    []string
}

// all is every folder r reads, in order.
func (r Reads) all() []string {
	read := slices.Clone(r.System)
	for _, t := range r.Toolchains {
		read = append(read, t.Read...)
	}
	return append(read, r.Shell...)
}

// Outside is r less every folder on or inside one of paths, compared as files,
// as FilePolicy.Outside drops them from a run's reads. Each location keeps its
// Folders, so Settings still draws it. It reads the disk.
func (r Reads) Outside(paths ...string) Reads {
	dirs := realpath.ResolveDirs(paths)
	toolchains := make([]ToolchainReads, len(r.Toolchains))
	for i, t := range r.Toolchains {
		toolchains[i] = ToolchainReads{Name: t.Name, Folders: t.Folders, Read: rulesOutside(dirs, t.Read)}
	}
	return Reads{System: rulesOutside(dirs, r.System), Toolchains: toolchains, Shell: rulesOutside(dirs, r.Shell)}
}

// enforced is r less each folder a run's policy does not read though Files
// names it: one that is not there, which compiling drops, and one on the very
// folder of a Deny, which wins the tie. A Read inside a Deny stays: the deeper
// rule wins. Files keeps them all, since Settings' grant checks judge a grant
// by the folders a run is told, and one can appear before the next run. It
// reads the disk.
func (r Reads) enforced(deny []string) Reads {
	keep := func(paths []string) []string {
		return slices.DeleteFunc(slices.Clone(paths), func(p string) bool {
			if _, err := os.Stat(p); err != nil {
				return true
			}
			return slices.ContainsFunc(deny, func(d string) bool { return realpath.Same(p, d) })
		})
	}
	toolchains := make([]ToolchainReads, len(r.Toolchains))
	for i, t := range r.Toolchains {
		toolchains[i] = ToolchainReads{Name: t.Name, Folders: t.Folders, Read: keep(t.Read)}
	}
	return Reads{System: keep(r.System), Toolchains: toolchains, Shell: keep(r.Shell)}
}

// sharedLists is what every platform's sandbox reads and hides. A credential
// a tool keeps inside its location's tree is on Never, since the location
// makes that tree readable.
var sharedLists = Lists{
	Toolchain: []Location{
		{Name: "user binaries", Read: []string{"~/.local/bin", "~/bin", "~/go/bin", "~/.cargo/bin"}},
		// ~/.asdf is asdf's data; its scripts may live under a package prefix,
		// which asdf finds itself, so ASDF_DIR is left unset.
		{Name: "asdf", Read: []string{"~/.asdf"}, Env: map[string]string{"ASDF_DATA_DIR": "~/.asdf"}},
		{Name: "mise", Read: []string{"~/.local/share/mise", "~/.config/mise"}, Env: map[string]string{
			"MISE_DATA_DIR": "~/.local/share/mise", "MISE_CONFIG_DIR": "~/.config/mise",
		}},
		// ~/.cargo/bin's cargo and rustc are rustup's proxies, which run the
		// toolchains under ~/.rustup. CARGO_HOME is the tool home's, since cargo
		// writes its registry there.
		{Name: "rustup", Read: []string{"~/.rustup"}, Env: map[string]string{"RUSTUP_HOME": "~/.rustup"}},
		{Name: "nvm", Read: []string{"~/.nvm"}, Env: map[string]string{"NVM_DIR": "~/.nvm"}},
		{Name: "pyenv", Read: []string{"~/.pyenv"}, Env: map[string]string{"PYENV_ROOT": "~/.pyenv"}},
		{Name: "rbenv", Read: []string{"~/.rbenv"}, Env: map[string]string{"RBENV_ROOT": "~/.rbenv"}},
		{Name: "volta", Read: []string{"~/.volta"}, Env: map[string]string{"VOLTA_HOME": "~/.volta"}},
		{Name: "SDKMAN", Read: []string{"~/.sdkman/candidates"}},
		{Name: "tfenv", Read: []string{"~/.tfenv"}},
		{Name: "aqua", Read: []string{"~/.local/share/aquaproj-aqua", "~/.config/aquaproj-aqua"}, Env: map[string]string{
			"AQUA_ROOT_DIR": "~/.local/share/aquaproj-aqua", "AQUA_GLOBAL_CONFIG": "~/.config/aquaproj-aqua/aqua.yaml",
		}},
		{Name: "bun", Read: []string{"~/.bun/bin"}},
		{Name: "deno", Read: []string{"~/.deno/bin"}},
		{Name: "pipx and uv", Read: []string{"~/.local/share/pipx", "~/.local/share/uv"}},
		{Name: "krew", Read: []string{"~/.krew"}, Env: map[string]string{"KREW_ROOT": "~/.krew"}},
		{Name: "helm plugins", Read: []string{"~/.local/share/helm/plugins"}, Env: map[string]string{"HELM_PLUGINS": "~/.local/share/helm/plugins"}},
		{Name: "Google Cloud SDK", Read: []string{"~/google-cloud-sdk"}},
		{Name: "Nix", Read: []string{"~/.nix-profile"}},
		// The folders above their bin hold the Docker socket.
		{Name: "Rancher Desktop", Read: []string{"~/.rd/bin"}},
		{Name: "OrbStack", Read: []string{"~/.orbstack/bin"}},
		{Name: "Linkerd", Read: []string{"~/.linkerd2/bin"}},
		{Name: "istioctl", Read: []string{"~/.istioctl/bin"}},
	},
	Never: []string{
		"~/.kube", "~/.aws", "~/.azure", "~/.config/gcloud", "~/.ssh", "~/.gnupg", "~/.config/gh", "~/.docker",
		"~/.netrc", "~/.git-credentials",
		"~/.cargo/credentials", "~/.cargo/credentials.toml", "~/.pulumi/credentials.json", "~/.fly/config.yml",
		"~/.helm", "~/.terraform.d", "~/.npmrc", "~/.pypirc", "~/.gem/credentials", "~/.config/git/credentials",
		"~/.local/share/uv/credentials",
		// A glob compiles to no rule, so each history is named.
		"~/.bash_history", "~/.zsh_history", "~/.python_history", "~/.node_repl_history", "~/.psql_history",
		"~/.mysql_history", "~/.lesshst", "~/.local/share/fish/fish_history",
		// The container sockets. Docker Desktop's ~/.docker/run is inside ~/.docker.
		"/run/containerd", "/var/run/docker.sock", "/run/docker.sock", "/run/podman",
		"~/.rd/docker.sock", "~/.orbstack/run", "~/.colima", "~/.lima",
	},
	Closed: []string{"~/Documents", "~/Desktop", "~/Downloads"},
	// Each shell's startup files, then what any profile commonly loads.
	// Bash reads the first of its three login files that exists, and sh
	// and its kin read ~/.profile alone.
	Startup: []Startup{
		{Shells: []string{"bash"}, Files: []string{"~/.bash_profile", "~/.bash_login"}},
		{Shells: []string{"bash", "sh", "dash", "ksh", "mksh"}, Files: []string{"~/.profile"}},
		{Shells: []string{"bash"}, Files: []string{"~/.bashrc"}, Folders: []string{"~/.bashrc.d"}},
		// ZDOTDIR moves zsh's files, and a home .zshenv may set it to
		// ~/.config/zsh itself.
		{Shells: []string{"zsh"}, Var: "ZDOTDIR", Default: "~", Files: []string{".zshenv", ".zprofile", ".zshrc", ".zlogin", ".zlogout"}},
		{Shells: []string{"zsh"}, Files: []string{
			"~/.config/zsh/.zshenv", "~/.config/zsh/.zprofile", "~/.config/zsh/.zshrc", "~/.config/zsh/.zlogin", "~/.config/zsh/.zlogout",
		}, Folders: []string{"~/.zsh", "~/.oh-my-zsh"}},
		{Shells: []string{"fish"}, Var: "XDG_CONFIG_HOME", Default: "~/.config", Files: []string{
			"fish/config.fish", "fish/fish_variables", "fish/fish_plugins",
		}, Folders: []string{"fish/conf.d", "fish/functions", "fish/completions"}},
		{Files: []string{"~/.cargo/env"}, Folders: []string{"~/.config/direnv", "~/.sdkman/bin", "~/.sdkman/src", "~/.sdkman/ext"}},
	},
	// The shells' config folders, whole, beside every Startup path: what the
	// login shell runs, and whose snapshot shapes every command outside the
	// sandbox.
	NoWrite: []string{"~/.config/zsh", "~/.config/fish", "~/.config/nushell"},
}

// appDataDirs are the folders under the home that hold every app's data. A
// Toolchain or shell folder that resolves to one of them, to the home, or
// above either, is not read, since it would read all of it.
var appDataDirs = []string{"~/.config", "~/.local", "~/.local/share", "~/Library"}

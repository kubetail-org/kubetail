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
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/pkg/browser"
	"github.com/spf13/cobra"

	"github.com/kubetail-org/kubetail/cli/internal/cli"
	"github.com/kubetail-org/kubetail/cli/internal/updatecheck"
)

const appHelp = `
This command starts Kubetail Desktop, the desktop app, and returns at once.
If the app is not installed, it lists the ways to install it on this machine
and marks one as recommended. On a terminal it asks which to use and runs it;
otherwise it prints the list and exits with an error.

Unlike "kubetail serve", which runs the web dashboard on this machine and
opens it in a browser, the desktop app is a program of its own.
`

const (
	// desktopBundleID is the desktop app's identifier, which macOS finds it by.
	desktopBundleID = "com.kubetail.desktop"

	// desktopReleasesURL lists the desktop app's releases. GitHub's search
	// matches the tag prefix "desktop/" and nothing for "desktop/v".
	desktopReleasesURL = "https://github.com/kubetail-org/kubetail/releases?q=desktop%2F&expanded=true"
)

var appCmd = &cobra.Command{
	Use:   "app",
	Short: "Start Kubetail Desktop, or offer to install it",
	Long:  appHelp,
	Args:  cobra.NoArgs,
	// coverage:ignore-start starts the app or a package manager on this machine
	Run: func(cmd *cobra.Command, args []string) {
		interactive := isTerminal(os.Stdin) && isTerminal(os.Stdout)
		cli.ExitOnError(runApp(newAppHost(), cmd.InOrStdin(), cmd.OutOrStdout(), interactive))
	},
	// coverage:ignore-stop
}

// appHost is what `kubetail app` asks of the machine. Each lookup is a field,
// so a test can stand in for any platform.
type appHost struct {
	goos string

	// lookPath finds a program on PATH, as exec.LookPath does.
	lookPath func(file string) (string, error)

	// installChannel names the package manager that installed the CLI.
	installChannel func() (string, error)

	// distro returns the ID and ID_LIKE ids of /etc/os-release.
	distro func() []string

	// windowsAppPath returns the app's executable in the install location
	// its MSI writes to the registry.
	windowsAppPath func() (string, error)

	// openBundle starts the macOS app with the bundle id, and fails when
	// none is installed.
	openBundle func(id string) error

	// startDetached starts the program and returns without waiting for it.
	startDetached func(path string) error

	// run runs a command with the terminal attached and waits for it.
	run func(argv []string) error

	openURL func(url string) error
}

func newAppHost() appHost { // coverage:ignore wiring of the real machine's lookups
	return appHost{
		goos:           runtime.GOOS,
		lookPath:       exec.LookPath,
		installChannel: updatecheck.InstallChannel,
		distro:         func() []string { return distroIDs(os.ReadFile("/etc/os-release")) },
		windowsAppPath: desktopWindowsAppPath,
		openBundle: func(id string) error {
			return exec.Command("open", "-b", id).Run()
		},
		startDetached: startDetached,
		run: func(argv []string) error {
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			return cmd.Run()
		},
		openURL: browser.OpenURL,
	}
}

// errAppNotInstalled is the error of `kubetail app` without a terminal to ask
// on, once it has listed the ways to install the app.
var errAppNotInstalled = errors.New("the desktop app is not installed, and there is no terminal to choose on")

// runApp starts the desktop app or, when it is not installed, lists the ways
// to install it. Interactive, it reads a choice from in and runs it; otherwise
// it returns errAppNotInstalled.
func runApp(host appHost, in io.Reader, out io.Writer, interactive bool) error {
	started, err := startDesktopApp(host)
	if err != nil {
		return err
	}
	if started {
		return nil
	}

	options := installOptions(host)
	recommended, reason := recommendInstallOption(host, options)
	fmt.Fprintln(out, "Kubetail Desktop is not installed. Install it with:")
	fmt.Fprintln(out)
	for i, option := range options {
		label := option.name
		if i == recommended {
			label += " (recommended: " + reason + ")"
		}
		fmt.Fprintf(out, "  %d) %s\n     %s\n", i+1, label, option.text())
	}
	fmt.Fprintln(out)
	if !interactive {
		return errAppNotInstalled
	}

	choice, err := readChoice(in, out, len(options), recommended)
	if err != nil {
		return err
	}
	option := options[choice]
	if option.url != "" {
		return host.openURL(option.url)
	}
	return host.run(option.argv)
}

// startDesktopApp starts the installed app and reports whether one was.
func startDesktopApp(host appHost) (bool, error) {
	switch host.goos {
	case "darwin":
		// open -b fails when no app has the id.
		return host.openBundle(desktopBundleID) == nil, nil
	case "windows":
		path, err := host.windowsAppPath()
		if err != nil {
			return false, nil
		}
		return true, host.startDetached(path)
	default:
		path, err := host.lookPath("kubetail-desktop")
		if err != nil {
			return false, nil
		}
		return true, host.startDetached(path)
	}
}

// installOption is one way to install the app: a package manager's command,
// or the release page.
type installOption struct {
	name string

	// argv is the command to run, and url the page to open instead.
	argv []string
	url  string

	// channel is the install channel, up to its colon, of a CLI the same
	// manager installed, and distro the os-release id whose own manager it is.
	channel string
	distro  string
}

// text is what the list shows for the option: its command or its page.
func (o installOption) text() string {
	if o.url != "" {
		return o.url
	}
	if len(o.argv) == 3 && o.argv[0] == "sh" && o.argv[1] == "-c" {
		return o.argv[2]
	}
	return strings.Join(o.argv, " ")
}

// packageManagers are the managers that carry the app, by OS, each listed
// when its program is on PATH. Their commands are apps/desktop/README.md's.
var packageManagers = map[string][]struct {
	program string
	option  installOption
}{
	"darwin": {
		{"port", installOption{name: "MacPorts", argv: []string{"sudo", "port", "install", "kubetail-desktop"}, channel: "macports"}},
	},
	"linux": {
		{"add-apt-repository", installOption{
			name:    "apt (Ubuntu 24.04 or newer)",
			argv:    []string{"sh", "-c", "sudo add-apt-repository ppa:kubetail/kubetail && sudo apt update && sudo apt install kubetail-desktop"},
			channel: "ppa",
			distro:  "ubuntu",
		}},
		{"yay", installOption{name: "AUR (yay)", argv: []string{"yay", "-S", "kubetail-desktop-bin"}, channel: "aur", distro: "arch"}},
		{"emerge", installOption{
			name:    "GURU (emerge)",
			argv:    []string{"sh", "-c", `ACCEPT_KEYWORDS="~$(portageq envvar ARCH)" emerge dev-util/kubetail-desktop-bin`},
			channel: "guru",
			distro:  "gentoo",
		}},
	},
	"windows": {
		{"winget", installOption{name: "WinGet", argv: []string{"winget", "install", "Kubetail.KubetailDesktop"}, channel: "winget"}},
		{"choco", installOption{name: "Chocolatey", argv: []string{"choco", "install", "kubetail-desktop"}, channel: "chocolatey"}},
	},
}

// installOptions lists the package managers on PATH that carry the app on
// this OS, then the release page, which is always listed.
func installOptions(host appHost) []installOption {
	var options []installOption
	for _, manager := range packageManagers[host.goos] {
		if _, err := host.lookPath(manager.program); err == nil {
			options = append(options, manager.option)
		}
	}
	return append(options, installOption{name: "GitHub release", url: desktopReleasesURL})
}

// recommendInstallOption returns the index of the option to recommend and
// why: the manager that installed the CLI, else the platform's usual one,
// WinGet on Windows or the distro's own on Linux, else the release page.
func recommendInstallOption(host appHost, options []installOption) (int, string) {
	if channel, err := host.installChannel(); err == nil {
		manager, _, _ := strings.Cut(channel, ":")
		for i, option := range options {
			if option.channel != "" && option.channel == manager {
				return i, option.name + " installed kubetail"
			}
		}
	}
	var distros []string
	if host.goos == "linux" {
		distros = host.distro()
	}
	for i, option := range options {
		if host.goos == "windows" && option.channel == "winget" {
			return i, "the usual package manager on Windows"
		}
		if option.distro != "" && slices.Contains(distros, option.distro) {
			return i, "the package manager of this distribution"
		}
	}
	return len(options) - 1, "no package manager here installed kubetail or is usual for this system"
}

// readChoice asks for an option's number until it reads one, and returns its
// index. An empty answer takes the recommended one.
func readChoice(in io.Reader, out io.Writer, count, recommended int) (int, error) {
	scanner := bufio.NewScanner(in)
	for {
		fmt.Fprintf(out, "Choose 1-%d [%d]: ", count, recommended+1)
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return 0, err
			}
			return 0, errors.New("no choice was made")
		}
		answer := strings.TrimSpace(scanner.Text())
		if answer == "" {
			return recommended, nil
		}
		if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= count {
			return n - 1, nil
		}
		fmt.Fprintf(out, "%q is not an option.\n", answer)
	}
}

// distroIDs returns the ID and the ID_LIKE ids of an os-release file's
// contents, or none when it could not be read.
func distroIDs(data []byte, err error) []string {
	if err != nil {
		return nil
	}
	var ids []string
	for line := range strings.Lines(string(data)) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || (key != "ID" && key != "ID_LIKE") {
			continue
		}
		ids = append(ids, strings.Fields(strings.Trim(value, `"'`))...)
	}
	return ids
}

func init() {
	rootCmd.AddCommand(appCmd)
}

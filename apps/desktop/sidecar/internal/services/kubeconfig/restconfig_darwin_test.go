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

package kubeconfig

import (
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	"k8s.io/client-go/rest"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside/outsidetest"
)

// TestMain makes the test binary the sidecar an exec plugin runs through.
func TestMain(m *testing.M) {
	if code, ok := outside.Main(os.Args); ok {
		testutil.ExitHelper(code)
	}
	os.Exit(m.Run())
}

// credential is an exec plugin's answer carrying the token the shell
// expression token expands to.
func credential(token string) string {
	return `echo '{"apiVersion":"client.authentication.k8s.io/v1","kind":"ExecCredential","status":{"token":"'` + token + `'"}}'`
}

// tokenServer is a TLS server that sends each request's bearer token on
// tokens, and answers 200.
func tokenServer(t *testing.T) (*httptest.Server, <-chan string) {
	t.Helper()
	tokens := make(chan string, 1)
	// client-go runs a user's exec plugin only for a server it reaches over TLS.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case tokens <- strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "):
		default:
		}
	}))
	t.Cleanup(srv.Close)
	return srv, tokens
}

// requestThroughPlugin writes a kubeconfig whose user runs command, with env
// as its exec env lines, and sends one request through it in the background.
func requestThroughPlugin(t *testing.T, srv *httptest.Server, command, env string) {
	t.Helper()
	restCfg, err := pluginRESTConfig(t, srv, command, env)
	require.NoError(t, err)
	client, err := rest.HTTPClientFor(restCfg)
	require.NoError(t, err)
	go func() {
		if resp, err := client.Get(srv.URL); err == nil {
			_ = resp.Body.Close()
		}
	}()
}

// pluginRESTConfig writes a kubeconfig whose user runs command, with env as
// its exec lines, and answers its REST config.
func pluginRESTConfig(t *testing.T, srv *httptest.Server, command, env string) (*rest.Config, error) {
	t.Helper()
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: %s
    certificate-authority-data: %s
users:
- name: u
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: %q
      interactiveMode: Never
%s
contexts:
- name: prod
  context:
    cluster: c
    user: u
`, srv.URL, ca, command, env), 0o600))
	svc := newServiceAt(t, path, testInterval)
	start(t, svc)
	restCfg, _, err := svc.RESTConfig("prod")
	return restCfg, err
}

// A kubeconfig's exec plugin holds none of Kubetail's privacy permissions:
// client-go starts it through the sidecar, which macOS charges it to itself.
func TestAnExecPluginIsDisclaimed(t *testing.T) {
	dir := t.TempDir()
	pidFile, release := filepath.Join(dir, "pid"), filepath.Join(dir, "release")
	require.NoError(t, unix.Mkfifo(release, 0o600))
	// Held open for reading and writing, so neither the plugin's open nor the
	// test's write waits, and its close ends the plugin's read.
	fifo, err := os.OpenFile(release, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fifo.Close() })
	plugin := filepath.Join(dir, "get-token")
	require.NoError(t, os.WriteFile(plugin, fmt.Appendf(nil, "#!/bin/sh\necho $$ > %[1]s && mv %[1]s %[2]s\nread _ < %[3]s\n%[4]s\n",
		outsidetest.ShellQuote(pidFile+".tmp"), outsidetest.ShellQuote(pidFile), outsidetest.ShellQuote(release), credential("t")), 0o700))
	srv, tokens := tokenServer(t)
	requestThroughPlugin(t, srv, plugin, "")

	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil
	}, testutil.Timeout, 10*time.Millisecond, "the plugin to start")
	assert.Equal(t, pid, outsidetest.ResponsibleFor(t, pid))

	_, err = fifo.WriteString("\n")
	require.NoError(t, err)
	assert.Equal(t, "t", testutil.Recv(t, tokens, "the plugin's token"))
}

// A bare plugin name is looked up on the sidecar's PATH, as client-go looks it
// up, and the plugin runs with the variables its exec env sets, PATH among
// them, but for KUBERNETES_EXEC_INFO, which client-go sets for each run.
func TestAnExecPluginIsLookedUpOnTheSidecarsPath(t *testing.T) {
	// It sets PATH, process state, so it is not parallel.
	ours, theirs := t.TempDir(), t.TempDir()
	answer := `case "$KUBERNETES_EXEC_INFO" in stale) info=stale ;; *ExecCredential*) info=fresh ;; *) info=none ;; esac` + "\n" + credential(`ours-$info-$PLUGIN_VAR-$PATH`)
	require.NoError(t, os.WriteFile(filepath.Join(ours, "get-token"), []byte("#!/bin/sh\n"+answer+"\n"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(theirs, "get-token"), []byte("#!/bin/sh\n"+credential("theirs")+"\n"), 0o700))
	t.Setenv("PATH", ours+":/usr/bin:/bin")
	srv, tokens := tokenServer(t)
	requestThroughPlugin(t, srv, "get-token", "      env:\n      - name: KUBERNETES_EXEC_INFO\n        value: stale\n      - name: PLUGIN_VAR\n        value: set\n      - name: PATH\n        value: "+theirs+":/usr/bin:/bin")

	assert.Equal(t, "ours-fresh-set-"+theirs+":/usr/bin:/bin", testutil.Recv(t, tokens, "the plugin's token"))
}

// A plugin the sidecar cannot find fails the config with client-go's message
// and the kubeconfig's install hint, not a failure of the sidecar.
func TestAMissingExecPluginFailsTheConfigWithItsInstallHint(t *testing.T) {
	srv, _ := tokenServer(t)
	_, err := pluginRESTConfig(t, srv, "kubetail-no-such-plugin", "      installHint: brew install it")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exec: executable kubetail-no-such-plugin not found\n\nbrew install it")
}

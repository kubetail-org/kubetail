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

package logstest

// This file runs the kubelet table against real kubelets: a kind cluster per
// Kubernetes release, a pod per row, whose container writes what a step tells it
// to, read through the raw log endpoint. Its test skips unless kindReleasesEnv
// names the releases, which make test-local-server-kubelets sets. It needs kind,
// kubectl and Docker.
//
// No test run on a change includes it: what a kubelet answers changes with
// Kubernetes and the container runtime, not with this code. Run it before a
// release of Kubetail Desktop, when Kubetail starts to support a Kubernetes
// version, and when a row is added or changed. The check-kubelet-table workflow
// runs it monthly on kind's newest release.
//
// A row a kubelet fails is a finding. If every kubelet now answers so, change the
// row, the fakes and, where it matters, the log contract (logs/README.md)
// together. If only older kubelets do, give the step a before.
//
// The rows assume containerd's default part of a long message, 16 KiB, which
// kind's nodes have. A rotation row writes 12 MB of log.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	// kindReleasesEnv names the Kubernetes releases to run on, separated by
	// spaces: kindest/node versions such as 1.29.14, or "latest" for kind's
	// default.
	kindReleasesEnv = "KUBELET_TABLE_KIND"
	// kindRowsEnv names the rows to run, by id, separated by spaces: every row
	// when empty.
	kindRowsEnv = "KUBELET_TABLE_ROWS"
	// kindConfigEnv names a kind cluster config, for a host kind's default does
	// not start on: with no /dev/kmsg, mount /dev/null there.
	kindConfigEnv = "KUBELET_TABLE_KIND_CONFIG"

	// clusterWait is how long a step waits for the cluster, and the longest one
	// command may take. The kubelet checks a log's size every 10 seconds, so a
	// rotation takes that long.
	clusterWait = time.Minute
	// clusterPoll is how often a wait reads the cluster.
	clusterPoll = 200 * time.Millisecond
	// clusterQuiet is how long a follow's body must stay as a step expects, the
	// follow open: a line still on its way would arrive within it.
	clusterQuiet = 5 * time.Second

	podImage = "busybox:1.36"
	// unpullableImage is an image no node can pull: a container set to it waits
	// to start until the test ends.
	unpullableImage = "kubelet-table.invalid/waits:1"
)

// filler is a line a rotation's filler writes, which no template holds. The
// runtime cuts the line it is writing when the log rotates, so a piece of one is a
// line too.
var filler = regexp.MustCompile(`(?m)^\S+ ~+\n`)

// Real kubelets answer every row of the kubelet table as it says, each release's
// own way where a step has a before.
func TestRealKubeletsAnswerAsTheTableSays(t *testing.T) {
	named := os.Getenv(kindReleasesEnv)
	if named == "" {
		t.Skip("set " + kindReleasesEnv + " to the Kubernetes releases to run on")
	}
	releases := strings.Fields(named)
	require.NotEmpty(t, releases, "%s names no release", kindReleasesEnv)
	rows := readKubeletTable(t).Rows
	if ids := strings.Fields(os.Getenv(kindRowsEnv)); len(ids) > 0 {
		for _, id := range ids {
			require.True(t, slices.ContainsFunc(rows, func(row tableRow) bool { return row.ID == id }), "the table has no row %q", id)
		}
		rows = slices.DeleteFunc(rows, func(row tableRow) bool { return !slices.Contains(ids, row.ID) })
	}
	for _, release := range releases {
		t.Run(release, func(t *testing.T) {
			c := newKindCluster(t, release, rows)
			for _, row := range rows {
				t.Run(row.ID, func(t *testing.T) {
					skipByHand(t, row)
					k := c.container(t, row)
					runRow(t, row, tableRun{kubelet: k, version: k.version, wait: clusterWait, quiet: clusterQuiet})
				})
			}
		})
	}
}

// command runs one of the cluster's tools and is its stdout. A failure, or a run
// past timeout, fails the test.
func command(t *testing.T, timeout time.Duration, name string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		var stderr []byte
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			stderr = exit.Stderr
		}
		t.Fatalf("%s: %v: %s", shown(name+" "+strings.Join(args, " ")), err, stderr)
	}
	return string(out)
}

// kindCluster is a kind cluster this run made, with a pod per row.
type kindCluster struct {
	kubeconfig string
	// proxyURL is the API server through kubectl proxy, so a read sees a
	// refusal's status and body.
	proxyURL string
}

// newKindCluster makes a kind cluster of a Kubernetes release with a ready pod
// per row, and deletes it when the test ends.
func newKindCluster(t *testing.T, release string, rows []tableRow) *kindCluster {
	name := fmt.Sprintf("kubelet-table-%s-%08x", strings.ReplaceAll(release, ".", "-"), rand.Uint32())
	dir := t.TempDir()
	c := &kindCluster{kubeconfig: filepath.Join(dir, "kubeconfig")}

	create := []string{"create", "cluster", "--name", name, "--kubeconfig", c.kubeconfig, "--wait", "180s"}
	if release != "latest" {
		create = append(create, "--image", "kindest/node:v"+strings.TrimPrefix(release, "v"))
	}
	if config := os.Getenv(kindConfigEnv); config != "" {
		create = append(create, "--config", config)
	}
	command(t, 10*time.Minute, "kind", create...)
	// After the create, so the cleanup deletes only a cluster this run made. A
	// create that fails deletes what it made itself.
	t.Cleanup(func() {
		out, err := exec.Command("kind", "delete", "cluster", "--name", name, "--kubeconfig", c.kubeconfig).CombinedOutput()
		if err != nil {
			t.Errorf("kind cluster %s is left; delete it by hand: %v: %s", name, err, out)
		}
	})

	var pods []any
	for _, row := range rows {
		if row.ByHand == "" {
			pods = append(pods, podManifest(row.ID))
		}
	}
	manifest, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": pods})
	require.NoError(t, err)
	path := filepath.Join(dir, "pods.json")
	require.NoError(t, os.WriteFile(path, manifest, 0o600))
	c.kubectl(t, "create", "namespace", tableNamespace)
	c.kubectl(t, "apply", "-f", path)
	command(t, 5*time.Minute, "kubectl", "--kubeconfig", c.kubeconfig, "wait", "--for=condition=Ready", "pod", "--all", "-n", tableNamespace, "--timeout=240s")

	c.startProxy(t)
	return c
}

// podManifest is a row's pod: a container that writes nothing of its own, and
// restarts when its shell ends.
func podManifest(name string) map[string]any {
	return map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"name": name, "namespace": tableNamespace},
		"spec": map[string]any{
			"terminationGracePeriodSeconds": 1,
			"containers": []any{map[string]any{
				"name":    "app",
				"image":   podImage,
				"command": []string{"sh", "-c", "trap 'exit 0' TERM; while true; do sleep 1; done"},
			}},
		},
	}
}

func (c *kindCluster) kubectl(t *testing.T, args ...string) string {
	t.Helper()
	return command(t, clusterWait, "kubectl", append([]string{"--kubeconfig", c.kubeconfig}, args...)...)
}

// startProxy starts kubectl proxy on a port of its own, and stops it when the
// test ends.
func (c *kindCluster) startProxy(t *testing.T) {
	cmd := exec.Command("kubectl", "--kubeconfig", c.kubeconfig, "proxy", "--port=0")
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	first := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		first <- line
	}()
	// Wait closes the pipe, which ends the read even if something kubectl started
	// still holds its other end.
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		<-first
	})
	select {
	case line := <-first:
		first <- line
		addr, ok := strings.CutPrefix(strings.TrimSpace(line), "Starting to serve on ")
		require.True(t, ok, "kubectl proxy said %q", line)
		c.proxyURL = "http://" + addr
	case <-time.After(clusterWait):
		t.Fatalf("kubectl proxy said nothing within %v", clusterWait)
	}
}

// podState is what a row reads of its pod.
type podState struct {
	Metadata struct {
		UID string `json:"uid"`
	} `json:"metadata"`
	Spec struct {
		NodeName string `json:"nodeName"`
	} `json:"spec"`
	Status struct {
		// The pod has one container, app.
		ContainerStatuses []struct {
			RestartCount int  `json:"restartCount"`
			Ready        bool `json:"ready"`
			State        struct {
				Waiting *struct{} `json:"waiting"`
			} `json:"state"`
			LastState struct {
				Terminated *struct {
					ContainerID string `json:"containerID"`
				} `json:"terminated"`
			} `json:"lastState"`
		} `json:"containerStatuses"`
	} `json:"status"`
}

// kindContainer is the container of a row's pod on a kind cluster.
type kindContainer struct {
	c      *kindCluster
	pod    string
	logURL string
	// version is the version of the kubelet on the pod's node.
	version version
	// open is the character stdout's unfinished message ends with, which a
	// rotation's filler goes on with, or "" when stdout ends at a line's end.
	open string
	// rotated is whether the log was rotated, so it may hold the filler's lines.
	// Only then are they dropped, so an empty log line is never dropped by accident.
	rotated bool
	// sizeBeforeWrite is how long the log was before the last write.
	sizeBeforeWrite int
}

// container is row's container, on the kubelet of its pod's node.
func (c *kindCluster) container(t *testing.T, row tableRow) *kindContainer {
	k := &kindContainer{c: c, pod: row.ID, logURL: c.proxyURL + tableLogPath(row)}
	node := k.state(t).Spec.NodeName
	v, err := parseVersion(c.kubectl(t, "get", "node", node, "-o", "jsonpath={.status.nodeInfo.kubeletVersion}"))
	require.NoError(t, err)
	k.version = v
	return k
}

func (k *kindContainer) state(t *testing.T) podState {
	t.Helper()
	var st podState
	out := k.c.kubectl(t, "get", "pod", "-n", tableNamespace, k.pod, "-o", "json")
	require.NoError(t, json.Unmarshal([]byte(out), &st))
	require.Len(t, st.Status.ContainerStatuses, 1)
	return st
}

// sh runs command in the container's sh, which reads args as $1 on. An argument,
// unlike exec's stdin, cannot be lost when exec closes it early.
func (k *kindContainer) sh(t *testing.T, command string, args ...string) {
	t.Helper()
	k.c.kubectl(t, append([]string{"exec", "-n", tableNamespace, k.pod, "-c", "app", "--", "sh", "-c", command, "sh"}, args...)...)
}

// log is the body of a read that must succeed: one that observes the log rather
// than checks a step.
func (k *kindContainer) log(t *testing.T, params ...string) string {
	t.Helper()
	q := url.Values{"container": {"app"}}
	for i := 0; i < len(params); i += 2 {
		q.Set(params[i], params[i+1])
	}
	status, body := getLog(t, k.logURL, q)
	require.Equal(t, http.StatusOK, status, "a read with %v answered %s", q, shown(body))
	return body
}

// size is how many bytes of messages the log holds.
func (k *kindContainer) size(t *testing.T) int { return len(k.log(t)) }

func (k *kindContainer) waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	waitFor(t, clusterWait, clusterPoll, check, func() string { return what })
}

// write writes text, and waits until the log shows what of it the runtime does
// not hold back. So a read after it is checked once: a kubelet that answers
// otherwise even once fails.
func (k *kindContainer) write(t *testing.T, stream, text string) {
	fd := "1"
	if stream == "stderr" {
		fd = "2"
	}
	before := k.size(t)
	k.sh(t, `printf %s "$1" > /proc/1/fd/`+fd, text)
	if lines, ok := strings.CutSuffix(text, "\n"); ok {
		// A rotation's filler can still be arriving, and grow the log, so the wait
		// is for the write's own last line too. A read without times joins a
		// message's parts on every kubelet, wherever they split.
		last := lines[strings.LastIndexByte(lines, '\n')+1:]
		last = last[max(len(last)-64, 0):] + "\n"
		k.waitFor(t, "the log to end with the write's last line", func() bool {
			log := k.log(t)
			return len(log) >= before+len(text) && strings.HasSuffix(log, last)
		})
	} else {
		// The runtime holds back up to a part of a message it has yet to finish.
		shows := max(len(text)-defaultPart, 0)
		k.waitFor(t, "the runtime to write all but the last 16 KiB of the write", func() bool {
			return k.size(t) >= before+shows
		})
	}
	k.sizeBeforeWrite = before
	if fd == "1" {
		k.open = ""
		if !strings.HasSuffix(text, "\n") {
			k.open = text[len(text)-1:]
		}
	}
}

// nextSecond waits until the node's clock is past the second of the last record
// the runtime wrote, so what is written next is stamped in a later second.
func (k *kindContainer) nextSecond(t *testing.T) {
	// The runtime writes the file after the write returns.
	k.waitFor(t, "the runtime to write the last write", func() bool { return k.size(t) > k.sizeBeforeWrite })
	stamp, _, _ := strings.Cut(k.log(t, "timestamps", "true", "tailLines", "1"), " ")
	last, err := time.Parse(time.RFC3339Nano, stamp)
	require.NoError(t, err, "the last line starts with no time")
	// The container reads the node's clock, which the runtime stamps with.
	k.sh(t, `while [ "$(date +%s)" -le "$1" ]; do sleep 0.1; done`, strconv.FormatInt(last.Unix(), 10))
}

// rotate writes past the kubelet's size limit, 10 MiB by default, and waits for
// the rotation. Inside a message the filler is more of it, else lines of its own.
func (k *kindContainer) rotate(t *testing.T) {
	// The runtime writes the file after the write returns.
	k.waitFor(t, "a line in the log to rotate", func() bool { return k.firstLine(t) != "" })
	before := k.firstLine(t)
	if k.open != "" {
		k.sh(t, `head -c 12000000 /dev/zero | tr '\0' "$1" > /proc/1/fd/1`, k.open)
	} else {
		k.sh(t, "yes '"+strings.Repeat("~", 100)+"' | head -n 120000 > /proc/1/fd/1")
	}
	k.rotated = true
	k.waitFor(t, "the kubelet to rotate the log", func() bool { return k.firstLine(t) != before })
	// The kubelet renames the file before the runtime reopens it: write until a
	// write reaches the new file.
	k.waitFor(t, "the runtime to reopen the log", func() bool {
		if k.open != "" {
			size := k.size(t)
			k.sh(t, `printf %s "$1" > /proc/1/fd/1`, strings.Repeat(k.open, 40000))
			return k.size(t) > size
		}
		k.sh(t, "echo '~' > /proc/1/fd/1")
		return k.log(t, "tailLines", "1") == "~\n"
	})
}

// firstLine is the current file's first line, or as much of it as 64 bytes hold.
func (k *kindContainer) firstLine(t *testing.T) string {
	line, _, _ := strings.Cut(k.log(t, "timestamps", "true", "limitBytes", "64"), "\n")
	return line
}

func (k *kindContainer) restart(t *testing.T) {
	count := k.state(t).Status.ContainerStatuses[0].RestartCount
	k.sh(t, "kill 1")
	k.waitFor(t, "the container to restart", func() bool {
		st := k.state(t).Status.ContainerStatuses[0]
		return st.RestartCount == count+1 && st.Ready
	})
	k.open = ""
}

// wait sets the container's image to one no node can pull, so the kubelet ends the
// instance and holds the container waiting, and waits until the pod's status says
// so. The kubelet serves the same log whatever the container waits for: it reads
// the last terminated instance's log before it looks at why the container waits.
func (k *kindContainer) wait(t *testing.T) {
	k.c.kubectl(t, "set", "image", "-n", tableNamespace, "pod/"+k.pod, "app="+unpullableImage)
	k.waitFor(t, "the container to wait to start again", func() bool {
		st := k.state(t).Status.ContainerStatuses[0]
		return st.State.Waiting != nil && st.LastState.Terminated != nil && st.LastState.Terminated.ContainerID != ""
	})
	k.open = ""
}

// losePrevious deletes the previous instance's log file from the node, which is
// a Docker container named for it.
func (k *kindContainer) losePrevious(t *testing.T) {
	st := k.state(t)
	previous := strconv.Itoa(st.Status.ContainerStatuses[0].RestartCount - 1)
	path := "/var/log/pods/" + tableNamespace + "_" + k.pod + "_" + st.Metadata.UID + "/app/" + previous + ".log"
	command(t, clusterWait, "docker", "exec", st.Spec.NodeName, "rm", path)
}

func (k *kindContainer) read(t *testing.T, q url.Values) (int, string) {
	status, body := getLog(t, k.logURL, q)
	if status != http.StatusOK {
		return status, statusMessage(t, body)
	}
	return status, k.withoutFiller(body)
}

func (k *kindContainer) follow(t *testing.T, q url.Values) *followBody {
	f := followLog(t, k.logURL, q)
	f.clean = k.withoutFiller
	return f
}

// withoutFiller is text with the lines of a rotation's filler dropped, if the
// log rotated.
func (k *kindContainer) withoutFiller(text string) string {
	if !k.rotated {
		return text
	}
	return filler.ReplaceAllString(text, "")
}

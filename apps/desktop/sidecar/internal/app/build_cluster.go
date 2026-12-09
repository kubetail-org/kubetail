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

package app

import (
	"context"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/lifecycle"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/kubeconfig"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/logs"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/poke"
)

// buildCluster builds the poke bus, the kubeconfig reader, the cluster service
// and the logs service over it.
func (b *builder) buildCluster(context.Context) error {
	rt := b.rt

	// Shared cross-subsystem poke bus (wall-clock gap detector + host pokes via
	// gRPC PokeService); see docs/adr/2026-08-09-poke-resync-fanout.md.
	rt.Poke = poke.New()
	rt.add("poke service", lifecycle.StartFunc(rt.Poke.Start))

	// One reader of the user's kubeconfig, shared by everything that resolves a
	// context. Closing it ends every subscription, so it is the app's alone.
	rt.Kubeconfig = kubeconfig.New(b.cfg.KubeconfigPath, rt.Poke)
	rt.add("kubeconfig service", rt.Kubeconfig)

	var err error
	rt.Cluster, err = cluster.New(rt.DB, b.paths.Cluster, rt.Kubeconfig, rt.Poke, cluster.WithFaults(b.cfg.Faults))
	if err != nil {
		return err
	}
	rt.add("cluster service", rt.Cluster)

	// The edge back: the cluster service's cache pass clears and removes a cache's log
	// file through the logs service, which closes first and still deletes after that.
	rt.Logs = logs.New(rt.Cluster, b.paths.LogsDir, logstore.DefaultRetention)
	rt.add("logs service", lifecycle.CloseFunc(rt.Logs.Close))
	rt.Cluster.SetCacheFiles(rt.Logs)
	return nil
}

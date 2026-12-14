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

package grpcserver

import (
	"context"
	"net/http"
	"sync"
	"time"

	"google.golang.org/grpc"
)

// streamWriteGrace is how long a streaming RPC may go on writing once streamsCtx
// ends: a stream that ends cleanly flushes its trailers well within it.
const streamWriteGrace = time.Second

// NewHandler serves srv's RPCs on the HTTP/2 streams net/http hands it. Once
// streamsCtx ends, a streaming RPC still writing streamWriteGrace later has its
// stream reset. A client that withholds flow-control credit otherwise holds the
// handler in a write that no context ends, and the stop waits on it. A unary
// RPC keeps the stop's whole request grace. It reads srv's methods once, so
// register every service first.
func NewHandler(streamsCtx context.Context, srv *grpc.Server) http.Handler {
	return newHandler(streamsCtx, srv, streamWriteGrace)
}

func newHandler(streamsCtx context.Context, srv *grpc.Server, writeGrace time.Duration) http.Handler {
	streams := streamingMethods(srv)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !streams[r.URL.Path] {
			srv.ServeHTTP(w, r)
			return
		}
		// The deadline must not be set once ServeHTTP has returned: net/http
		// releases w then, and stopping the AfterFunc does not wait for it.
		var mu sync.Mutex
		served := false
		stop := context.AfterFunc(streamsCtx, func() {
			mu.Lock()
			defer mu.Unlock()
			if !served {
				// Passing the deadline resets the stream, which fails the blocked
				// write and cancels r's context, so the method handler returns.
				_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeGrace))
			}
		})
		defer func() {
			mu.Lock()
			served = true
			mu.Unlock()
			stop()
		}()
		srv.ServeHTTP(w, r)
	})
}

// streamingMethods is the path of each of srv's streaming methods.
func streamingMethods(srv *grpc.Server) map[string]bool {
	paths := make(map[string]bool)
	for service, info := range srv.GetServiceInfo() {
		for _, m := range info.Methods {
			if m.IsClientStream || m.IsServerStream {
				paths["/"+service+"/"+m.Name] = true
			}
		}
	}
	return paths
}

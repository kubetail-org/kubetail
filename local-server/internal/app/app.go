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

// Package app is Local-Server's composition root and lifecycle owner. It builds
// every service into one Runtime, wires the GraphQL and gRPC servers over it,
// and multiplexes them onto one handler served as HTTP/1.1 and h2c.
// main() stays thin: it binds the listener and drives the shutdown surface this
// package exposes — CancelStreams, CloseRequests, WaitRequests, Close.
package app

import (
	"context"
	"net/http"

	"google.golang.org/grpc"

	"github.com/kubetail-org/kubetail/local-server/graph"
	grpcserver "github.com/kubetail-org/kubetail/local-server/grpc"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/lifecycle"
)

// App owns the composed Local-Server: one handler fronting the GraphQL and gRPC
// servers, over the services in its runtime. It is an http.Handler; main() mounts it on
// the listener with an http.Server speaking Protocols.
type App struct {
	rt            *Runtime
	handler       http.Handler
	grpcServer    *grpc.Server
	cancelStreams context.CancelFunc
	requests      *requests
}

// New builds the runtime and the GraphQL and gRPC servers over it, which share
// one h2c socket. ctx is startup's: once it has ended, New stops and answers its
// error. It must last as long as the App: the first prompt reads
// bash's version under it.
func New(ctx context.Context, cfg Config) (*App, error) {
	rt, err := build(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// Outlives every request: it ends the long-lived streams, at shutdown.
	streamsCtx, cancelStreams := context.WithCancel(context.Background())
	graphqlServer := graph.NewServer(streamsCtx, rt.resolver())
	grpcServer := grpcserver.NewServer(streamsCtx, rt.KubetailCloud, rt.Poke, rt.Notifications)

	reqs := newRequests()
	return &App{
		rt:            rt,
		handler:       reqs.wrap(newHandler(graphqlServer, grpcserver.NewHandler(streamsCtx, grpcServer))),
		grpcServer:    grpcServer,
		cancelStreams: cancelStreams,
		requests:      reqs,
	}, nil
}

// ServeHTTP implements http.Handler, dispatching between GraphQL and gRPC.
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.handler.ServeHTTP(w, r)
}

// Start launches the services' background loops. ctx bounds startup only; the
// returned stop func accepts a drain-deadline context, blocks until all
// background work finishes, and must be called before Close.
func (a *App) Start(ctx context.Context) (func(context.Context) error, error) {
	return lifecycle.StartAll(ctx, a.rt.parts)
}

// CancelStreams ends both transports' long-lived streams cleanly — gRPC streaming
// handlers return (OK trailers flush) and SSE subscriptions flush their terminal
// frame. Register it with http.Server.RegisterOnShutdown, which runs it once the
// listeners are closed, so a client cannot reopen a stream in between.
func (a *App) CancelStreams() {
	a.cancelStreams()
}

// CloseRequests refuses every later request with a 503 and cancels every request
// still running.
func (a *App) CloseRequests() {
	a.requests.close()
}

// WaitRequests returns once every request's handler has, then stops the gRPC
// server, which waits for its method handlers. Call it after CloseRequests, and
// before the stop func, which stops the services under them.
func (a *App) WaitRequests() {
	a.requests.wait()
	a.grpcServer.Stop()
}

// Close releases OS resources after the stop func returns. The gRPC server goes
// first, outside the composed parts.
func (a *App) Close() error {
	a.grpcServer.Stop()
	return a.rt.Close()
}

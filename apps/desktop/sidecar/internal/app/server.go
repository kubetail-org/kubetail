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
	"net/http"

	grpcserver "github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc"
)

// newHandler is the one handler GraphQL and gRPC share a socket through:
// HTTP/2 application/grpc goes to the gRPC server, everything else to the mux.
// See docs/adr/2026-10-26-single-socket-h2c-from-the-standard-library.md.
func newHandler(graphqlServer, grpcHandler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/graphql", graphqlServer)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if grpcserver.IsGRPCRequest(r) {
			grpcHandler.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Protocols is what the http.Server mounting an App speaks: HTTP/1.1 for
// GraphQL, and unencrypted HTTP/2 with prior knowledge for gRPC.
func Protocols() *http.Protocols {
	var p http.Protocols
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	return &p
}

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
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc/authpb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors"
)

// signedOutAuth is an AuthConnector whose watch delivers one signed-out state
// and then holds.
type signedOutAuth struct{}

func (signedOutAuth) WatchState() (<-chan connectors.State, func()) {
	ch := make(chan connectors.State, 1)
	ch <- connectors.State{Phase: connectors.SignedOut}
	return ch, func() {}
}

func (signedOutAuth) Connect(context.Context) error    { return nil }
func (signedOutAuth) Disconnect(context.Context) error { return nil }

// gatedAuth is signedOutAuth whose Connect closes entered, then returns once
// release closes.
type gatedAuth struct {
	signedOutAuth
	entered, release chan struct{}
}

func (a gatedAuth) Connect(context.Context) error {
	close(a.entered)
	<-a.release
	return nil
}

// serveHandler serves h over h2c on a loopback port, calling cancelStreams at
// its Shutdown as main does, and returns the server and its address.
func serveHandler(t *testing.T, h http.Handler, cancelStreams func()) (*http.Server, string) {
	t.Helper()
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: h, Protocols: &protocols}
	srv.RegisterOnShutdown(cancelStreams)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return srv, ln.Addr().String()
}

// awaitFrame reads fr until a frame of type F arrives.
func awaitFrame[F http2.Frame](t *testing.T, fr *http2.Framer, what string) {
	t.Helper()
	for {
		f, err := fr.ReadFrame()
		require.NoError(t, err, "waiting for %s", what)
		if _, ok := f.(F); ok {
			return
		}
	}
}

// A stream whose client grants no flow-control credit ends once streamsCtx
// does, and so does the HTTP server's Shutdown, without waiting out its context.
func TestNewHandler_EndsAStreamWhoseClientWithholdsCredit(t *testing.T) {
	streamsCtx, cancelStreams := context.WithCancel(context.Background())
	defer cancelStreams()
	grpcSrv := NewServer(streamsCtx, signedOutAuth{}, nil, nil)
	t.Cleanup(grpcSrv.Stop)
	served := make(chan struct{})
	h := newHandler(streamsCtx, grpcSrv, 10*time.Millisecond)
	srv, addr := serveHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(served)
		h.ServeHTTP(w, r)
	}), cancelStreams)

	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	// The failsafe for the frame reads below.
	require.NoError(t, conn.SetDeadline(time.Now().Add(testutil.Timeout)))
	_, err = conn.Write([]byte(http2.ClientPreface))
	require.NoError(t, err)
	fr := http2.NewFramer(conn, conn)
	// A zero initial window: the server may send no DATA on any stream.
	require.NoError(t, fr.WriteSettings(http2.Setting{ID: http2.SettingInitialWindowSize, Val: 0}))
	var block bytes.Buffer
	enc := hpack.NewEncoder(&block)
	for _, f := range [][2]string{
		{":method", "POST"},
		{":scheme", "http"},
		{":authority", addr},
		{":path", authpb.AuthService_AuthStateWatch_FullMethodName},
		{"content-type", "application/grpc"},
		{"te", "trailers"},
	} {
		require.NoError(t, enc.WriteField(hpack.HeaderField{Name: f[0], Value: f[1]}))
	}
	require.NoError(t, fr.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, BlockFragment: block.Bytes(), EndHeaders: true}))
	// An empty AuthStateWatchRequest, in gRPC's length-prefixed framing.
	require.NoError(t, fr.WriteData(1, true, []byte{0, 0, 0, 0, 0}))

	// The response headers precede the first message, whose DATA the zero
	// window then holds back.
	awaitFrame[*http2.HeadersFrame](t, fr, "the response headers")

	shutdown := make(chan error, 1)
	go func() { shutdown <- srv.Shutdown(context.Background()) }()
	awaitFrame[*http2.RSTStreamFrame](t, fr, "the stream to be reset")
	testutil.Wait(t, served, "the handler to return")
	// As a client does once its last stream is gone; net/http's Shutdown
	// otherwise waits a second for it.
	require.NoError(t, conn.Close())
	require.NoError(t, testutil.Recv(t, shutdown, "Shutdown to return"))
}

// A stream whose client reads it still ends with OK once streamsCtx ends.
func TestNewHandler_EndsAReadStreamCleanly(t *testing.T) {
	streamsCtx, cancelStreams := context.WithCancel(context.Background())
	defer cancelStreams()
	grpcSrv := NewServer(streamsCtx, signedOutAuth{}, nil, nil)
	t.Cleanup(grpcSrv.Stop)
	_, addr := serveHandler(t, NewHandler(streamsCtx, grpcSrv), cancelStreams)
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout)
	defer cancel()
	stream, err := authpb.NewAuthServiceClient(conn).AuthStateWatch(ctx, &authpb.AuthStateWatchRequest{})
	require.NoError(t, err)
	_, err = stream.Recv()
	require.NoError(t, err)

	cancelStreams()
	_, err = stream.Recv()
	require.ErrorIs(t, err, io.EOF)
}

// A unary RPC in flight when streamsCtx ends is not held to the streams' write
// grace: it still answers once it finishes.
func TestNewHandler_LetsAUnaryRPCOutlastTheWriteGrace(t *testing.T) {
	streamsCtx, cancelStreams := context.WithCancel(context.Background())
	defer cancelStreams()
	auth := gatedAuth{entered: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(auth.release) })
	grpcSrv := NewServer(streamsCtx, auth, nil, nil)
	t.Cleanup(grpcSrv.Stop)
	t.Cleanup(release) // before Stop, which waits for Connect
	_, addr := serveHandler(t, newHandler(streamsCtx, grpcSrv, time.Millisecond), cancelStreams)
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout)
	defer cancel()
	called := make(chan error, 1)
	go func() {
		_, err := authpb.NewAuthServiceClient(conn).StartLogin(ctx, &authpb.StartLoginRequest{})
		called <- err
	}()
	testutil.Wait(t, auth.entered, "StartLogin to start")

	cancelStreams()
	// A negative assertion, which also lets the write grace pass: StartLogin
	// still waits on Connect.
	testutil.NoRecv(t, called, 50*time.Millisecond, "StartLogin before Connect returns")
	release()
	require.NoError(t, testutil.Recv(t, called, "StartLogin to return"))
}

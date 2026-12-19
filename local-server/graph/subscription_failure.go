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

package graph

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/99designs/gqlgen/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// subscriptionFailure is one operation's terminal-reason slot. streamed is set once a
// response has passed InterceptResponse. cancel, set for a subscription alone, ends
// the operation's context, after which gqlgen calls no interceptor again.
type subscriptionFailure struct {
	err      atomic.Pointer[error]
	streamed atomic.Bool
	cancel   context.CancelFunc
}

type subscriptionFailureKey struct{}

// sseRequestKey marks the context of a request on the SSE transport, which carries
// the subscriptions.
type sseRequestKey struct{}

// subscriptionFailedExtension marks the terminal frame on the wire, and its value says
// how the subscription failed. The client keys on it to tell a dead watch from a live
// frame whose field errored; keep the three in step with
// src/lib/graphql/subscribe-exchange.ts.
const (
	subscriptionFailedExtension = "subscriptionFailed"
	// The resolver returned an error, so no stream opened.
	subscriptionFailedOnOpen = "open"
	// The stream opened and its source died.
	subscriptionFailedInStream = "stream"
)

// subscriptionStream is ptrSubscription over a failable watch: the same pointer mapping, plus the
// source's terminal reason filed where InterceptResponse will find it. Every resolver
// over a watch with an Err must go through here — a bare ptrSubscription would drop the
// reason and the failure would reach the client as a graceful end.
//
// The reason is filed from mapSubscription's teardown hook, which runs before the returned
// channel closes; that ordering is the contract, since it is the close that sends
// gqlgen looking for it.
func subscriptionStream[T any](ctx context.Context, frames <-chan T, err func() error) <-chan *T {
	return mapSubscription(ctx, frames, func() { recordSubscriptionFailure(ctx, err()) }, func(v T) *T { return &v })
}

// recordSubscriptionFailure files err against the running operation, keeping the FIRST one:
// a document may open several watches, and the one that died first explains the rest.
// A nil err (clean teardown, cancelled ctx) is not a failure and files nothing.
func recordSubscriptionFailure(ctx context.Context, err error) {
	if err == nil {
		return
	}
	if f, ok := ctx.Value(subscriptionFailureKey{}).(*subscriptionFailure); ok {
		f.err.CompareAndSwap(nil, &err)
	}
}

// SubscriptionFailureExtension turns a subscription whose source died into a GraphQL error
// on the wire. Without it a broken watch is indistinguishable from a graceful end —
// the stream closes either way and the webview reconnects silently, so a permanently
// broken watch is an invisible retry loop with nothing shown to the user.
//
// It takes two halves because a resolver and the frames it feeds never share a
// response context, and gqlgen builds each subscription frame as data alone: by the
// time the reason exists there is no frame left to attach it to. InterceptOperation
// hangs the slot on the operation ctx — which gqlgen threads into both the resolvers
// and every later frame — and InterceptResponse claims it once the stream is spent,
// emitting one final errors-only response ahead of the transport's completion.
//
// A subscription gqlgen cannot open — an argument it cannot coerce, a resolver that
// returns an error — never has a stream: gqlgen answers with one errors-only response
// that bypasses InterceptResponse. InterceptOperation marks the response that did.
//
// A collection watch frame whose item went null is never sent: an `Added` or
// `Modified` always carries its item. InterceptResponse sends the frame's errors
// in its place, marked as a failed stream, and ends the subscription while its
// source is still open, cancelling the operation so the source tears down.
//
// A request gqlgen rejects before it dispatches — variables that fail validation, a
// document that does not parse — never reaches InterceptOperation, so it has no slot.
// InterceptResponse marks its error when it came over SSE, unless gqlgen had already
// found the operation to be a query or a mutation.
type SubscriptionFailureExtension struct{}

// gqlgen dispatches these two by runtime type switch, so a signature drift would
// silently degrade the extension to a no-op rather than fail the build.
var (
	_ graphql.OperationInterceptor = SubscriptionFailureExtension{}
	_ graphql.ResponseInterceptor  = SubscriptionFailureExtension{}
)

func (SubscriptionFailureExtension) ExtensionName() string { return "SubscriptionFailure" }

func (SubscriptionFailureExtension) Validate(graphql.ExecutableSchema) error { return nil }

func (SubscriptionFailureExtension) InterceptOperation(ctx context.Context, next graphql.OperationHandler) graphql.ResponseHandler {
	f := &subscriptionFailure{}
	if graphql.GetOperationContext(ctx).Operation.Operation != ast.Subscription {
		return next(context.WithValue(ctx, subscriptionFailureKey{}, f))
	}
	ctx, f.cancel = context.WithCancel(ctx)
	responses := next(context.WithValue(ctx, subscriptionFailureKey{}, f))
	return func(ctx context.Context) *graphql.Response {
		resp := responses(ctx)
		if resp == nil || f.streamed.Load() {
			return resp
		}
		// A request cancelled while its subscription was opening is a teardown, not
		// a refusal: it ends with no frame, as a cancelled stream does.
		if ctx.Err() != nil {
			return nil
		}
		markSubscriptionFailed(resp, subscriptionFailedOnOpen)
		return resp
	}
}

func (SubscriptionFailureExtension) InterceptResponse(ctx context.Context, next graphql.ResponseHandler) *graphql.Response {
	f, ok := ctx.Value(subscriptionFailureKey{}).(*subscriptionFailure)
	if ok {
		f.streamed.Store(true)
	}
	if resp := next(ctx); resp != nil {
		// No slot: gqlgen rejected the request before it dispatched.
		if !ok && rejectedSubscription(ctx) {
			markSubscriptionFailed(resp, subscriptionFailedOnOpen)
		}
		if ok && f.cancel != nil && len(resp.Errors) > 0 && itemWentNull(graphql.GetOperationContext(ctx), resp.Errors) {
			f.cancel()
			failed := &graphql.Response{Errors: resp.Errors}
			markSubscriptionFailed(failed, subscriptionFailedInStream)
			return failed
		}
		return resp
	}
	// nil means the stream is over. Queries and mutations reach here too, having
	// filed nothing, and fall straight through.
	if !ok {
		return nil
	}
	// Swap, not Load: emitted once, so the next poll returns nil and the
	// subscription actually ends instead of looping on the same reason.
	p := f.err.Swap(nil)
	if p == nil {
		return nil
	}
	err := *p
	// AddError runs the reason through the server's error presenter — the one seam
	// where it gets logged.
	graphql.AddError(ctx, err)
	resp := &graphql.Response{Errors: graphql.GetErrors(ctx)}
	markSubscriptionFailed(resp, subscriptionFailedInStream)
	return resp
}

// itemWentNull reports whether one of errs nulled a collection watch frame's
// item. An error nulls its nearest nullable ancestor, so the item went null when
// the error's path runs through the item and no position below it is nullable.
// gqlgen roots a frame's error paths below the subscription's one root field,
// and a path holds response keys, so it is read against the operation's
// selection.
func itemWentNull(oc *graphql.OperationContext, errs gqlerror.List) bool {
	roots := graphql.CollectFields(oc, oc.Operation.SelectionSet, nil)
	if len(roots) != 1 || !isCollectionWatchFrame(roots[0].Definition.Type.Name()) {
		return false
	}
	for _, err := range errs {
		if len(err.Path) > 0 && pathStaysNonNull(oc, roots[0].Selections, err.Path) {
			return true
		}
	}
	return false
}

// isCollectionWatchFrame reports whether the schema type name is a collection
// watch's frame.
func isCollectionWatchFrame(name string) bool {
	return strings.HasSuffix(name, "CollectionWatchFrame")
}

// pathStaysNonNull reports whether path, starting at a frame's item, names the
// item and then only non-null positions.
func pathStaysNonNull(oc *graphql.OperationContext, set ast.SelectionSet, path ast.Path) bool {
	var typ *ast.Type
	for i, el := range path {
		switch el := el.(type) {
		case ast.PathName:
			f := selectedField(oc, set, string(el))
			if f == nil {
				return false
			}
			typ, set = f.Definition.Type, f.Selections
			// The item is the frame's one field of an object type; an error on
			// the frame's other fields nulls that field alone.
			if i == 0 && !isComposite(typ.Name()) {
				return false
			}
		case ast.PathIndex:
			if typ == nil || typ.Elem == nil { // coverage:ignore gqlgen's error paths index only lists
				return false
			}
			typ = typ.Elem
		}
		if i > 0 && !typ.NonNull {
			return false
		}
	}
	return true
}

// selectedField is the field whose response key is key in set, fragments
// included.
func selectedField(oc *graphql.OperationContext, set ast.SelectionSet, key string) *graphql.CollectedField {
	for _, f := range graphql.CollectFields(oc, set, nil) {
		if f.Alias == key {
			return &f
		}
	}
	return nil
}

// isComposite reports whether the schema type name has fields of its own.
func isComposite(name string) bool {
	def := parsedSchema.Types[name]
	return def != nil && (def.Kind == ast.Object || def.Kind == ast.Union || def.Kind == ast.Interface)
}

// rejectedSubscription reports whether a request rejected before dispatch was a
// subscription's: it came over SSE, and gqlgen had not found it to be another kind.
func rejectedSubscription(ctx context.Context) bool {
	if _, sse := ctx.Value(sseRequestKey{}).(bool); !sse {
		return false
	}
	if !graphql.HasOperationContext(ctx) {
		return true
	}
	op := graphql.GetOperationContext(ctx).Operation
	return op == nil || op.Operation == ast.Subscription
}

// markSubscriptionFailed marks resp explicitly. A client cannot infer "the watch died"
// from shape alone: a non-null field erroring nulls its parent, so an ordinary frame
// carrying a field error looks identical.
func markSubscriptionFailed(resp *graphql.Response, how string) {
	if resp.Extensions == nil {
		resp.Extensions = map[string]any{}
	}
	resp.Extensions[subscriptionFailedExtension] = how
}

# Kubetail Shared Go Libraries

The Go packages that `cli`, `dashboard` and `cluster/api` import. No binary ships from here. Among them:

* `k8shelpers`: Kubernetes clients for each environment, and the namespace allow-list
* `logs`: log streams, read from the Kubernetes API or from the Cluster Agents
* `clusteragentpb`: the Go code generated from the gRPC contract in [`cluster/agent/proto`](../../cluster/agent/proto)
* `grpchelpers`: forwards the caller's identity to the Cluster Agent
* `helm`: the Helm client behind `kubetail cluster`
* `graphql/errors`: the errors the GraphQL servers return

## Generate

`go generate ./...` runs `protoc` to regenerate `clusteragentpb`, and `testpb`, which backs the Go tests. The `protoc` and plugin versions are pinned; [`cluster/agent/CLAUDE.md`](../../cluster/agent/CLAUDE.md#the-grpc-contract) says how to match them.

## Checks

[The root guide's *Go modules › Checks*](../../CLAUDE.md#checks) holds the commands every Go module shares.

While working, from the repo root:

```sh
make vet-libs test-libs          # what the change reaches in this module
make test-cli test-cluster-api   # what it reaches in the modules that import this one
```

Before you push, from the repo root:

```sh
make lint-libs vet-libs test-libs cover-libs   # only this module's own tests count toward its coverage
make test-cli test-cluster-api                 # the modules that import this one
```

CI also runs `make staticcheck-libs`.


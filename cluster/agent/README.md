# Kubetail Rust Packages

Workspace that contains the Rust packages used by Kubetail

## Overview

This workspace contains the following modules:

* [cluster_agent](cluster_agent) - Kubetail Cluster Agent
* [rgkl](rgkl) - RipGrep for Kubernetes Logs (RGKL)
* [types](types) - gRPC types generated from [`proto/`](proto)

Please view the README in each directory for more details. 

## Checks

In `cluster/agent/`.

While working:

```sh
make vet-cluster-agent test-cluster-agent   # from the repo root, when the crate or proto/ changed
cargo fmt --all
cargo test -p rgkl                          # one crate, by name; `cargo test -p cluster_agent auth` filters its tests
```

After editing `proto/cluster_agent.proto`:

```sh
make generate                                              # from the repo root: regenerates the Go client
make vet-libs test-libs vet-cluster-api test-cluster-api   # from the repo root: the client, and the Cluster API that uses it
```

Before you push:

```sh
make lint-cluster-agent                     # from the repo root: rustfmt's check, license headers, coverage markers
make vet-cluster-agent test-cluster-agent   # from the repo root: clippy and cargo test
make cover-cluster-agent                    # from the repo root; needs cargo-llvm-cov
```

CI tests and builds on Linux alone. To run a local agent under Tilt, set `KUBETAIL_RUST_DEV_MODE` to `docker` or `local`; without it Tilt pulls the published image and your changes to `cluster/agent/` are not deployed.

## Build

```console
cargo build --release
```

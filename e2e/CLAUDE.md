# e2e — end-to-end tests

Python tests (pytest, run with uv) against a kind cluster.

## Checks

In `e2e/`. Keep this section in step with the one in `README.md`.

While working, against what is deployed:

```sh
uv run pytest -v -k <name>
```

Before you push:

```sh
make lint-e2e              # from the repo root: ruff
```

and the tests you changed, as above. `make test-e2e FULL=1` builds, deploys and runs the whole suite; CI runs it.

## The suite

- **`make test-e2e FULL=1`** builds the CLI and the three images, creates or reuses the kind cluster `kubetail-e2e`, deploys `manifests/base.yaml.tmpl`, port-forwards and runs the tests. Beside the Go and pnpm toolchains it needs Docker with buildx, kind, kubectl, uv, `envsubst` and `curl`. `ONLY_BUILD=1` rebuilds without deploying, `scripts/up.sh` loads the new images into the cluster and `scripts/down.sh` deletes it.
- **The suite is where the boundaries between components are tested for real**: token auth, CSRF, WebSocket auth through the proxy, `allowed-namespaces`, namespace RBAC, and mTLS between the Cluster API and the agents (`test_zero_trust.py`). A change to one of those boundaries updates its test.
- **CI runs the suite on Kubernetes 1.21, the oldest, and the latest, on amd64**, and on a PR only when it touches a Go, Rust or TypeScript path, or `e2e/`. `main` runs it on arm64 too, against the latest. `CACHE_ARCH` picks the arch of the `Build · Docker` cache that `docker-bake.hcl` reads.

# Kubetail Dashboard Server

Go-based HTTP server that serves up the Kubetail dashboard frontend and handles the dashboard's backend requests

## Overview

The Kubetail dashboard server is a Go-based HTTP server that hosts the Kubetail dashboard web app frontend and associated backend services. The backend proxies requests from the frontend to the user's Kubernetes API and, when required, to the Kubetail API running inside the cluster. It also provides some other custom functionality such as authentication. It uses the Gin Web framework to serve HTTP requests. Under the hood, it uses the Kubernetes Go-client to communicate with the Kubernetes API. Externally, it responds to Kubernetes-related queries via a GraphQL endpoint powered by [gqlgen](https://github.com/99designs/gqlgen) and serves other requests via a simple REST API.

In development, the backend and frontend are kept separate but in production the frontend website is packaged as a static site and deployed to the server's `website` directory from where it is served at the apex endpoint.

## Configure

### CLI Flags

The Kubetail backend server executable supports the following command line configuration options:

| Flag         | Datatype | Description                      | Default   |
| ------------ | -------- | -------------------------------- | --------- |
| -c, --config | string   | Path to Kubetail config file     | ""        |
| -a, --addr   | string   | Host address to bind to          | ":8080"   |
| --gin-mode   | string   | Gin mode (release, debug)        | "release" |
| -p, --param  | []string | Config params ("key:val" format) | []        |

### Config file

The Dashboard reads a config file in YAML, JSON, TOML, HCL or envfile format, chosen by its extension. It replaces `${NAME}` with the value of the environment variable `NAME`. Keys are top-level. [config/default/dashboard.yaml](../config/default/dashboard.yaml) documents every key and its default.

`-p key:value` overrides a key. Precedence is `-p`, then the flags, then the file, then the defaults.

## GraphQL

The GraphQL schema can be found here: [GraphQL schema](../libs/graphql/dashboard/schema.graphqls). To run the gqlgen GraphQL code generator use the `go generate` command:

```console
go generate ./...
```

## Checks

[The root guide's *Go modules › Checks*](../CLAUDE.md#checks) holds the commands every Go module shares.

While working:

```sh
make vet-cli test-cli   # from the repo root: what the change reaches, with cli/
```

After editing `libs/graphql/dashboard/schema.graphqls`:

```sh
go generate ./...                        # gqlgen
cd ../apps/web && pnpm graphql-codegen   # the UI's types
```

Before you push:

```sh
make lint-cli vet-cli test-cli cover-cli   # from the repo root, with cli/
```

CI also runs `make staticcheck-cli`, and measures coverage with `make profile-cli OUT=<file>`.

The CLI and the Dashboard share a coverage area, as CI measures them: `FULL=1` runs the CLI's tests too, which reach Dashboard lines of their own.


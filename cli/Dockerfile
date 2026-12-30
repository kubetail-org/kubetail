# Copyright 2024 The Kubetail Authors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# -----------------------------------------------------------

FROM node:26.13.0-alpine3.24@sha256:8996bb5821d62a8fd9bb27c1cb07462f3fdce6e47d640c6a881ead0b064ce216 AS frontend-builder
WORKDIR /apps/web

# install the pnpm that "packageManager" pins; corepack cannot run pnpm 12's native binary
COPY apps/web/package.json ./
RUN npm install -g "$(node -p 'require("./package.json").packageManager.split("+")[0]')"

# fetch dependencies
COPY apps/web/pnpm-lock.yaml ./
COPY apps/web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile

# copy code
COPY apps/web/ .

# build
RUN pnpm build

ENTRYPOINT []
CMD []

# -----------------------------------------------------------

FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS builder

ARG VERSION=dev

WORKDIR /work

# install dependencies (for cache)
COPY libs/go-common/go.mod ./libs/go-common/go.mod
COPY libs/go-common/go.sum ./libs/go-common/go.sum
COPY dashboard/go.mod ./dashboard/go.mod
COPY dashboard/go.sum ./dashboard/go.sum
COPY cli/go.mod ./cli/go.mod
COPY cli/go.sum ./cli/go.sum
RUN cd cli && go mod download all

# copy code
COPY libs/go-common ./libs/go-common
COPY dashboard ./dashboard
COPY cli ./cli

# copy frontend
COPY --from=frontend-builder /apps/web/dist ./dashboard/website

# build cli
RUN cd cli && CGO_ENABLED=0 go build -ldflags="-s -w -X 'github.com/kubetail-org/kubetail/cli/cmd.version=${VERSION}'" -o /work/bin/kubetail .

ENTRYPOINT ["./bin/kubetail"]
CMD []

# -----------------------------------------------------------

FROM busybox:1.38.0@sha256:850f8d5ddea5167d5818f023fbbf809d9dcffc9d3c844e597e26b27b401ab7d5 AS final

WORKDIR /usr/local/bin

# copy certs for tls verification
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/

# copy kubetail binary
COPY --from=builder /work/bin/kubetail /usr/local/bin/kubetail

# Tells the CLI the image owns this install, so it makes no update check.
RUN mkdir -p /usr/local/lib/kubetail && printf 'docker\n' > /usr/local/lib/kubetail/install-channel

ENTRYPOINT ["kubetail"]
CMD []

# -----------------------------------------------------------

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS final-alpine

WORKDIR /usr/local/bin

# copy certs for tls verification
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/

# copy kubetail binary
COPY --from=builder /work/bin/kubetail /usr/local/bin/kubetail

# Tells the CLI the image owns this install, so it makes no update check.
RUN mkdir -p /usr/local/lib/kubetail && printf 'docker\n' > /usr/local/lib/kubetail/install-channel

ENTRYPOINT ["kubetail"]
CMD []

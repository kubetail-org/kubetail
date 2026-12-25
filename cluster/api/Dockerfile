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

FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS builder

WORKDIR /work

# install dependencies (for cache)
COPY libs/go-common/go.mod ./libs/go-common/go.mod
COPY libs/go-common/go.sum ./libs/go-common/go.sum
COPY cluster/api/go.mod ./cluster/api/go.mod
COPY cluster/api/go.sum ./cluster/api/go.sum
RUN cd cluster/api && go mod download all

# copy code
COPY libs/go-common ./libs/go-common
COPY cluster/api ./cluster/api

# build cluster-api
RUN cd cluster/api && CGO_ENABLED=0 go build -ldflags="-s -w" -o /work/bin/cluster-api ./cmd/main.go

ENTRYPOINT ["./bin/cluster-api"]
CMD []

# -----------------------------------------------------------

FROM scratch AS final

WORKDIR /cluster-api

# copy cluster-api
COPY --from=builder /work/bin/cluster-api /cluster-api/cluster-api

ENTRYPOINT ["./cluster-api"]
CMD []

# -----------------------------------------------------------

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS final-alpine

WORKDIR /cluster-api

# copy cluster-api
COPY --from=builder /work/bin/cluster-api /cluster-api/cluster-api

ENTRYPOINT ["./cluster-api"]
CMD []

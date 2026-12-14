#!/bin/sh
# Every hand-written Go, Rust and TypeScript file opens with the Apache 2.0
# header below. Prints every file that does not, and fails. Generated code is
# left out, the desktop's src/gql/ among it, and schema.resolvers.go too:
# gqlgen rewrites it without the header.
#
#   sh scripts/check-license-headers.sh [dir...]   # default: every language's tree
set -eu
cd "$(dirname "$0")/.."

[ "$#" -gt 0 ] || set -- cli dashboard cluster/api libs/go-common cluster/agent apps/web apps/desktop local-server tools scripts

header='// Copyright 2024 The Kubetail Authors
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
// limitations under the License.'

missing=$(
  for dir in "$@"; do
    git ls-files --cached --others --exclude-standard -- \
      "$dir/*.go" "$dir/*.rs" "$dir/*.ts" "$dir/*.tsx"
  done |
    grep -vE '(^|/)(generated\.go|models_gen\.go|schema\.resolvers\.go)$|/__generated__/|^apps/desktop/src/gql/' |
    HEADER="$header" awk '
      BEGIN { lines = split(ENVIRON["HEADER"], want, "\n") }
      {
        ok = 1
        for (i = 1; i <= lines; i++) {
          # A short file, or one gone from the work tree, lacks the header.
          if ((getline line < $0) <= 0) { ok = 0; break }
          # A Windows checkout may end each line in CRLF.
          sub(/\r$/, "", line)
          if (line != want[i]) { ok = 0; break }
        }
        close($0)
        if (!ok) print
      }'
)
if [ -n "$missing" ]; then
  echo "$missing"
  echo "files above need the Apache 2.0 header; copy it from a neighbouring file" >&2
  exit 1
fi

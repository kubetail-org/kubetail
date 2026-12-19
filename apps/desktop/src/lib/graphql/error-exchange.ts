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

import { mapExchange } from 'urql';

import { reportError, type AppErrorSource } from '../error-bus';
import { drawsOwnError, failedWriteOf } from './refusal';

// Forwards operation errors (network or GraphQL) to the global error bus.
// Pure observer — never transforms results.
export const errorReportExchange = mapExchange({
  onError(error, operation) {
    const source: AppErrorSource = operation.kind === 'subscription' ? 'subscription' : 'graphql';
    // Prefer the network message — "Local-Server unreachable" beats "an error occurred."
    const message = error.networkError?.message ?? error.message;
    const failedWrite =
      operation.kind === 'mutation' && !drawsOwnError(error, operation.context) ? failedWriteOf(error) : undefined;
    reportError({ source, message, cause: error, failedWrite });
  },
});

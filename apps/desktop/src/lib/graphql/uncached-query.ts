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

import type { AnyVariables, OperationResult, TypedDocumentNode } from 'urql';

import { createGraphqlClient } from './client';

// A read whose answer no cache keeps, for a value the webview holds only while
// it is shown. Each read has a client of its own: a client joins a read to one
// in flight with the same document and variables, which would hand a later
// caller an answer read before a change it is asking after.
export function uncachedQuery<Data, Variables extends AnyVariables>(
  query: TypedDocumentNode<Data, Variables>,
  variables: Variables,
): Promise<OperationResult<Data, Variables>> {
  return createGraphqlClient({ cached: false }).query(query, variables).toPromise();
}

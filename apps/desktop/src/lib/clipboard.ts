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

import { errorMessage, reportHostActionError } from '@/lib/error-bus';

// Resolves to whether the write landed, and never rejects. The user started every
// copy, so a refused one shows in `FailedWriteNotice`. `navigator.clipboard` is
// absent outside a secure context, so reading it can throw too.
export async function copyToClipboard(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch (error: unknown) {
    reportHostActionError(new Error(`clipboard: write: ${errorMessage(error)}`, { cause: error }));
    return false;
  }
}

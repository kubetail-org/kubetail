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

import { instanceKey } from './lines';
import type { Exclusion, LogLine } from './types';

/**
 * A browsing session's exclusions, one per instance, the first seen first. Every read of the
 * session sends `tokens()` and drops a line `excludes()`; two reads in flight may each exclude
 * one instance, in words of their own, so an instance already held is not joined again.
 */
export class ExclusionSet {
  private readonly instances = new Set<string>();

  private held: Exclusion[] = [];

  /** Joins each exclusion of an instance not yet held, and says whether any was. */
  join(exclusions: readonly Exclusion[]): boolean {
    const fresh = exclusions.filter(({ stream }) => {
      const key = instanceKey(stream);
      if (this.instances.has(key)) return false;
      this.instances.add(key);
      return true;
    });
    // A new array on change, so a snapshot holding the last one sees no change while there is none.
    if (fresh.length > 0) this.held = [...this.held, ...fresh];
    return fresh.length > 0;
  }

  excludes(stream: LogLine['stream']): boolean {
    return this.instances.has(instanceKey(stream));
  }

  /** The tokens a read sends, the first seen first. */
  tokens(): string[] {
    return this.held.map(({ token }) => token);
  }

  /** The exclusions held, the first seen first: the same array until a join adds one. */
  list(): Exclusion[] {
    return this.held;
  }
}

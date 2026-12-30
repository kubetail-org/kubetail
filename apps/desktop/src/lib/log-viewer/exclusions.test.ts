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

import { describe, expect, it } from 'vitest';

import { ExclusionSet } from './exclusions';
import type { Exclusion } from './types';

const exclusion = (containerName: string, previous = false, token = `x-${containerName}`): Exclusion => ({
  stream: { namespace: 'ns', podName: 'p', containerName, previous, instance: `${containerName}-1` },
  reason: 'read-failed',
  message: 'could not be read',
  token,
});

describe('ExclusionSet', () => {
  it('holds each instance once, the first seen first, and says whether a join added one', () => {
    const set = new ExclusionSet();
    expect(set.join([exclusion('a'), exclusion('b')])).toBe(true);
    // A restart turns Previous on for the same instance, and a second read words it its own way.
    expect(set.join([exclusion('a', true, 'x-a-again')])).toBe(false);
    expect(set.tokens()).toEqual(['x-a', 'x-b']);
    expect(set.excludes(exclusion('a', true).stream)).toBe(true);
    expect(set.excludes(exclusion('c').stream)).toBe(false);
  });

  it('answers the same list until a join adds to it', () => {
    const set = new ExclusionSet();
    set.join([exclusion('a')]);
    const list = set.list();
    set.join([exclusion('a')]);
    expect(set.list()).toBe(list);
    set.join([exclusion('b')]);
    expect(set.list()).not.toBe(list);
    expect(set.list()).toEqual([exclusion('a'), exclusion('b')]);
  });
});

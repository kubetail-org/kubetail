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

import { patchSandbox } from './sandbox-settings';

describe('patchSandbox', () => {
  const record = { enabled: true, capabilities: { fullNetwork: true } };

  it('changes what the patch names and leaves the rest', () => {
    expect(patchSandbox(record, { enabled: false })).toEqual({ enabled: false, capabilities: { fullNetwork: true } });
    expect(patchSandbox(record, { capabilities: { fullNetwork: false } })).toEqual({
      enabled: true,
      capabilities: { fullNetwork: false },
    });
    const withAWS = { enabled: true, capabilities: { fullNetwork: true, aws: true } };
    expect(patchSandbox(withAWS, { capabilities: { aws: false } })).toEqual({
      enabled: true,
      capabilities: { fullNetwork: true, aws: false },
    });
    expect(patchSandbox(record, { capabilities: {} })).toEqual(record);
    expect(patchSandbox(record, {})).toEqual(record);
  });

  it('joins two patches into one that names what either does', () => {
    expect(patchSandbox({}, { enabled: false })).toEqual({ enabled: false });
    expect(patchSandbox({ capabilities: { fullNetwork: true } }, { enabled: false })).toEqual({
      enabled: false,
      capabilities: { fullNetwork: true },
    });
    expect(patchSandbox({ capabilities: { fullNetwork: true } }, { capabilities: {} })).toEqual({
      capabilities: { fullNetwork: true },
    });
  });
});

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
  const record = { enabled: true, capabilities: { network: true } };

  it('changes what the patch names and leaves the rest', () => {
    expect(patchSandbox(record, { enabled: false })).toEqual({ enabled: false, capabilities: { network: true } });
    expect(patchSandbox(record, { capabilities: { network: false } })).toEqual({
      enabled: true,
      capabilities: { network: false },
    });
    const withAWS = { enabled: true, capabilities: { network: true, aws: true } };
    expect(patchSandbox(withAWS, { capabilities: { aws: false } })).toEqual({
      enabled: true,
      capabilities: { network: true, aws: false },
    });
    expect(patchSandbox(record, { capabilities: {} })).toEqual(record);
    expect(patchSandbox(record, {})).toEqual(record);
  });

  it('joins two patches into one that names what either does', () => {
    expect(patchSandbox({}, { enabled: false })).toEqual({ enabled: false });
    expect(patchSandbox({ capabilities: { network: true } }, { enabled: false })).toEqual({
      enabled: false,
      capabilities: { network: true },
    });
    expect(patchSandbox({ capabilities: { network: true } }, { capabilities: {} })).toEqual({
      capabilities: { network: true },
    });
  });
});

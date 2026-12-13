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

import { resolveEntityDecoderToTableBuild } from './resolve-entity-decoder';

// The hooks as the tests call them: `resolveId` asks Vite's own resolver
// through `this.resolve`, faked here to answer `resolvedId`.
type Hooks = {
  resolveId(this: { resolve(): Promise<{ id: string } | null> }, source: string): Promise<string | null>;
  load(id: string): null;
};

const plugin = resolveEntityDecoderToTableBuild() as unknown as Hooks;

function resolveId(source: string, resolvedId: string | null) {
  const context = { resolve: async () => (resolvedId ? { id: resolvedId } : null) };
  return plugin.resolveId.call(context, source);
}

describe('resolveEntityDecoderToTableBuild', () => {
  it('resolves decode-named-character-reference to the build with no HTML sink', async () => {
    const resolved = await resolveId(
      'decode-named-character-reference',
      '/store/decode-named-character-reference/index.dom.js',
    );
    expect(resolved).toBe('/store/decode-named-character-reference/index.js');
  });

  it('leaves every other import to the next resolver', async () => {
    expect(await resolveId('react', '/store/react/index.js')).toBeNull();
  });

  it('leaves an unresolved decode-named-character-reference to the next resolver', async () => {
    expect(await resolveId('decode-named-character-reference', null)).toBeNull();
  });

  it('fails the build on the build that writes to innerHTML', () => {
    expect(() => plugin.load('/store/decode-named-character-reference/index.dom.js')).toThrow('innerHTML');
  });

  it('loads every other module as usual', () => {
    expect(plugin.load('/store/decode-named-character-reference/index.js')).toBeNull();
  });
});

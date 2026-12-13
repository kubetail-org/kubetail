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

import path from 'node:path';

import type { Plugin } from 'vite';

const domBuild = 'decode-named-character-reference/index.dom.js';

// decode-named-character-reference, micromark's decoder of `&name;`, ships two
// builds. Vite picks the browser one, index.dom.js, which writes to innerHTML:
// a sink the production CSP's Trusted Types refuse. index.js beside it looks
// the name up in a table.
export function resolveEntityDecoderToTableBuild(): Plugin {
  return {
    name: 'resolve-entity-decoder-to-table-build',
    enforce: 'pre',
    async resolveId(source, importer, options) {
      if (source !== 'decode-named-character-reference') return null;
      const browserBuild = await this.resolve(source, importer, { ...options, skipSelf: true });
      if (!browserBuild) return null;
      return `${path.posix.dirname(browserBuild.id)}/index.js`;
    },
    // An import that reaches the browser build another way fails the build.
    load(id) {
      if (id.endsWith(domBuild)) throw new Error(`${domBuild} writes to innerHTML: import index.js instead`);
      return null;
    },
  };
}

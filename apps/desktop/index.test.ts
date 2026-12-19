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

import { readFileSync } from 'node:fs';

import { describe, expect, it } from 'vitest';

const html = readFileSync('index.html', 'utf8');

describe('index.html boot mark', () => {
  // Before index.css applies, the body's default margin would make the page scroll.
  it('clips the page and drops the body margin before the bundle’s CSS applies', () => {
    expect(html).toMatch(/\bhtml \{\s*overflow: clip;\s*\}/);
    expect(html).toMatch(/\bbody \{\s*margin: 0;\s*\}/);
  });

  // ReadyGate's `pb-20` over its `p-6` lifts its mark the same 28px.
  it('lifts the mark 28px above the middle, as ReadyGate does', () => {
    expect(html).toMatch(/#root:has\(> \.boot-mark\) \{[^}]*box-sizing: border-box;[^}]*padding-bottom: 56px;/);
  });

  it('drags the window from a strip as tall as the 56px app bar', () => {
    expect(html).toMatch(/\.boot-drag \{[^}]*height: 56px;/);
  });

  // The <img> attributes size the mark on frames the <style> has not reached.
  it('places the 80px static mark and drag strip inside #root, where the mount replaces them', () => {
    expect(html).toContain(
      '<div id="root"><div class="boot-drag" data-tauri-drag-region="deep"></div><div class="boot-mark" aria-hidden="true">' +
        '<img class="light-only" src="/src/assets/icons/mark-light.svg" width="80" height="80" alt="" />' +
        '<img class="dark-only" src="/src/assets/icons/mark-dark.svg" width="80" height="80" alt="" /></div></div>',
    );
  });

  // A log window's one loading screen is its page's, so the boot copy draws no mark there.
  it('draws no mark in a log window', () => {
    const toggle = "classList.toggle('logs-window', location.pathname === '/logs')";
    expect(html).toContain(toggle);
    // Before the scheme probe's try, so a throwing matchMedia still sets it.
    expect(html.indexOf(toggle)).toBeLessThan(html.indexOf('try {'));
    expect(html).toMatch(/\.logs-window \.boot-mark \{\s*display: none;\s*\}/);
  });
});

// src/assets/icons/ is make generate-desktop-icons' output; an edit there is lost on the next run.
describe('src/assets/icons', () => {
  it.each(['mark-light.svg', 'mark-dark.svg'])('holds src-icons/%s as it is', (name) => {
    expect(readFileSync(`src/assets/icons/${name}`, 'utf8')).toBe(readFileSync(`src-icons/${name}`, 'utf8'));
  });
});

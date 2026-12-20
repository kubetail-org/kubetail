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

import { runsAsGrep, smartCaseGrep, smartCaseText } from './smart-case';

describe('smartCaseGrep', () => {
  it.each([
    ['', ''],
    ['error', '(?i)error'],
    ['warn|fail', '(?i)warn|fail'],
    ['Error', 'Error'],
    ['GET /api', 'GET /api'],
    ['Équipe', 'Équipe'],
    ['ΣΦ', 'ΣΦ'],
    ['\\S+error', '(?i)\\S+error'],
    ['\\W\\D\\B', '(?i)\\W\\D\\B'],
    ['\\pL+', '(?i)\\pL+'],
    ['\\PL+', '(?i)\\PL+'],
    ['\\p{Greek}', '(?i)\\p{Greek}'],
    ['\\P{Greek}x', '(?i)\\P{Greek}x'],
    ['\\\\Error', '\\\\Error'],
    ['\\SError', '\\SError'],
    ['(?i)error', '(?i)error'],
    ['(?-i)error', '(?-i)error'],
    ['(?is)a.b', '(?is)a.b'],
    ['(?U)a+', '(?U)a+'],
    ['(?:a|b)', '(?i)(?:a|b)'],
    ['\\Q\\S\\E', '\\Q\\S\\E'],
    ['\\QError', '\\QError'],
    ['\\Qa.b\\E\\S', '(?i)\\Qa.b\\E\\S'],
    ['\\p{abc', '(?i)\\p{abc'],
  ])('turns %j into %j', (text, grep) => {
    expect(smartCaseGrep(text)).toBe(grep);
  });

  it('reads a long unclosed paste in one pass', () => {
    const paste = '\\p{'.repeat(100_000);
    expect(smartCaseGrep(paste)).toBe(`(?i)${paste}`);
  });
});

describe('smartCaseText', () => {
  it.each([
    ['', ''],
    ['(?i)error', 'error'],
    ['(?i)\\S+error', '\\S+error'],
    ['(?i)Error', '(?i)Error'],
    ['(?i)(?s)a.b', '(?i)(?s)a.b'],
    ['(?i)', '(?i)'],
    ['panic', '(?-i)panic'],
    ['\\pL+', '(?-i)\\pL+'],
    ['Panic', 'Panic'],
    ['(?-i)panic', '(?-i)panic'],
    ['(?s)a.b', '(?s)a.b'],
  ])('turns %j into %j', (grep, text) => {
    expect(smartCaseText(grep)).toBe(text);
  });

  it.each(['', 'error', 'Error', '\\S+error', '\\p{Greek}', '(?-i)error', '(?is)a.b', '(?i)Error', '(?i)'])(
    'undoes smartCaseGrep for %j',
    (text) => {
      expect(smartCaseText(smartCaseGrep(text))).toBe(text);
    },
  );
});

describe('runsAsGrep', () => {
  it.each([
    ['(?-i)panic', 'panic', true],
    ['(?i)error', '(?i)error', true],
    ['error', '(?i)error', true],
    ['Error', 'Error', true],
    ['', '', true],
    ['panic', 'panic', false],
    ['error', 'Error', false],
    ['error', '', false],
  ])('says whether %j runs as %j', (text, grep, runs) => {
    expect(runsAsGrep(text, grep)).toBe(runs);
  });
});

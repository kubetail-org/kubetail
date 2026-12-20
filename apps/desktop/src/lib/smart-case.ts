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

// Smart case for the log search box, as ripgrep's `--smart-case`: the box ignores case unless
// its text has a capital letter. Local-Server runs a grep as written, so the box turns its text
// into a grep with RE2's `(?i)` flag, and a grep back into text that runs the way it reads.

// A leading flag group, such as `(?i)`, `(?-i)` or `(?is)`.
const FLAG_GROUP = /^\(\?[imsU-]+\)/;

const IGNORE_CASE = '(?i)';

const UPPERCASE = /\p{Lu}/u;

// The index of `mark` at or after `from`, or the text's end without one.
function indexOrEnd(text: string, mark: string, from: number): number {
  const index = text.indexOf(mark, from);
  return index === -1 ? text.length : index;
}

// Whether the text's literal characters have a capital letter. An escape is no literal: a
// backslash and the character after it, with the class name after `\p` or `\P` (`\pL`,
// `\p{Greek}`), so `\S` or `\pL` asks for no case. RE2 reads `\Q…\E` as literal text. One
// pass, so a long paste costs no more than its length.
function hasCapital(text: string): boolean {
  let literal = '';
  let i = 0;
  while (i < text.length) {
    const next = text[i + 1];
    if (text[i] !== '\\') {
      literal += text[i];
      i += 1;
    } else if (next === 'Q') {
      const end = indexOrEnd(text, '\\E', i + 2);
      literal += text.slice(i + 2, end);
      i = end + 2;
    } else if (next === 'p' || next === 'P') {
      i = text[i + 2] === '{' ? indexOrEnd(text, '}', i + 3) + 1 : i + 3;
    } else {
      i += 2;
    }
  }
  return UPPERCASE.test(literal);
}

/** The grep the box submits for its text. */
export function smartCaseGrep(text: string): string {
  if (text === '' || FLAG_GROUP.test(text) || hasCapital(text)) return text;
  return `${IGNORE_CASE}${text}`;
}

/** The text the box shows for a grep, which `smartCaseGrep` turns back into the same search. */
export function smartCaseText(grep: string): string {
  if (grep.startsWith(IGNORE_CASE)) {
    const rest = grep.slice(IGNORE_CASE.length);
    if (smartCaseGrep(rest) === grep) return rest;
  }
  return smartCaseGrep(grep) === grep ? grep : `(?-i)${grep}`;
}

/**
 * Whether the box's text runs as the grep: it is the grep's own text, or it submits the grep.
 * `(?-i)panic` runs as `panic`, and `(?i)error` as itself.
 */
export function runsAsGrep(text: string, grep: string): boolean {
  // smartCaseGrep never shortens text, so longer text is rejected without a scan: the viewer
  // asks on every render, and the text can be a large paste.
  return text === smartCaseText(grep) || (text.length <= grep.length && smartCaseGrep(text) === grep);
}

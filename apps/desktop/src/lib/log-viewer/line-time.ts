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

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

const pad = (n: number, width = 2) => String(n).padStart(width, '0');

// The wire allows nine fraction digits, and how many `Date` parses is the engine's choice,
// so it gets three.
const parse = (timestamp: string) => new Date(timestamp.replace(/(\.\d{3})\d+/, '$1'));

// ISO 8601 in UTC to the millisecond, one width on every line: the Timestamp column.
export function lineTimestamp(timestamp: string): string {
  return parse(timestamp).toISOString();
}

// Local time, with the date before it for a line not from today: where only a short form fits.
export function lineTime(timestamp: string): string {
  const at = parse(timestamp);
  const now = new Date();
  const time = `${pad(at.getHours())}:${pad(at.getMinutes())}:${pad(at.getSeconds())}.${pad(at.getMilliseconds(), 3)}`;
  const today =
    at.getFullYear() === now.getFullYear() && at.getMonth() === now.getMonth() && at.getDate() === now.getDate();
  return today ? time : `${MONTHS[at.getMonth()]} ${at.getDate()} ${time}`;
}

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

import { useEffect, useState } from 'react';

/**
 * Whether `ms` has passed since mount, and since the window last took focus.
 * The caller mounts it when what it guards appears, so a click aimed at
 * something else as it appears, or one that brings the window forward, cannot
 * land on it. `0` arms at once.
 */
export function useArmedAfter(ms: number): boolean {
  const [armed, setArmed] = useState(ms <= 0);

  useEffect(() => {
    if (ms <= 0) return undefined;
    let timer = setTimeout(() => setArmed(true), ms);
    const restart = () => {
      clearTimeout(timer);
      setArmed(false);
      timer = setTimeout(() => setArmed(true), ms);
    };
    window.addEventListener('focus', restart);
    return () => {
      clearTimeout(timer);
      window.removeEventListener('focus', restart);
    };
  }, [ms]);

  return armed;
}

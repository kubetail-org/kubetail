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

// The app-wide actions and their Ctrl/Cmd+N and Q shortcuts, for the frameless
// platforms, where no native menu registers them. Window-scoped, matching the
// macOS menu's CmdOrCtrl semantics.
import { invoke } from '@tauri-apps/api/core';
import { useEffect } from 'react';

/** Host commands. Keep in sync with `commands.rs`. */
const NEW_WINDOW_CMD = 'new_window';
const QUIT_CMD = 'quit';

export function newWindow() {
  invoke(NEW_WINDOW_CMD).catch(() => {});
}

export function quit() {
  invoke(QUIT_CMD).catch(() => {});
}

/** Registers the shortcuts while `enabled`. Mount one registration per window. */
export function useAppShortcuts(enabled = true) {
  useEffect(() => {
    if (!enabled) return undefined;
    function onKeyDown(e: KeyboardEvent) {
      if (!e.ctrlKey && !e.metaKey) return;
      const key = e.key.toLowerCase();
      if (key === 'n') {
        e.preventDefault();
        newWindow();
      } else if (key === 'q') {
        e.preventDefault();
        quit();
      }
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [enabled]);
}

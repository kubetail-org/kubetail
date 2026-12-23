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

import { Button } from '@kubetail/ui/elements/button';
import { cn } from '@kubetail/ui/lib/utils';
import { invoke } from '@tauri-apps/api/core';
import { getCurrentWindow } from '@tauri-apps/api/window';
import { SquareArrowDownLeft } from 'lucide-react';

import { APP_BAR_HOVER_CLASS } from '@/lib/control-style';
import { reportHostActionError } from '@/lib/error-bus';

// The chat first: a refusal, or an app window that could not be asked, as while it loads,
// leaves the window and its view where they are.
async function moveBack() {
  const asked = await invoke<boolean>('log_window_show_chat');
  if (!asked) throw new Error('the app window could not be asked');
  await getCurrentWindow().close();
}

/** Shows the chat a call's log window came from and closes the window, so the chat's card draws the view again. */
export function MoveBackButton() {
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      className={cn('rounded-full', APP_BAR_HOVER_CLASS)}
      aria-label="Move back to chat"
      title="Move back to chat"
      onClick={() => void moveBack().catch(reportHostActionError)}
    >
      <SquareArrowDownLeft aria-hidden />
    </Button>
  );
}

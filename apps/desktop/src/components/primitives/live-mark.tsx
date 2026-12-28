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

// The app's mark for "an answer is being written": three short bars that grow and fade in
// turn, like lines of text arriving. It is held still on its first frame for a user who
// reduces motion. The bars' keyframes are `index.css`'s `live-bar-*`.
export function LiveMark() {
  return (
    <span aria-hidden data-testid="live-mark" className="flex size-4 shrink-0 flex-col justify-center gap-[2px]">
      <span className="h-[2.5px] w-3.5 animate-live-bar-1 rounded-[1px] bg-primary motion-reduce:animate-none" />
      <span className="h-[2.5px] w-2 animate-live-bar-2 rounded-[1px] bg-primary opacity-55 motion-reduce:animate-none" />
      <span className="h-[2.5px] w-[11px] animate-live-bar-3 rounded-[1px] bg-primary opacity-30 motion-reduce:animate-none" />
    </span>
  );
}

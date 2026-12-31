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

// The onboarding's last step: one line for the first question, and two suggestions
// under it. A suggestion fills the line and sends nothing. Enter asks, as the
// footer's Ask does; the line has no button of its own.
import { Button } from '@kubetail/ui/elements/button';
import { cn } from '@kubetail/ui/lib/utils';

import { PROSE_TEXT } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';

type QuestionBoxProps = {
  question: string;
  onChange: (question: string) => void;
  onAsk: () => void;
  /** The cluster a suggestion asks about. */
  cluster?: string;
  /** There is no cluster to ask: the box and its suggestions are held. */
  disabled?: boolean;
};

export function QuestionBox({ question, onChange, onAsk, cluster, disabled = false }: QuestionBoxProps) {
  const suggestions = [
    'Which pods restarted in the last hour?',
    cluster ? `What changed on ${cluster} today?` : 'What changed in my cluster today?',
  ];
  const canAsk = !disabled && question.trim() !== '';
  return (
    <div className="flex w-135 max-w-full flex-col items-center gap-2">
      <form
        className={cn(
          'flex h-[47px] w-full items-center rounded-[10px] border-[1.5px] border-input bg-background px-3.5 focus-within:border-primary',
          disabled && 'opacity-50',
        )}
        onSubmit={(e) => {
          e.preventDefault();
          if (canAsk) onAsk();
        }}
      >
        <input
          {...PROSE_TEXT}
          aria-label="Your first question"
          placeholder="Ask about a cluster…"
          value={question}
          disabled={disabled}
          onChange={(e) => onChange(e.target.value)}
          className="min-w-0 flex-1 bg-transparent text-[13px] text-foreground outline-none placeholder:text-muted-foreground"
        />
      </form>
      <div className="flex flex-wrap justify-center gap-2">
        {suggestions.map((s) => (
          <Button
            key={s}
            type="button"
            variant="outline"
            size="sm"
            disabled={disabled}
            className="h-auto rounded-full bg-card px-2.5 py-[5px] text-xs font-normal"
            onClick={() => onChange(s)}
          >
            <VisibleText text={s} />
          </Button>
        ))}
      </div>
    </div>
  );
}

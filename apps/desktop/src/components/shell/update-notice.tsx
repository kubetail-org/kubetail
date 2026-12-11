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

// One quiet line under the app bar while the host offers a newer release. A band of the
// layout's column, not an overlay: it moves the content row down rather than cover it,
// and the app bar keeps no body text.
import { Button } from '@kubetail/ui/elements/button';
import { X } from 'lucide-react';

import { installUpdate, openReleasePage, useShownUpdateOffer } from '@/lib/update-offer';

export function UpdateNotice() {
  const [offer, dismiss] = useShownUpdateOffer();
  if (!offer) return null;
  const installs = offer.action === 'Install';
  return (
    <div
      role="status"
      data-testid="update-notice"
      className="mx-2 mb-2 flex shrink-0 items-center gap-2 rounded-lg border border-border bg-background py-1 pr-1 pl-3 text-xs"
    >
      {/* `readOffer` let through a plain version alone, so it draws as is. */}
      <span className="min-w-0 flex-1 truncate">Kubetail {offer.version} is available</span>
      <Button type="button" variant="outline" size="xs" onClick={installs ? installUpdate : openReleasePage}>
        {installs ? 'Restart to Update' : 'Download'}
      </Button>
      <Button type="button" variant="ghost" size="icon-xs" aria-label="Dismiss" title="Dismiss" onClick={dismiss}>
        <X aria-hidden />
      </Button>
    </div>
  );
}

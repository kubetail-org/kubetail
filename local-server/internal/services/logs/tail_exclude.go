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

package logs

import "context"

// exclude takes tr's instance out of the live tail by e: a notice for a hole no line
// will carry now, then its stream-excluded notice, which carries the exclusion since a
// tail hands out no cursor. No line of the instance follows, whatever the file holds: a
// caller drops them from the notice on (G32). The reader stops before the notice goes,
// so the tail reads the instance no more, even once it works. A restart of the container
// is another instance, which the view's next resolve reads (G28, G29).
func (t *tail) exclude(ctx context.Context, out chan<- TailFrame, tr *tailReader, e Exclusion) error {
	// The stream-excluded notice reports the lines up to an edge the reader never reached.
	tr.r.unsaved = nil
	if err := t.sendHole(ctx, out, tr); err != nil {
		return err
	}
	tr.exclusion = e
	t.stop(tr, readerExcluded)
	return sendTailFrame(ctx, out, TailFrame{Notice: new(excludedNotice(e))})
}

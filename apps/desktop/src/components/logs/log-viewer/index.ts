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

// The log viewer's widgets. The viewer is the whole surface; the rest is its own, but for the
// parts of a row the transcript's inline window draws the same way.
export { LogViewer, type FilterSummary, type LogFeed, type LogViewerProps } from './log-viewer';
export { CutNotice, Dot, GapNotice, LOG_ROW_PX } from './row';

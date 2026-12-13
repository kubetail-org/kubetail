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

// Starts error logging as a side effect. `main.tsx` imports it first, so a
// module that throws while the rest of its imports evaluate is recorded.

import { installGlobalErrorHandlers, startErrorLogForwarder } from '@/lib/error-log';

startErrorLogForwarder();
installGlobalErrorHandlers();

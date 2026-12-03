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

package loginshell

import "golang.org/x/sys/unix"

// observedArch is the architecture the lookup filter reports.
const observedArch = unix.AUDIT_ARCH_AARCH64

// idValid is SECCOMP_IOCTL_NOTIF_ID_VALID, whose number differs by
// architecture.
const idValid = unix.SECCOMP_IOCTL_NOTIF_ID_VALID

// archLookupCalls are none: arm64 has only the *at forms.
var archLookupCalls []lookupCall

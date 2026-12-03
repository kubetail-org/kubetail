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
const observedArch = unix.AUDIT_ARCH_X86_64

// idValid is SECCOMP_IOCTL_NOTIF_ID_VALID, whose number differs by
// architecture.
const idValid = unix.SECCOMP_IOCTL_NOTIF_ID_VALID

// archLookupCalls are amd64's older path calls, beside the *at forms.
var archLookupCalls = []lookupCall{
	{nr: unix.SYS_OPEN, dirfd: noArg, path: 0, flags: 1, how: noArg, envp: noArg},
	{nr: unix.SYS_STAT, dirfd: noArg, path: 0, flags: noArg, how: noArg, envp: noArg},
	{nr: unix.SYS_LSTAT, dirfd: noArg, path: 0, flags: noArg, how: noArg, envp: noArg},
	{nr: unix.SYS_ACCESS, dirfd: noArg, path: 0, flags: noArg, how: noArg, envp: noArg},
}

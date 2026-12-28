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

package outside

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// jobObjectSys is the Windows calls joinJobObject makes: a seam for their
// failures, which no test can cause.
type jobObjectSys struct {
	createJobObject          func(sa *windows.SecurityAttributes, name *uint16) (windows.Handle, error)
	setInformationJobObject  func(job windows.Handle, class uint32, info uintptr, length uint32) (int, error)
	assignProcessToJobObject func(job, process windows.Handle) error
	closeHandle              func(h windows.Handle) error
}

var winJobObjectSys = jobObjectSys{
	createJobObject:          windows.CreateJobObject,
	setInformationJobObject:  windows.SetInformationJobObject,
	assignProcessToJobObject: windows.AssignProcessToJobObject,
	closeHandle:              windows.CloseHandle,
}

// jobObjectLimits kill everything in the Job Object once its last handle
// closes, and let a child started with CREATE_BREAKAWAY_FROM_JOB leave it.
// Never SILENT_BREAKAWAY_OK, which would let every child leave.
const jobObjectLimits = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK

// JoinJobObject puts this process in a Job Object of its own, so every process
// it starts, and every process those start, ends with it however it ends. A
// Job Object the process is already in holds this one nested. Local-Server's
// main calls it before anything starts a child; a test binary never joins,
// only a starter it runs. The Job Object's handle is never inherited and never
// closed: the process's end closes it, which is what ends the Job Object.
func JoinJobObject() error { // coverage:ignore runs only in Local-Server and in a starter, whose coverage no run collects
	return joinJobObject(winJobObjectSys, windows.CurrentProcess())
}

// joinJobObject is JoinJobObject for process over sys. A Job Object the
// process did not join is closed.
func joinJobObject(sys jobObjectSys, process windows.Handle) error {
	job, err := sys.createJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("creating the Job Object: %w", err)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: jobObjectLimits},
	}
	if _, err := sys.setInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = sys.closeHandle(job)
		return fmt.Errorf("setting the Job Object's limits: %w", err)
	}
	if err := sys.assignProcessToJobObject(job, process); err != nil {
		_ = sys.closeHandle(job)
		return fmt.Errorf("joining the Job Object: %w", err)
	}
	return nil
}

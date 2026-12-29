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
	"errors"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

var errInjected = errors.New("injected")

// The Job Object kills what is in it once its last handle closes and lets a
// child break away only when asked, and the process joins it. The handle stays
// open: closing it would end the process. The test process itself never joins,
// so the assignment is a fake's.
func TestJoinJobObjectJoinsOneThatKillsOnClose(t *testing.T) {
	t.Parallel()

	sys := winJobObjectSys
	var job, assigned windows.Handle
	sys.createJobObject = func(sa *windows.SecurityAttributes, name *uint16) (windows.Handle, error) {
		var err error
		job, err = windows.CreateJobObject(sa, name)
		return job, err
	}
	sys.assignProcessToJobObject = func(j, process windows.Handle) error {
		assert.Equal(t, job, j)
		assigned = process
		return nil
	}
	sys.closeHandle = func(windows.Handle) error {
		t.Error("the Job Object's handle was closed")
		return nil
	}
	process := windows.Handle(42)
	require.NoError(t, joinJobObject(sys, process))
	t.Cleanup(func() { windows.CloseHandle(job) })
	assert.Equal(t, process, assigned)

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	require.NoError(t, windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil))
	assert.Equal(t, uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE|windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK),
		info.BasicLimitInformation.LimitFlags)
}

// Each failed call is the error, and a Job Object made before it is closed:
// one nothing joined guarantees nothing.
func TestJoinJobObjectFailsOnAFailedWindowsCall(t *testing.T) {
	t.Parallel()

	const made = windows.Handle(7)
	ok := func() jobObjectSys {
		return jobObjectSys{
			createJobObject:          func(*windows.SecurityAttributes, *uint16) (windows.Handle, error) { return made, nil },
			setInformationJobObject:  func(windows.Handle, uint32, uintptr, uint32) (int, error) { return 1, nil },
			assignProcessToJobObject: func(windows.Handle, windows.Handle) error { return nil },
		}
	}
	for _, tc := range []struct {
		name   string
		fail   func(s *jobObjectSys)
		closes bool
	}{
		{"create", func(s *jobObjectSys) {
			s.createJobObject = func(*windows.SecurityAttributes, *uint16) (windows.Handle, error) { return 0, errInjected }
		}, false},
		{"limits", func(s *jobObjectSys) {
			s.setInformationJobObject = func(windows.Handle, uint32, uintptr, uint32) (int, error) { return 0, errInjected }
		}, true},
		{"assign", func(s *jobObjectSys) {
			s.assignProcessToJobObject = func(windows.Handle, windows.Handle) error { return errInjected }
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sys := ok()
			tc.fail(&sys)
			var closed []windows.Handle
			sys.closeHandle = func(h windows.Handle) error {
				closed = append(closed, h)
				return nil
			}
			require.ErrorIs(t, joinJobObject(sys, windows.CurrentProcess()), errInjected)
			if tc.closes {
				assert.Equal(t, []windows.Handle{made}, closed)
			} else {
				assert.Empty(t, closed)
			}
		})
	}
}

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

//go:build darwin && cgo

package sandbox

/*
#include <errno.h>
#include <stdlib.h>
#include <sys/types.h>
#include <sys/acl.h>

// allows is 1 when path's ACL has an entry that is not a deny, 0 when it has
// none, and -1 when the ACL cannot be read.
static int allows(const char *path) {
	acl_t acl = acl_get_file(path, ACL_TYPE_EXTENDED);
	if (acl == NULL) {
		return errno == ENOENT ? 0 : -1;
	}
	int found = 0;
	acl_entry_t entry;
	for (int id = ACL_FIRST_ENTRY; acl_get_entry(acl, id, &entry) == 0; id = ACL_NEXT_ENTRY) {
		acl_tag_t tag;
		if (acl_get_tag_type(entry, &tag) != 0 || tag != ACL_EXTENDED_DENY) {
			found = 1;
			break;
		}
	}
	acl_free(acl);
	return found;
}
*/
import "C"

import "unsafe"

// hasACL reports whether path carries an ACL entry that allows something, or
// an ACL that cannot be read. One may allow a write, or a change of the
// file's permissions, that neither its mode nor a read-only mount tells. A
// deny entry, which the system's own folders carry, gives nothing.
func hasACL(path string) bool {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	return C.allows(name) != 0
}

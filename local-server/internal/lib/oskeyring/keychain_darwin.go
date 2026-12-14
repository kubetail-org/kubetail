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

//go:build darwin && cgo && !debug

package oskeyring

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <stdlib.h>
#include <string.h>
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>

// The file-based keychain calls are deprecated, and still the way to scope a
// SecItem call to one keychain.
#pragma clang diagnostic ignored "-Wdeprecated-declarations"

// kt_query is a generic-password query for one account in the default
// keychain, the login keychain: kSecUseKeychain names it for an add, the search
// list for any other call, so no call reaches a copy in another keychain. On
// NULL, *st is the failure.
static CFMutableDictionaryRef kt_query(const char *service, const char *account, int adding, OSStatus *st) {
	SecKeychainRef kc = NULL;
	*st = SecKeychainCopyDefault(&kc);
	if (*st != errSecSuccess) return NULL;
	CFStringRef s = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef a = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFMutableDictionaryRef q = NULL;
	if (s != NULL && a != NULL) {
		q = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	}
	if (q != NULL) {
		CFDictionarySetValue(q, kSecClass, kSecClassGenericPassword);
		CFDictionarySetValue(q, kSecAttrService, s);
		CFDictionarySetValue(q, kSecAttrAccount, a);
		if (adding) {
			CFDictionarySetValue(q, kSecUseKeychain, kc);
		} else {
			const void *kcs[] = {kc};
			CFArrayRef list = CFArrayCreate(NULL, kcs, 1, &kCFTypeArrayCallBacks);
			if (list == NULL) {
				CFRelease(q);
				q = NULL;
			} else {
				CFDictionarySetValue(q, kSecMatchSearchList, list);
				CFRelease(list);
			}
		}
	}
	if (q == NULL) {
		// A name that is not UTF-8 makes no string.
		*st = (s == NULL || a == NULL) ? errSecParam : errSecAllocate;
	}
	if (s != NULL) CFRelease(s);
	if (a != NULL) CFRelease(a);
	CFRelease(kc);
	return q;
}

// kt_copy copies the item's data into *out, malloc'd, which the caller frees.
static OSStatus kt_copy(const char *service, const char *account, void **out, CFIndex *len) {
	OSStatus st;
	CFMutableDictionaryRef q = kt_query(service, account, 0, &st);
	if (q == NULL) return st;
	CFDictionarySetValue(q, kSecReturnData, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitOne);
	CFTypeRef result = NULL;
	st = SecItemCopyMatching(q, &result);
	CFRelease(q);
	if (st != errSecSuccess) return st;
	CFDataRef data = (CFDataRef)result;
	*len = CFDataGetLength(data);
	*out = malloc(*len > 0 ? (size_t)*len : 1);
	if (*out == NULL) {
		CFRelease(result);
		return errSecAllocate;
	}
	memcpy(*out, CFDataGetBytePtr(data), (size_t)*len);
	CFRelease(result);
	return errSecSuccess;
}

static OSStatus kt_add(const char *service, const char *account, const void *bytes, CFIndex len) {
	OSStatus st;
	CFMutableDictionaryRef q = kt_query(service, account, 1, &st);
	if (q == NULL) return st;
	CFDataRef data = CFDataCreate(NULL, bytes, len);
	if (data == NULL) {
		CFRelease(q);
		return errSecAllocate;
	}
	CFDictionarySetValue(q, kSecValueData, data);
	CFRelease(data);
	st = SecItemAdd(q, NULL);
	CFRelease(q);
	return st;
}

static OSStatus kt_delete(const char *service, const char *account) {
	OSStatus st;
	CFMutableDictionaryRef q = kt_query(service, account, 0, &st);
	if (q == NULL) return st;
	st = SecItemDelete(q);
	CFRelease(q);
	return st;
}
*/
import "C"

import "unsafe"

func newOSKeyring(service string) Keyring { return keychain{items: secItems{service: service}} }

// coverage:ignore-start the login keychain prompts or is locked on a headless runner, so no test calls it; the hand check on a signed build covers it (docs/security/2026-12-10-macos-credentials-bound-to-the-signed-local-server.md)

// secItems is the default keychain's generic passwords under service.
type secItems struct {
	service string
}

// call runs fn with service and account as C strings, and answers its status.
func (s secItems) call(account string, fn func(service, account *C.char) C.OSStatus) error {
	cs, ca := C.CString(s.service), C.CString(account)
	defer C.free(unsafe.Pointer(cs))
	defer C.free(unsafe.Pointer(ca))
	if st := fn(cs, ca); st != C.errSecSuccess {
		return osStatus(st)
	}
	return nil
}

func (s secItems) copyItem(account string) ([]byte, error) {
	var out unsafe.Pointer
	var n C.CFIndex
	err := s.call(account, func(service, account *C.char) C.OSStatus {
		return C.kt_copy(service, account, &out, &n)
	})
	if err != nil {
		return nil, err
	}
	defer C.free(out)
	return C.GoBytes(out, C.int(n)), nil
}

func (s secItems) addItem(account string, value []byte) error {
	data := C.CBytes(value)
	defer C.free(data)
	return s.call(account, func(service, account *C.char) C.OSStatus {
		return C.kt_add(service, account, data, C.CFIndex(len(value)))
	})
}

func (s secItems) deleteItem(account string) error {
	return s.call(account, func(service, account *C.char) C.OSStatus {
		return C.kt_delete(service, account)
	})
}

// coverage:ignore-stop

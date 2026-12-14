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

package ipc

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <errno.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>

// kt_own_signature reports this process's own signature: *unsigned when
// SecCodeCheckValidity says so, else its code directory flags, 0 when it
// carries none, and its Team ID in buf. The flags and team are read from the
// file on disk, which can change under a running process: SecCodeCheckValidity
// on the running code checks the image against that file first, and fails with
// errSecCSSignatureFailed when they differ.
static OSStatus kt_own_signature(char *buf, size_t size, int *unsigned_code, uint32_t *flags) {
	buf[0] = 0;
	*unsigned_code = 0;
	*flags = 0;
	SecCodeRef self = NULL;
	OSStatus st = SecCodeCopySelf(kSecCSDefaultFlags, &self);
	if (st != errSecSuccess) {
		return st;
	}
	st = SecCodeCheckValidity(self, kSecCSDefaultFlags, NULL);
	if (st == errSecCSUnsigned) {
		CFRelease(self);
		*unsigned_code = 1;
		return errSecSuccess;
	}
	if (st != errSecSuccess) {
		CFRelease(self);
		return st;
	}
	CFDictionaryRef info = NULL;
	st = SecCodeCopySigningInformation((SecStaticCodeRef)self, kSecCSSigningInformation, &info);
	CFRelease(self);
	if (st != errSecSuccess) {
		return st;
	}
	CFNumberRef n = CFDictionaryGetValue(info, kSecCodeInfoFlags);
	if (n == NULL || !CFNumberGetValue(n, kCFNumberSInt32Type, flags)) {
		*flags = 0;
	}
	CFStringRef team = CFDictionaryGetValue(info, kSecCodeInfoTeamIdentifier);
	if (team != NULL && !CFStringGetCString(team, buf, (CFIndex)size, kCFStringEncodingUTF8)) {
		buf[0] = 0;
		st = errSecParam;
	}
	CFRelease(info);
	return st;
}

// kt_check_peer checks the code on the other end of the socket fd against
// requirement, named by audit token, whose pid version tells an exec'd or
// reused pid apart. The kernel resolves the token from the pid that last used
// the peer's socket, so it names the process holding that pid now, not
// necessarily the one that connected: pinnedConn checks the pid again on
// every read. A failed getsockopt answers errSecIO with its errno in
// *sys_errno.
static OSStatus kt_check_peer(int fd, const char *requirement, int *sys_errno) {
	*sys_errno = 0;
	audit_token_t token;
	socklen_t len = sizeof(token);
	if (getsockopt(fd, SOL_LOCAL, LOCAL_PEERTOKEN, &token, &len) != 0) {
		*sys_errno = errno;
		return errSecIO;
	}

	CFStringRef text = CFStringCreateWithCString(NULL, requirement, kCFStringEncodingUTF8);
	if (text == NULL) {
		return errSecAllocate;
	}
	SecRequirementRef req = NULL;
	OSStatus st = SecRequirementCreateWithString(text, kSecCSDefaultFlags, &req);
	CFRelease(text);
	if (st != errSecSuccess) {
		return st;
	}

	CFDataRef data = CFDataCreate(NULL, (const UInt8 *)&token, sizeof(token));
	if (data == NULL) {
		CFRelease(req);
		return errSecAllocate;
	}
	const void *keys[] = {kSecGuestAttributeAudit};
	const void *values[] = {data};
	CFDictionaryRef attrs = CFDictionaryCreate(NULL, keys, values, 1,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFRelease(data);
	if (attrs == NULL) {
		CFRelease(req);
		return errSecAllocate;
	}
	SecCodeRef code = NULL;
	st = SecCodeCopyGuestWithAttributes(NULL, attrs, kSecCSDefaultFlags, &code);
	CFRelease(attrs);
	if (st == errSecSuccess) {
		st = SecCodeCheckValidity(code, kSecCSDefaultFlags, req);
		CFRelease(code);
	}
	CFRelease(req);
	return st;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"net"
	"syscall"
	"unsafe"
)

// hostVerifier is verifierFor the Local Server's own signature.
func hostVerifier() func(net.Conn) error {
	sig, err := ownSignature()
	return verifierFor(sig, err, checkPeer)
}

func ownSignature() (signature, error) {
	var buf [64]C.char
	var unsignedCode C.int
	var flags C.uint32_t
	if st := C.kt_own_signature(&buf[0], C.size_t(len(buf)), &unsignedCode, &flags); st != C.errSecSuccess {
		return signature{}, fmt.Errorf("OSStatus %d", int32(st)) // coverage:ignore only a binary replaced under the running process fails to read its own signature
	}
	return signature{
		unsigned: unsignedCode != 0,
		flags:    uint32(flags),
		team:     C.GoString(&buf[0]),
	}, nil
}

// checkPeer checks the peer of conn, a *net.UnixConn, against requirement.
func checkPeer(conn net.Conn, requirement string) error {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return fmt.Errorf("no socket under %T", conn)
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return err // coverage:ignore an open socket always has a descriptor
	}
	text := C.CString(requirement)
	defer C.free(unsafe.Pointer(text))
	var st C.OSStatus
	var sysErrno C.int
	if err := raw.Control(func(fd uintptr) { st = C.kt_check_peer(C.int(fd), text, &sysErrno) }); err != nil {
		return fmt.Errorf("control: %w", err) // coverage:ignore an open socket always has a descriptor
	}
	switch {
	case st == C.errSecSuccess:
		return nil
	case sysErrno != 0:
		return fmt.Errorf("LOCAL_PEERTOKEN: %w", syscall.Errno(sysErrno)) // coverage:ignore a connected Unix socket always has a peer token
	case st == C.errSecCSReqFailed:
		return errors.New("the peer is not the Kubetail app signed by this server's team")
	}
	return fmt.Errorf("checking the peer's signature: OSStatus %d", int32(st))
}

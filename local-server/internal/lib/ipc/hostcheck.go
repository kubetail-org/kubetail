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

package ipc

import (
	"errors"
	"fmt"
	"net"
)

// hostIdentifier is the host's code-signing identifier: the identifier in
// src-tauri/tauri.conf.json.
const hostIdentifier = "com.kubetail.desktop"

// hostRequirement is the code requirement a verified host meets: signed by an
// Apple-issued certificate of team, under the host's identifier. The release
// checks the bundled host against the same (scripts/check-macos-app.sh).
func hostRequirement(team string) string {
	return fmt.Sprintf(`anchor apple generic and identifier %q and certificate leaf[subject.OU] = %q`, hostIdentifier, team)
}

// codeSignatureAdhoc is kSecCodeSignatureAdhoc, the code directory flag of an
// ad hoc signature.
const codeSignatureAdhoc = 0x2

// signature is what the Local Server reads of its own code signature.
type signature struct {
	unsigned bool   // SecCodeCheckValidity answered errSecCSUnsigned
	flags    uint32 // the code directory flags
	team     string // the Team ID, empty when the signature names none
}

// verifierFor is the host check for the Local Server's own signature: err is a
// failure to read sig, and check checks one peer against a requirement.
//
// A team always means a check. Only positive evidence skips it: macOS
// reporting the Local Server unsigned, or flags marking it ad hoc, as for one
// built from source, which has no team to check the host against and keeps
// the pid check alone. Anything else that names no team, or cannot be read,
// refuses every peer: a release must never open the keyring on the uid and
// pid checks alone.
func verifierFor(sig signature, err error, check func(conn net.Conn, requirement string) error) func(net.Conn) error {
	refuse := func(err error) func(net.Conn) error {
		return func(net.Conn) error { return err }
	}
	if err != nil {
		return refuse(fmt.Errorf("the server's own signature is unreadable: %w", err))
	}
	if sig.team == "" {
		if sig.unsigned || sig.flags&codeSignatureAdhoc != 0 {
			return nil
		}
		return refuse(errors.New("the server's own signature names no team"))
	}
	requirement := hostRequirement(sig.team)
	return func(conn net.Conn) error { return check(conn, requirement) }
}

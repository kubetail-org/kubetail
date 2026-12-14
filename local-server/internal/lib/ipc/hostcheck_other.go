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

//go:build !darwin || !cgo || debug

package ipc

import "net"

// hostVerifier is nil: only macOS can check the host's code signature. A
// darwin build without cgo stores no credential (oskeyring), and a debug
// build never ships and keeps its credentials in go-keyring, so each keeps
// the pid check alone.
func hostVerifier() func(net.Conn) error { return nil }

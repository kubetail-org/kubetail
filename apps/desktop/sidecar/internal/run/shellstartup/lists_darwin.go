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

package shellstartup

// platformLists is what a shell reads as it starts only on macOS.
// Nushell reads XDG_CONFIG_HOME when it is set.
var platformLists = []List{{Shells: []string{"nu"}, Var: "XDG_CONFIG_HOME", Default: "~/Library/Application Support", Files: []string{
	"nushell/env.nu", "nushell/config.nu", "nushell/login.nu",
}, Folders: []string{"nushell/autoload", "nushell/vendor/autoload"}}}

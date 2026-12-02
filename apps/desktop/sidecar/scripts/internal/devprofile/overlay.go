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

package devprofile

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// tauriConfig is what Overlay reads of tauri.conf.json.
type tauriConfig struct {
	Identifier string `json:"identifier"`
	Build      struct {
		DevURL string `json:"devUrl"`
	} `json:"build"`
	App struct {
		Security struct {
			DevCSP map[string]string `json:"devCsp"`
		} `json:"security"`
	} `json:"app"`
}

// Overlay is the config `tauri dev --config` merges over conf, tauri.conf.json,
// for the worktree with dev ID id and a dev server on port: its own
// identifier, which names the single-instance lock, and the dev server's
// address in devUrl and in every devCsp directive that names it.
func Overlay(conf []byte, id string, port int) ([]byte, error) {
	var c tauriConfig
	if err := json.Unmarshal(conf, &c); err != nil {
		return nil, err
	}
	u, err := url.Parse(c.Build.DevURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("tauri.conf.json's devUrl %q names no host", c.Build.DevURL)
	}
	server := u.Hostname() + ":" + strconv.Itoa(port)
	csp := map[string]string{}
	for directive, sources := range c.App.Security.DevCSP {
		if strings.Contains(sources, u.Host) {
			csp[directive] = strings.ReplaceAll(sources, u.Host, server)
		}
	}
	u.Host = server
	overlay := map[string]any{
		"identifier": c.Identifier + ".dev-" + id,
		"build":      map[string]any{"devUrl": u.String()},
		"app":        map[string]any{"security": map[string]any{"devCsp": csp}},
	}
	return json.MarshalIndent(overlay, "", "  ")
}

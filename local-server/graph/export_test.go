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

package graph

// NewServerAroundFields is newServer for the external tests.
var NewServerAroundFields = newServer

// CollectionWatchFields is every subscription field whose frame is a
// collection watch's.
func CollectionWatchFields() []string {
	var out []string
	for _, f := range parsedSchema.Subscription.Fields {
		if isCollectionWatchFrame(f.Type.Name()) {
			out = append(out, f.Name)
		}
	}
	return out
}

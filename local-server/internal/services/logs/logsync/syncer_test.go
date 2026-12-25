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

package logsync

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAHandleKeepsEachWritesHoldUntilItLetsGo(t *testing.T) {
	t.Parallel()
	var released []int
	h := &Handle{}

	h.hold(func() { released = append(released, 1) })
	h.hold(func() { released = append(released, 2) })

	assert.Empty(t, released)
	h.held()
	assert.Equal(t, []int{1, 2}, released)
}

func TestAWriteThatCommitsAfterReleaseIsLetGoAtOnce(t *testing.T) {
	t.Parallel()
	released := false
	h := &Handle{released: true}

	h.hold(func() { released = true })

	assert.True(t, released)
	assert.Nil(t, h.held)
}

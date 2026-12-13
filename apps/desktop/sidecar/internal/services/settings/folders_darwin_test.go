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

package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/foldercheck"
)

func TestWideHoldsTheVolumesOnMacOS(t *testing.T) {
	f := newGrantFixture(t)
	store := newStore(t)
	s := NewService(store, func() foldercheck.Boundaries { return f.boundaries }, nil, nil, "")
	wide, err := s.WideFolders(t.Context())
	require.NoError(t, err)
	assert.Contains(t, wide, "/Volumes")
}

// A grant is taken in the disk's spelling, so the home is listed in it too,
// whatever case HOME is in.
func TestWideSpellsTheHomeAsTheDiskDoes(t *testing.T) {
	f := newGrantFixture(t)
	upper := filepath.Join(filepath.Dir(f.home), strings.ToUpper(filepath.Base(f.home)))
	if _, err := os.Stat(upper); err != nil {
		t.Skip("the filesystem is case-sensitive")
	}
	store := newStore(t)
	s := NewService(store, func() foldercheck.Boundaries { return foldercheck.Boundaries{Home: upper} }, nil, nil, "")

	wide, err := s.WideFolders(t.Context())
	require.NoError(t, err)
	assert.Equal(t, f.home, wide[0])
}

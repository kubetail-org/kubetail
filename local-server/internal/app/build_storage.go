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

package app

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/filelock"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/lifecycle"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
	"github.com/kubetail-org/kubetail/local-server/internal/services/systemtimezone"
)

// lockDataDirectory makes the server's own subfolder of the data and cache
// roots, takes the lock in it, then makes each service's subfolder.
func (b *builder) lockDataDirectory(context.Context) error {
	// The lock's folder, made and checked first: on a fresh root it does not
	// exist yet. Making it opens no file; makeSubfolders checks it again.
	for _, dir := range b.paths.ServerDirs {
		if err := makeSubfolder(dir); err != nil {
			return err
		}
	}
	// One server per data directory: the lock is taken before anything opens
	// a file there. This text reaches the user.
	lock, err := filelock.TryLock(b.paths.LockFile)
	if errors.Is(err, filelock.ErrLocked) {
		return fmt.Errorf("another Kubetail is using %s", b.cfg.Folders.Data)
	}
	if err != nil {
		return fmt.Errorf("lock the data directory: %w", err)
	}
	// The first part, so it closes after every file it guards. Once: a runtime
	// may be closed twice, and a file cannot.
	b.rt.add("data directory lock", lifecycle.CloseFunc(sync.OnceValue(lock.Close)))

	// Before any service: bash.New empties the shell folder, so a link there
	// is refused, not followed.
	return makeSubfolders(b.paths)
}

// openStorage opens app.db and the settings in it, and adds the sandbox's
// part between them.
func (b *builder) openStorage(context.Context) error {
	rt := b.rt

	// The app owns app.db and hands it to every service that writes or watches it.
	// It closes after every service over it.
	db, err := appdb.Open(b.paths.AppDBFile, appdb.DefaultSweepInterval)
	if err != nil {
		_ = b.sandbox.Close()
		// This text reaches the user: a newer file names itself and both versions.
		if newer, ok := errors.AsType[*sqlitemigrate.NewerSchemaError](err); ok {
			return fmt.Errorf("app.db was written by a newer Kubetail (schema %d; this build reads up to %d)", newer.Recorded, newer.Supported)
		}
		return fmt.Errorf("open app database: %w", err)
	}
	rt.DB = db
	rt.add("app.db", lifecycle.CloseFunc(db.Close))

	// Its close ends every sandboxed run still going, after every service
	// over the sandbox has stopped its own.
	rt.add("sandbox", lifecycle.CloseFunc(b.sandbox.Close))

	// The machine's zone, which the timestamp settings carry. It starts
	// before the settings listen to it, and closes its listeners after.
	b.systemTimezone = systemtimezone.New()
	rt.add("system time zone", b.systemTimezone)

	// The settings are rows in app.db, so they open after it and
	// close before it.
	b.settingsStore, err = settings.Open(db, settings.WithSystemTimezone(b.systemTimezone))
	if err != nil {
		return err
	}
	rt.add("settings", lifecycle.CloseFunc(b.settingsStore.Close))
	rt.add("system time zone notices", lifecycle.StartFunc(b.settingsStore.StartSystemTimezoneWatch))
	return nil
}

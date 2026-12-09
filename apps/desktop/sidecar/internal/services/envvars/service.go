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

package envvars

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlstmt"
)

// Var is a variable the user gives their commands. ClusterID is its scope,
// one cluster's commands or, when "", every cluster's. Refusal is why no
// command gets it, "" when one does. UpdatedAt is its last write's time, read
// from the store: a list carries no value, so it is how a reader tells a value
// changed.
type Var struct {
	ClusterID   apimeta.ClusterID
	Name, Value string
	Target      Target
	Refusal     string
	UpdatedAt   time.Time
}

// maxVars is the most variables a scope keeps.
const maxVars = 100

var (
	// ErrFull is a new variable in a scope that holds maxVars.
	ErrFull = Refusal(fmt.Sprintf("The list holds at most %d variables.", maxVars))
	// ErrNotSet is a Remove or a Value of a name its scope does not hold.
	ErrNotSet = Refusal("That variable is not set.")
	// ErrClusterGone is a variable set for a cluster that is missing or marked
	// for deletion.
	ErrClusterGone = errors.New("envvars: cluster not found")
	// ErrNoShell is an import on a machine where Kubetail does not read the
	// login shell.
	ErrNoShell = Refusal("This machine has no sandbox, so Kubetail does not read your shell.")
	// ErrUnsupportedShell is an import from a shell whose environment
	// Kubetail cannot read.
	ErrUnsupportedShell = Refusal("Kubetail cannot read your shell's variables: it runs no posix command.")
	// ErrNotOffered is an import or a ShellValue of a name the shell's read
	// does not offer.
	ErrNotOffered = Refusal("Your shell does not offer that variable.")
)

// Service owns the env_vars table.
type Service struct {
	store            *sqlstmt.Set[stmtID]
	now              func() time.Time
	readAccountShell func(context.Context) (map[string]string, error)
}

// Option configures a Service.
type Option func(*Service)

// WithAccountShellReader is the read of the account shell's environment an
// import offers from. Without it every import is refused.
func WithAccountShellReader(read func(context.Context) (map[string]string, error)) Option {
	return func(s *Service) { s.readAccountShell = read }
}

// New prepares the statements over the app's DB. now stamps each write.
func New(db *appdb.DB, now func() time.Time, opts ...Option) (*Service, error) {
	st, err := sqlstmt.Prepare[stmtID](context.Background(), db.Write.DB, db.Read.DB, statements)
	if err != nil {
		return nil, fmt.Errorf("prepare envvars statements: %w", err)
	}
	s := &Service{store: st, now: now}
	for _, opt := range opts {
		opt(s)
	}
	return s, nil
}

// Close releases the prepared statements.
func (s *Service) Close() error { return s.store.Close() }

// List is one scope's variables, in the order added.
func (s *Service) List(ctx context.Context, cluster apimeta.ClusterID) ([]Var, error) {
	return vars(ctx, s.store.Stmts(), stmtSelectScope, cluster)
}

// Value is the value of a scope's variable, a refused one's too. A list
// carries no value: the webview reads one only to show it.
func (s *Service) Value(ctx context.Context, cluster apimeta.ClusterID, name string) (string, error) {
	held, err := s.List(ctx, cluster)
	if err != nil {
		return "", err
	}
	v, ok := named(held, name)
	if !ok {
		return "", ErrNotSet
	}
	return v.Value, nil
}

// named is the variable of vars called name, false when there is none.
func named(vars []Var, name string) (Var, bool) {
	i := slices.IndexFunc(vars, func(v Var) bool { return v.Name == name })
	if i < 0 {
		return Var{}, false
	}
	return vars[i], true
}

// Set sets v's value and target, in its place when its scope lists the name,
// else at the scope's end. A variable Check refuses is its Refusal.
func (s *Service) Set(ctx context.Context, v Var) error {
	if err := Check(v.Name, v.Value, v.Target); err != nil {
		return err
	}
	at := s.now().UnixMilli()
	return s.store.InTx(ctx, func(st stmts) error {
		if v.ClusterID != "" {
			if err := checkCluster(ctx, st, v.ClusterID); err != nil {
				return err
			}
		}
		if done, err := update(ctx, st, v, at); err != nil || done {
			return err
		}
		if done, err := insert(ctx, st, v, at); err != nil || done {
			return err
		}
		return ErrFull
	})
}

// Remove removes a scope's variable, a refused one too.
func (s *Service) Remove(ctx context.Context, cluster apimeta.ClusterID, name string) error {
	done, err := remove(ctx, s.store.Stmts(), Var{ClusterID: cluster, Name: name})
	if err == nil && !done {
		return ErrNotSet
	}
	return err
}

// ShellCandidates is what the login shell offers for every cluster's
// sandboxed commands, by name (importable). Its values are kept for the
// request alone.
func (s *Service) ShellCandidates(ctx context.Context) ([]Var, error) {
	env, err := s.shellEnv(ctx)
	if err != nil {
		return nil, err
	}
	held, err := s.List(ctx, "")
	if err != nil {
		return nil, err
	}
	return importable(env, held), nil
}

// ShellValue is the value the login shell exports now for a name
// ShellCandidates offers, else ErrNotOffered. It runs the shell once.
func (s *Service) ShellValue(ctx context.Context, name string) (string, error) {
	offered, err := s.ShellCandidates(ctx)
	if err != nil {
		return "", err
	}
	v, ok := named(offered, name)
	if !ok {
		return "", ErrNotOffered
	}
	return v.Value, nil
}

// Import adds each name picked to every cluster's variables for sandboxed
// commands, with the value the login shell exports now. A name every cluster's
// scope holds keeps its value. All or nothing: a name the shell does not offer
// is ErrNotOffered, and an import that would overfill the scope ErrFull.
func (s *Service) Import(ctx context.Context, names []string) error {
	// No list can take more, so a longer one is refused before the shell runs.
	if len(names) > maxVars {
		return ErrFull
	}
	names = unique(names)
	env, err := s.shellEnv(ctx)
	if err != nil {
		return err
	}
	offered := importable(env, nil)
	picked := make([]Var, 0, len(names))
	for _, name := range names {
		v, ok := named(offered, name)
		if !ok {
			return ErrNotOffered
		}
		picked = append(picked, v)
	}
	at := s.now().UnixMilli()
	return s.store.InTx(ctx, func(st stmts) error {
		for _, v := range picked {
			held, err := holds(ctx, st, v)
			if err != nil {
				return err
			}
			if held {
				continue
			}
			done, err := insert(ctx, st, v, at)
			if err != nil {
				return err
			}
			if !done {
				return ErrFull
			}
		}
		return nil
	})
}

// unique is names with each one kept once, in the order first given.
func unique(names []string) []string {
	seen := map[string]bool{}
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		if seen[name] {
			return true
		}
		seen[name] = true
		return false
	})
}

// shellEnv is the login shell's environment, or why it was not read.
func (s *Service) shellEnv(ctx context.Context) (map[string]string, error) {
	if s.readAccountShell == nil {
		return nil, ErrNoShell
	}
	env, err := s.readAccountShell(ctx)
	if errors.Is(err, ErrUnsupportedShell) {
		return nil, err
	}
	if err != nil {
		return nil, Refusal("Your shell did not answer: " + err.Error() + ".")
	}
	return env, nil
}

// For is what a command of a chat on cluster is given, NAME=value: every
// cluster's variables in the order added, a cluster's own value replacing one
// of the same name in place, its other variables after. Only the variables
// whose target is the command's side of the sandbox, and none Check refuses
// for that side; a cluster's refused value still replaces every cluster's, so
// the command gets neither. cluster "" is a command with no cluster.
func (s *Service) For(ctx context.Context, cluster apimeta.ClusterID, sandboxed bool) ([]string, error) {
	target := Outside
	if sandboxed {
		target = Sandbox
	}
	all, err := vars(ctx, s.store.Stmts(), stmtSelectFor, cluster, target)
	if err != nil {
		return nil, err
	}
	env := []string{}
	place := map[string]int{}
	for _, v := range all {
		kv := v.Name + "=" + v.Value
		if Check(v.Name, v.Value, target) != nil {
			kv = "" // dropped below
		}
		if i, ok := place[v.Name]; ok {
			env[i] = kv
			continue
		}
		place[v.Name] = len(env)
		env = append(env, kv)
	}
	return slices.DeleteFunc(env, func(kv string) bool { return kv == "" }), nil
}

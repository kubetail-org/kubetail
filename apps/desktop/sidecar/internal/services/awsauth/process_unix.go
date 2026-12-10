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

//go:build unix

package awsauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/processcreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// quiet is cfg's credentials with a credential_process run by processProvider:
// the SDK's own command hands the helper the sidecar's stderr, which the host
// logs as is, and the helper's diagnostics can name accounts or hold a
// credential. A process the SDK runs as an assumed role's source is built
// inside the role's provider, out of reach, so that chain is none.
func quiet(cfg aws.Config) aws.CredentialsProvider {
	profile := sharedConfig(cfg)
	switch {
	case aws.IsCredentialsProvider(cfg.Credentials, (*processcreds.Provider)(nil)):
		return aws.NewCredentialsCache(processProvider{
			line: profile.CredentialProcess, timeout: processcreds.DefaultTimeout, waitDelay: helperWaitDelay,
		})
	case aws.IsCredentialsProvider(cfg.Credentials, (*stscreds.AssumeRoleProvider)(nil)) && runsProcess(profile):
		return nil
	}
	return cfg.Credentials
}

// sharedConfig is the profile LoadDefaultConfig read, its source profiles
// linked beneath it.
func sharedConfig(cfg aws.Config) config.SharedConfig {
	for _, source := range cfg.ConfigSources {
		if profile, ok := source.(config.SharedConfig); ok {
			return profile
		}
	}
	return config.SharedConfig{}
}

// usesSSO is whether profile, or a source profile it chains from, signs in
// through IAM Identity Center.
func usesSSO(profile config.SharedConfig) bool {
	for p := &profile; p != nil; p = p.Source {
		if p.SSOSessionName != "" || p.SSOStartURL != "" {
			return true
		}
	}
	return false
}

// runsProcess is whether the SDK resolves profile's role chain by a
// credential_process: the deepest source's, whose credentials it uses, when
// that profile holds no keys, which the SDK prefers.
func runsProcess(profile config.SharedConfig) bool {
	p := &profile
	for p.Source != nil {
		p = p.Source
	}
	return p.CredentialProcess != "" && !p.Credentials.HasKeys()
}

// helperWaitDelay is how long a helper's descendants may hold its output open,
// once it has exited or been killed, before the wait for it ends anyway.
const helperWaitDelay = 5 * time.Second

// processProvider runs a credential_process as the SDK's provider does,
// through sh, and reads its answer as the SDK does, but with no stdin and no
// stderr: the sidecar's stdin is the host's pipe, and its stderr the host's
// log. It starts through outside.Command, so it ends with the sidecar, in a
// session its forwarder leads: with no controlling terminal, a helper that
// would prompt fails at once rather than stopping for input, and the timeout
// kills its process group whole. A descendant that left the group keeps its
// output open no longer than waitDelay, so a hung helper never holds the
// service's turn.
type processProvider struct {
	line      string
	timeout   time.Duration
	waitDelay time.Duration
	// trustedShell is a test's stand-in for sandbox.TrustedShell; nil for it.
	trustedShell func(shell string) bool
}

// systemShell is the shell a helper's line runs under.
const systemShell = "/bin/sh"

// Retrieve runs the helper and answers the credentials it prints. No error
// carries the output, which can hold a key.
func (p processProvider) Retrieve(ctx context.Context) (aws.Credentials, error) {
	none := aws.Credentials{Source: processcreds.ProviderName}
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	cmd, err := p.command(ctx)
	if err != nil {
		return none, err
	}
	out, err := cmd.Output()
	if err != nil {
		return none, fmt.Errorf("credential_process: %w", err)
	}
	var resp processcreds.CredentialProcessResponse
	switch {
	case json.Unmarshal(out, &resp) != nil:
		return none, errors.New("credential_process: the output is not its JSON")
	case resp.Version != 1:
		return none, errors.New("credential_process: the output's Version is not 1")
	case resp.AccessKeyID == "" || resp.SecretAccessKey == "":
		return none, errors.New("credential_process: the output lacks a key")
	}
	creds := aws.Credentials{
		Source:          processcreds.ProviderName,
		AccessKeyID:     resp.AccessKeyID,
		SecretAccessKey: resp.SecretAccessKey,
		SessionToken:    resp.SessionToken,
		AccountID:       resp.AccountID,
	}
	if resp.Expiration != nil {
		creds.CanExpire, creds.Expires = true, *resp.Expiration
	}
	return creds, nil
}

// command is the helper's command, which ctx kills.
func (p processProvider) command(ctx context.Context) (*outside.Cmd, error) {
	// The system's sh by its path: one PATH names can lead anywhere. It runs
	// outside the sandbox, so only as a shell no sandboxed command can change.
	trusted := p.trustedShell
	if trusted == nil {
		trusted = sandbox.TrustedShell
	}
	ok, err := sandbox.Bounded(ctx, func() (bool, error) { return trusted(systemShell), nil })
	if err != nil {
		return nil, fmt.Errorf("credential_process: %w", err)
	}
	if !ok {
		return nil, errors.New("credential_process: " + systemShell + " is not a shell Kubetail runs outside the sandbox")
	}
	cmd, err := outside.Command(ctx, "", systemShell, "-c", p.line)
	if err != nil { // coverage:ignore trusted just found the shell
		return nil, err
	}
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = p.waitDelay
	return cmd, nil
}

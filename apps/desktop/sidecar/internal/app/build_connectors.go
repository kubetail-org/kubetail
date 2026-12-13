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
	"cmp"
	"context"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/lifecycle"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/oskeyring"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/aws"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/chatgpt"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/github"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/google"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/kubetailcloud"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/openrouter"
)

// buildConnectors builds the keyring and each connector over it.
func (b *builder) buildConnectors(context.Context) error {
	rt, cfg, db := b.rt, b.cfg, b.rt.DB

	// One keyring for every service, so they share its gate: a locked keyring
	// asks the user once for their reads, and none reads before a verified
	// host connects.
	b.keyring = cmp.Or(cfg.Keyring, oskeyring.NewAfter(cmp.Or(cfg.KeychainService, defaultKeychainService), cfg.HostVerified))
	keyring := b.keyring

	var err error
	rt.KubetailCloud, err = kubetailcloud.New(kubetailcloud.Config{
		DB:       db,
		Keyring:  keyring,
		Issuer:   cfg.OAuthIssuerURL,
		ClientID: cfg.OAuthClientID,
	})
	if err != nil { // coverage:ignore the statements prepare on the schema app.db was just migrated to
		return err
	}
	rt.add("kubetail cloud service", lifecycle.CloseFunc(func() error { rt.KubetailCloud.Close(); return nil }))

	rt.ChatGPT, err = chatgpt.New(chatgpt.Config{
		DB:         db,
		Keyring:    keyring,
		Issuer:     cmp.Or(cfg.ConnectorAuthURLs[chatgpt.ID], chatgpt.Issuer),
		APIBaseURL: cmp.Or(cfg.LLMBaseURLs[chatgpt.ID], chatgpt.APIBaseURL),
	})
	if err != nil { // coverage:ignore the statements prepare on the schema app.db was just migrated to
		return err
	}
	rt.add("chatgpt service", lifecycle.CloseFunc(func() error { rt.ChatGPT.Close(); return nil }))

	rt.OpenRouter, err = openrouter.New(openrouter.Config{
		Keyring:    keyring,
		AuthURL:    cmp.Or(cfg.ConnectorAuthURLs[openrouter.ID], openrouter.AuthURL),
		APIBaseURL: cmp.Or(cfg.LLMBaseURLs[openrouter.ID], openrouter.APIBaseURL),
	})
	if err != nil {
		return err
	}
	rt.add("openrouter service", lifecycle.CloseFunc(func() error { rt.OpenRouter.Close(); return nil }))

	rt.AWS, err = aws.New(aws.Config{
		Keyring:   keyring,
		SigninURL: cmp.Or(cfg.ConnectorAuthURLs[aws.ID], aws.SigninURL),
	})
	if err != nil {
		return err
	}
	rt.add("aws service", lifecycle.CloseFunc(func() error { rt.AWS.Close(); return nil }))

	rt.GitHub, err = github.New(github.Config{
		Keyring:  keyring,
		ClientID: cfg.GitHubClientID,
		AuthURL:  cmp.Or(cfg.ConnectorAuthURLs[github.ID], github.AuthURL),
		APIURL:   github.APIURL,
	})
	if err != nil {
		return err
	}
	rt.add("github service", lifecycle.CloseFunc(func() error { rt.GitHub.Close(); return nil }))

	rt.Google, err = google.New(google.Config{
		DB:           db,
		Keyring:      keyring,
		ClientID:     cfg.GoogleClientID,
		ClientSecret: cfg.GoogleClientSecret,
		APIBaseURL:   cmp.Or(cfg.LLMBaseURLs[google.ID], cfg.vertexBaseURL),
		Project:      cfg.googleProject,
	})
	if err != nil { // coverage:ignore the statements prepare on the schema app.db was just migrated to
		return err
	}
	rt.add("google service", lifecycle.CloseFunc(func() error { rt.Google.Close(); return nil }))
	return nil
}

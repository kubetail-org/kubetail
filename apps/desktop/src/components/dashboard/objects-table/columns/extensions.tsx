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

// Columns of the kinds that extend the API: definitions, aggregated servers and admission.
import { countColumn, kind, listColumn, statusColumn, textColumn } from './common';
import type { KindColumn } from './common';

type CRDBody = {
  spec?: {
    group?: string;
    scope?: string;
    names?: { kind?: string; plural?: string; shortNames?: string[] };
    versions?: { name?: string }[];
  };
};

const crdColumns: KindColumn<CRDBody>[] = [
  statusColumn('Status', 160),
  textColumn('Group', 200, (b) => b.spec?.group, { mono: true }),
  textColumn('Kind', 160, (b) => b.spec?.names?.kind),
  textColumn('Scope', 104, (b) => b.spec?.scope),
  listColumn('Versions', 128, (b) => b.spec?.versions?.map((v) => v.name)),
  textColumn('Plural', 160, (b) => b.spec?.names?.plural, { hidden: true }),
  listColumn('Short names', 128, (b) => b.spec?.names?.shortNames, { hidden: true }),
];

type APIServiceBody = {
  spec?: { group?: string; version?: string; service?: { namespace?: string; name?: string } };
};

const apiServiceColumns: KindColumn<APIServiceBody>[] = [
  statusColumn('Available', 224),
  // No service means the kube-apiserver serves the group itself.
  textColumn('Service', 224, (b) => {
    const s = b.spec?.service;
    if (!s) return 'Local';
    return s.namespace ? `${s.namespace}/${s.name ?? ''}` : s.name;
  }),
  textColumn('Group', 200, (b) => b.spec?.group, { hidden: true, mono: true }),
  textColumn('Version', 88, (b) => b.spec?.version, { hidden: true }),
];

type WebhookConfigurationBody = { webhooks?: { name?: string; failurePolicy?: string }[] };

const webhookColumns: KindColumn<WebhookConfigurationBody>[] = [
  countColumn('Webhooks', 88, (b) => b.webhooks?.length ?? 0),
  listColumn('Webhook names', 256, (b) => b.webhooks?.map((w) => w.name), {
    hidden: true,
    mono: true,
  }),
  listColumn('Failure policies', 136, (b) => b.webhooks?.map((w) => w.failurePolicy), {
    hidden: true,
  }),
];

type PolicyBody = {
  spec?: {
    validations?: unknown[];
    paramKind?: { apiVersion?: string; kind?: string };
    failurePolicy?: string;
  };
};

const policyColumns: KindColumn<PolicyBody>[] = [
  countColumn('Validations', 96, (b) => b.spec?.validations?.length ?? 0),
  // kubectl's form: apiVersion/kind.
  textColumn('Param kind', 192, (b) => {
    const p = b.spec?.paramKind;
    return p?.kind && (p.apiVersion ? `${p.apiVersion}/${p.kind}` : p.kind);
  }),
  textColumn('Failure policy', 120, (b) => b.spec?.failurePolicy, { hidden: true }),
];

type PolicyBindingBody = {
  spec?: {
    policyName?: string;
    paramRef?: { namespace?: string; name?: string };
    validationActions?: string[];
  };
};

const policyBindingColumns: KindColumn<PolicyBindingBody>[] = [
  textColumn('Policy', 200, (b) => b.spec?.policyName),
  // A ref by selector has no name; it reads as absent, as kubectl prints it.
  textColumn('Param ref', 192, (b) => {
    const p = b.spec?.paramRef;
    return p?.name && (p.namespace ? `${p.namespace}/${p.name}` : p.name);
  }),
  listColumn('Validation actions', 160, (b) => b.spec?.validationActions, { hidden: true }),
];

const ADMISSION = 'admissionregistration.k8s.io/v1';

export const extensionKinds = [
  kind('apiextensions.k8s.io/v1', 'customresourcedefinitions', crdColumns),
  kind('apiregistration.k8s.io/v1', 'apiservices', apiServiceColumns),
  kind(ADMISSION, 'mutatingwebhookconfigurations', webhookColumns),
  kind(ADMISSION, 'validatingwebhookconfigurations', webhookColumns),
  kind(ADMISSION, 'validatingadmissionpolicies', policyColumns),
  kind(ADMISSION, 'validatingadmissionpolicybindings', policyBindingColumns),
];

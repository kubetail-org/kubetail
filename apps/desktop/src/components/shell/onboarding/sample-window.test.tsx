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

import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { SampleWindow } from './sample-window';

const MODEL = { label: 'GPT-5.5', effort: 'Medium', provider: 'ChatGPT' };
const CLUSTERS = [
  { id: 'a', name: 'minikube', enabled: true },
  { id: 'c', name: 'staging', enabled: false },
];

const sample = () => screen.getByTestId('sample-window');

describe('SampleWindow', () => {
  it('is a picture: hidden from assistive tech, with nothing to press', () => {
    render(<SampleWindow scene="welcome" />);
    expect(sample()).toHaveAttribute('aria-hidden', 'true');
    expect(sample().querySelector('button, input, a')).toBeNull();
    expect(sample()).toHaveTextContent('');
  });

  it('numbers where each of the three steps lands', () => {
    render(<SampleWindow scene="steps" model={MODEL} cluster="minikube" />);
    expect(sample()).toHaveTextContent('123');
    // A transform would start a stacking context, sinking a marker under the outlines.
    expect(sample().querySelector('[class*="translate"]')).toBeNull();
    // The preview draws no choice yet.
    expect(sample()).not.toHaveTextContent('GPT-5.5');
  });

  it('points at the model slot, then names the model connected', () => {
    const { rerender } = render(<SampleWindow scene="model" />);
    expect(sample()).toHaveTextContent('Your model shows here, under the chat box');
    rerender(<SampleWindow scene="model" model={MODEL} />);
    expect(sample()).toHaveTextContent('GPT-5.5 Medium');
    expect(sample()).toHaveTextContent('GPT-5.5 via ChatGPT');
  });

  it('opens the omnibox on the clusters, the ones turned off dimmed', () => {
    render(<SampleWindow scene="clusters" model={MODEL} clusters={CLUSTERS} cluster="minikube" />);
    expect(sample()).toHaveTextContent('Your clusters live in the omnibox');
    expect(screen.getAllByText('minikube')).toHaveLength(2);
    expect(screen.getByText('staging')).toHaveClass('text-input');
  });

  it('keeps the omnibox a skeleton until there is a cluster to show', () => {
    render(<SampleWindow scene="clusters" clusters={[]} />);
    expect(sample()).not.toHaveTextContent('minikube');
  });

  it('draws the question in the chat box, and the switch to the cluster it names', () => {
    const { rerender } = render(<SampleWindow scene="question" cluster="minikube" />);
    expect(sample()).toHaveTextContent('Ask your cluster anything.');
    expect(sample()).not.toHaveTextContent('Switched to');
    rerender(<SampleWindow scene="question" cluster="minikube" switched question="Why is minikube slow?" />);
    expect(sample()).toHaveTextContent('Why is minikube slow?');
    expect(sample()).toHaveTextContent('Switched to minikube');
  });
});

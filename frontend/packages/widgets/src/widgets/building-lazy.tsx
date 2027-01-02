// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building widget's registration: descriptor eager, component lazy, in a chunk of its own, so a board
// without a building never downloads it. Preview: it may change in a minor release.

import { defineWidget } from '@devicechain/widget-sdk';

import { builtinWidgetDescriptors } from '../builtin-descriptors';
import { ChunkLoadingFrame, lazyChunk } from './lazy-chunk';

const chunk = lazyChunk<typeof import('./building'), null>(() => import('./building'));

export const buildingWidget = defineWidget({
  descriptor: builtinWidgetDescriptors['building'],
  implementation: { kind: 'trusted-react', component: chunk.component('Building', undefined, ChunkLoadingFrame) },
});

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { defineWidget } from '@devicechain/widget-sdk';

import { lazyChunk } from './lazy-chunk';

const chunk = lazyChunk<typeof import('./entity-info')>(() => import('./entity-info'));

export const entityInfoWidget = defineWidget({
  descriptor: {
    id: 'devicechain/entity-info',
    version: '1.0.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Device information', category: 'Telemetry', titleId: 'widgetTypeEntityInfo', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ['device', 'slot'] },
    binding: { presence: { const: true } },
    options: {
      title: { kind: 'string', label: 'Title', labelId: 'widgetLabelTitle', doc: 'Heading shown in the widget frame.' },
      attributes: {
        kind: 'list',
        maxItems: 24,
        ordered: true,
        label: 'Metadata attributes',
        labelId: 'widgetLabelEntityAttributes',
        doc: 'Device metadata attributes shown on the card, in order.',
        item: {
          key: { kind: 'string', required: true, label: 'Metadata key', labelId: 'widgetLabelMetadataKey', doc: 'Top-level key in the device metadata JSON object.' },
          label: { kind: 'string', label: 'Heading', labelId: 'widgetLabelColumnHeading', doc: 'Label for the attribute. Defaults to the exact metadata key.' },
        },
      },
    },
    defaults: {},
    interactions: {},
    layout: { defaultSpan: { cols: 4, rows: 5 }, minSpan: { cols: 3, rows: 3 } },
  },
  implementation: { kind: 'trusted-react', component: chunk.component('EntityInfo') },
});

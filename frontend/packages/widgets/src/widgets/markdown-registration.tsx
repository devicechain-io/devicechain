// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { defineWidget } from '@devicechain/widget-sdk';
import { ChunkLoadingFrame, lazyChunk } from './lazy-chunk';

const markdown = /* @__PURE__ */ lazyChunk(() => import('./markdown'));
const MarkdownComponent = /* @__PURE__ */ markdown.component<null>('Markdown', undefined, ChunkLoadingFrame);

// Namespaced so adding a widget does not widen the public built-in WidgetType union.
export const markdownWidget = /* @__PURE__ */ defineWidget({
  descriptor: {
    id: 'devicechain/markdown',
    version: '1.0.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Markdown', category: 'Static', categoryId: 'widgetCategoryStatic' },
    channel: 'none',
    datasource: { mode: 'none' },
    binding: {},
    interactions: {},
    options: {
      title: { kind: 'string', labelId: 'widgetLabelTitle', doc: 'Optional title shown above the Markdown.' },
      text: {
        kind: 'string',
        label: 'Markdown text',
        labelId: 'widgetLabelMarkdownText',
        help: 'Use Markdown for headings, lists, emphasis, code and HTTPS links.',
        helpId: 'widgetHintMarkdownText',
        control: 'multiline',
        doc: 'CommonMark text. Raw HTML is discarded. Links must use absolute HTTPS URLs.',
      },
    },
    defaults: {},
    layout: { defaultSpan: { cols: 4, rows: 3 }, minSpan: { cols: 1, rows: 1 } },
  },
  implementation: { kind: 'trusted-react', component: MarkdownComponent },
});

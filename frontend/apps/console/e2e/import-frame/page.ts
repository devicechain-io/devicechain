// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readFile } from '@/routes/buildings/ifc/read-file';

const cancel = new AbortController();
const gate = {
  read: (text: string, longestMs?: number) => readFile(new Blob([text]), cancel.signal, longestMs),
  cancel: () => cancel.abort(),
};
export type Gate = typeof gate;
Object.assign(window, { gate });

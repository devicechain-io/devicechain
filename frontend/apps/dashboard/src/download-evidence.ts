// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { strToU8, zipSync } from 'fflate';

export async function downloadEvidence(snapshot: { name: string; files: { name: string; data: Blob | string }[] }): Promise<void> {
  const files = await Promise.all(snapshot.files.map(async ({ name, data }) =>
    [name, typeof data === 'string' ? strToU8(data) : new Uint8Array(await data.arrayBuffer())] as const,
  ));
  const zip = new Uint8Array(zipSync(Object.fromEntries(files), { level: 0 }));
  const url = URL.createObjectURL(new Blob([zip], { type: 'application/zip' }));
  const link = document.createElement('a');
  link.href = url;
  link.download = `${snapshot.name}.zip`;
  document.body.appendChild(link);
  try {
    link.click();
  } finally {
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  }
}

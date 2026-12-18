// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { safeFileStem, toCsv } from './export-csv';
import { fileStamp } from './export-menu';
import type { WidgetExportTable } from './widget-export';

export function captureBoard(title: string, snapshots: readonly {
  title?: string;
  png?: string | null;
  rows?: WidgetExportTable | null;
}[]): { name: string; files: { name: string; data: Blob | string }[] } {
  const stamp = fileStamp(new Date());
  return {
    name: `${safeFileStem(title, 'dashboard')}-${stamp}`,
    files: snapshots.flatMap(({ title, png, rows }, index) => {
      const files: { name: string; data: Blob | string }[] = [];
      // The ordinal keeps identical widget titles and case-insensitive paths distinct.
      const stem = `${index + 1}-${safeFileStem(rows?.name ?? `${title ?? 'widget'}-${stamp}`)}`;
      if (rows) files.push({ name: `${stem}.csv`, data: String.fromCharCode(0xfeff) + toCsv(rows) });
      if (png) {
        const prefix = 'data:image/png;base64,';
        if (!png.startsWith(prefix) || png.length === prefix.length) throw new Error('Invalid chart image');
        const bytes = Uint8Array.from(atob(png.slice(prefix.length)), (character) => character.charCodeAt(0));
        files.push({ name: `${stem}.png`, data: new Blob([bytes], { type: 'image/png' }) });
      }
      return files;
    }),
  };
}

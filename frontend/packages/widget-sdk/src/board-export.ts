// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, createElement, type ReactNode } from 'react';
import type { WidgetImageSource } from './context';
import { opaqueBackground } from './export-background';
import type { WidgetExportResult } from './widget-export';

interface ExportFrame {
  element: HTMLElement;
  title?: string;
  rows?: () => WidgetExportResult;
  image?: WidgetImageSource;
}

export const BoardExportContext = createContext<((frame: ExportFrame) => () => void) | undefined>(undefined);

/** Collect export capabilities from the widget frames mounted under this board's provider. */
export function createBoardExport() {
  const frames = new Set<ExportFrame>();
  const register = (frame: ExportFrame) => {
    frames.add(frame);
    return () => { frames.delete(frame); };
  };
  return {
    Provider({ children }: { children: ReactNode }) {
      return createElement(BoardExportContext.Provider, { value: register }, children);
    },
    /** Capture the rendered widget state at the moment this is called. */
    async capture(title: string): Promise<{ name: string; files: { name: string; data: Blob | string }[] }> {
      const visible = [...frames].filter(({ element }) =>
        element.isConnected && element.getClientRects().length > 0 && getComputedStyle(element).visibility === 'visible',
      );
      // Ask the frames immediately, before loading the encoder or waiting for a CSV.
      const [snapshots, { captureBoard }] = await Promise.all([
        Promise.all(visible.map(async ({ element, title, rows, image }) => {
          const png = image?.({ backgroundColor: opaqueBackground(element) });
          if (image && !png) throw new Error('Chart image is unavailable');
          return { title, png, rows: await rows?.() };
        })),
        import('./board-export-files'),
      ]);
      return captureBoard(title, snapshots);
    },
  };
}


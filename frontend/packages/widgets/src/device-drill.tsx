// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Button } from './controls/base';
import { isValidToken } from '@devicechain/client';
import type { WidgetInstance } from '@devicechain/dashboards';
import { css, fontVar, optString, spaceVar, useWidgetSelect, viewerLocale } from '@devicechain/widget-sdk';
import type { ReactNode } from 'react';

import { openBoardLabel, useOpenBoard } from './board-navigation';

// Keep the entity selector's prompts in its lazy chunk.
function deviceSelectLabel(token: string): string {
  switch (viewerLocale()?.toLowerCase().split('-')[0]) {
    case 'es': return `Seleccionar ${token}`;
    case 'zh': return `选择 ${token}`;
    case 'de': return `${token} auswählen`;
    default: return `Select ${token}`;
  }
}

export function DeviceDrill({ widget, children, boardLink = true }: { widget: WidgetInstance; children: ReactNode; boardLink?: boolean }) {
  const select = useWidgetSelect();
  const openBoard = useOpenBoard(widget);
  const slot = optString(widget.options, 'selectionTarget')?.trim();
  // A resolved slot can supply a device. A group, anchor or unbound widget cannot pick one.
  if (!select || !slot || widget.datasource?.kind !== 'device') return children;
  const { deviceToken } = widget.datasource;
  if (!isValidToken(deviceToken)) return children;
  const choose = () => select({ slot, binding: { kind: 'device', deviceToken } });
  const linked = boardLink && openBoard;

  return (
    <div style={{ display: 'grid', gridTemplateRows: 'minmax(0, 1fr) auto', height: '100%', minWidth: 0 }}>
      {children}
      <Button
        type="button"
        onClick={linked ? () => linked(deviceToken) : choose}
        style={{
          fontSize: fontVar('sm'), color: css('foreground'), background: css('card'),
          border: `1px solid ${css('border')}`, margin: spaceVar(1), padding: spaceVar(1),
          cursor: 'pointer', overflowWrap: 'anywhere',
        }}
      >
        {linked ? openBoardLabel() : deviceSelectLabel(deviceToken)}
      </Button>
    </div>
  );
}

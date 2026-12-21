// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { viewerLocale } from '@devicechain/widget-sdk';
import { Fragment, useEffect, useRef } from 'react';
import { Button, TableButton } from './controls/base';

export function stateWords() {
  switch (viewerLocale()?.toLowerCase().split('-')[0]) {
    case 'de': return { path: 'Dashboard-Pfad', back: 'Zurück', root: 'Übersicht', open: 'Detailansicht öffnen', refused: 'Diese Detailansicht ist nicht verfügbar.', checking: 'Gerätezugriff wird geprüft…' };
    case 'es': return { path: 'Ruta del panel', back: 'Atrás', root: 'Resumen', open: 'Abrir vista de detalle', refused: 'Esta vista de detalle no está disponible.', checking: 'Comprobando el acceso al dispositivo…' };
    case 'zh': return { path: '仪表板路径', back: '返回', root: '概览', open: '打开详情视图', refused: '此详情视图不可用。', checking: '正在检查设备访问权限…' };
    default: return { path: 'Dashboard path', back: 'Back', root: 'Overview', open: 'Open detail view', refused: 'This detail view is unavailable.', checking: 'Checking device access…' };
  }
}

export function StateBreadcrumbs({ root, names, pop }: {
  root: string;
  names: string[];
  pop: (depth: number) => void;
}) {
  const words = stateWords();
  const current = useRef<HTMLSpanElement>(null);
  const depth = names.length;
  useEffect(() => { current.current?.focus(); }, [depth]);
  return (
    <nav aria-label={words.path} style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center', padding: 8 }}>
      <Button onClick={() => pop(Math.max(0, depth - 1))}>{words.back}</Button>
      {[root || words.root, ...names].map((name, index) => (
        <Fragment key={index}>
          {index > 0 && <span aria-hidden="true">›</span>}
          {index === depth && depth > 0
            ? <span ref={current} tabIndex={-1} aria-current="page">{name}</span>
            : <TableButton onClick={() => pop(index)}>{name}</TableButton>}
        </Fragment>
      ))}
    </nav>
  );
}

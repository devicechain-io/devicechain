// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { parseDashboardDefinition, SyntheticDataSource } from '@devicechain/dashboards';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import i18n from '@/i18n/config';
import '@/i18n/lazy/dashboards';
import BroadcastEditor from './BroadcastEditor';

vi.mock('@devicechain/host-widgets/broadcast', () => ({
  default: ({ show }: { show: { scenes: { title: string }[] } }) => <div>{show.scenes[0].title}</div>,
}));

afterEach(cleanup);
const definition = parseDashboardDefinition({
  schemaVersion: 3, title: 'Cold Storage',
  widgets: [{ id: 'pressure', type: 'latest-card', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 2, rows: 2 } },
    options: { title: 'Discharge pressure' } }],
});
const t = (key: string) => i18n.t(key, { ns: 'dashboards' });

it('authors and previews reordered scenes, then applies one optional show to the working board', async () => {
  await i18n.changeLanguage('en');
  const apply = vi.fn();
  render(<BroadcastEditor renderer={{ definition, hub: new SyntheticDataSource() }} close={vi.fn()} apply={apply} />);
  const dialog = within(screen.getByRole('dialog'));
  fireEvent.click(dialog.getByLabelText(t('broadcastEnable')));
  fireEvent.click(dialog.getByRole('button', { name: t('broadcastAdd') }));
  fireEvent.change(dialog.getByLabelText(t('broadcastTitle')), { target: { value: 'Pressure check' } });
  fireEvent.change(dialog.getByLabelText(new RegExp(`^${t('broadcastDuration').replace(/[()]/g, '\\$&')}`)), { target: { value: '16' } });
  fireEvent.click(dialog.getByLabelText('Discharge pressure'));
  fireEvent.click(dialog.getByRole('button', { name: t('broadcastEarlier') }));
  fireEvent.click(dialog.getByLabelText(t('broadcastCut')));
  fireEvent.click(dialog.getByRole('button', { name: new RegExp(t('broadcastMinimum')) }));
  fireEvent.click(screen.getByText(t('broadcastSeverity_CRITICAL')));
  fireEvent.click(dialog.getByRole('button', { name: t('broadcastPreview') }));
  expect(dialog.getByText('Pressure check')).toBeTruthy();
  expect(apply).not.toHaveBeenCalled();
  fireEvent.click(dialog.getByRole('button', { name: t('broadcastApply') }));
  expect(apply).toHaveBeenCalledExactlyOnceWith({
    scenes: [
      { title: 'Pressure check', durationSeconds: 16, transition: 'pan', widgetIds: ['pressure'] },
      { title: 'Cold Storage', durationSeconds: 12, transition: 'push' },
    ],
    alarm: { minimumSeverity: 'CRITICAL', holdSeconds: 8 },
  });
});

it('uses no native select, number, range or date controls', async () => {
  await i18n.changeLanguage('en');
  render(<BroadcastEditor renderer={{ definition, hub: new SyntheticDataSource() }} close={vi.fn()} apply={vi.fn()} />);
  const dialog = screen.getByRole('dialog');
  fireEvent.click(within(dialog).getByLabelText(t('broadcastEnable')));
  fireEvent.click(within(dialog).getByLabelText(t('broadcastCut')));
  expect(dialog.querySelectorAll('select, input[type="number"], input[type="range"], input[type="date"], input[type="time"], details, progress')).toHaveLength(0);
});

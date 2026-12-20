// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ToastProvider } from '@/components/ui/toast';
import { DeviceESIMPanel } from './DeviceESIMPanel';

const EID = '89049032005008882600033489531234';
const ICCID = '8949226900001234567';

const inventory = (source: 'DEVICE_REPORT' | 'OPERATOR_SEED', eid = EID, iccid = ICCID) => ({
  eid, iccid, activeProfile: 'primary', connectivityProvider: 'Acme Mobile', source,
  observedAt: '2026-12-01T10:00:00Z',
}) as never;

function show(props: Partial<Parameters<typeof DeviceESIMPanel>[0]>) {
  return render(
    <ToastProvider>
      <DeviceESIMPanel token="dev-1" inventory={inventory('OPERATOR_SEED')} canReadIdentifiers canRecord
        onRefresh={vi.fn()} {...props} />
    </ToastProvider>,
  );
}

describe('DeviceESIMPanel', () => {
  afterEach(cleanup);

  it('shows only the last four digits to a caller without identifier access, whatever it was served', () => {
    const { container } = show({ canReadIdentifiers: false, canRecord: false });
    expect(container.textContent).not.toContain(EID);
    expect(container.textContent).not.toContain(ICCID);
    expect(container.textContent).toContain('****1234');
    expect(container.textContent).toContain('****4567');
  });

  it('shows full identifiers to a caller with access', () => {
    const { container } = show({});
    expect(container.textContent).toContain(EID);
    expect(container.textContent).toContain(ICCID);
  });

  it('offers no way to record without write access, and none over a device report', () => {
    show({ canRecord: false });
    expect(screen.queryByRole('button', { name: /record/i })).toBeNull();
    cleanup();
    show({ inventory: inventory('DEVICE_REPORT') });
    expect(screen.queryByRole('button', { name: /record/i })).toBeNull();
  });
});

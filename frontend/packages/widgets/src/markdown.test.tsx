// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { addWidget, parseDashboardDefinition, serializeDefinition, type WidgetDataSource } from '@devicechain/dashboards';
import { createWidgetRegistry, css } from '@devicechain/widget-sdk';
import { cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { DashboardRenderer } from './dashboard-renderer';
import { Label } from './widgets/label';
import { markdownWidget } from './widgets/markdown-registration';

afterEach(cleanup);

function renderNotes(text: string, title = 'Operating notes') {
  const registry = createWidgetRegistry([markdownWidget]);
  const { definition } = addWidget(parseDashboardDefinition({ widgets: [] }), markdownWidget.descriptor);
  definition.widgets[0].options = { title, text };
  const stored = parseDashboardDefinition(JSON.parse(serializeDefinition(definition)), { catalog: registry.catalog });
  const hub: WidgetDataSource = {
    subscribeWidget: vi.fn(),
    subscribeAlarms: vi.fn(),
    subscribeCommands: vi.fn(),
    subscribeLocations: vi.fn(),
    isDatasourceAvailable: vi.fn(),
  };
  const view = render(<DashboardRenderer definition={stored} hub={hub} registry={registry} />);
  return { ...view, hub };
}

describe('Markdown widget', () => {
  it('round-trips a saved widget and presents formatted text and HTTPS links without asking for data', async () => {
    const { hub } = renderNotes('# Shift handover\n\n1. Check **HVAC**\n2. Read [Manual][doc]\n\n[doc]: HTTPS://example.test/manual');
    const region = await screen.findByRole('region', { name: 'Operating notes' });
    expect(region.style.color).toBe(css('foreground'));
    expect(region.tabIndex).toBe(0);
    expect(within(region).getByRole('heading', { level: 1, name: 'Shift handover' })).toBeTruthy();
    expect(within(region).getAllByRole('listitem')).toHaveLength(2);
    expect(within(region).getByText('HVAC').tagName).toBe('STRONG');
    expect(within(region).getByRole('link', { name: 'Manual' }).getAttribute('href')).toBe('https://example.test/manual');
    expect(hub.subscribeWidget).not.toHaveBeenCalled();
    expect(hub.isDatasourceAvailable).not.toHaveBeenCalled();
  });

  it('drops executable and ordinary raw HTML and blocks every non-HTTPS link after parsing', async () => {
    const { container } = renderNotes([
      '<script>window.marker = 1</script>',
      '<div onclick="alert(1)">raw element</div>',
      'Inline <em>content</em> <img src="https://attacker.test/" onerror="alert(1)">',
      '[http](http://example.test) [relative](/path) [protocol-relative](//example.test)',
      '[bad](jav&#97;script:alert%281%29) [data](data:text/html,test) [mail](mailto:a@b.test)',
      '[bad reference][payload] [good](https://example.test/safe) ![external image](https://attacker.test/pixel)',
      '[payload]: javascript:alert%281%29',
    ].join('\n\n'));
    const region = await screen.findByRole('region', { name: 'Operating notes' });
    expect(container.querySelector('script, [onclick], [onerror], img, em')).toBeNull();
    expect(region.textContent).not.toContain('raw element');
    expect(region.textContent).not.toContain('window.marker');
    expect(region.textContent).toContain('bad reference');
    expect(region.textContent).toContain('external image');
    expect(within(region).getAllByRole('link').map((link) => link.getAttribute('href'))).toEqual(['https://example.test/safe']);
  });

  it('leaves Markdown syntax in an existing label as literal text', () => {
    const { container } = render(<Label widget={{
      id: 'label', type: 'label', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 1, rows: 1 } },
      options: { text: '**Literal** [link](https://example.test)' },
    }} data={null} />);
    expect(screen.getByText('**Literal** [link](https://example.test)')).toBeTruthy();
    expect(container.querySelector('strong, a')).toBeNull();
  });
});

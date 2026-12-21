// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, render } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';

import { WidgetBodySizeProvider } from './context';
import { lastValueHint, WidgetEmptyState, widgetEmptyStrings, type WidgetEmptyKind } from './empty-state';

afterEach(cleanup);

const KINDS: WidgetEmptyKind[] = ['unbound', 'not-reported', 'no-data', 'forbidden', 'error'];

describe('the explained empty state', () => {
  it('says which of the five it is, in a title and a sentence', () => {
    const titles = new Set<string>();
    for (const kind of KINDS) {
      const { container, unmount } = render(<WidgetEmptyState kind={kind} measurement="temperature" locale="en" />);
      const root = container.querySelector(`[data-empty-state="${kind}"]`);
      expect(root, kind).not.toBeNull();
      titles.add(root!.querySelector('[data-empty-title]')!.textContent!);
      expect(root!.querySelector('[data-empty-detail]')!.textContent!.length).toBeGreaterThan(10);
      unmount();
    }
    expect(titles.size).toBe(KINDS.length);
  });

  it('names the measurement a profile does not declare, and the one with nothing in range', () => {
    const a = render(<WidgetEmptyState kind="not-reported" measurement="fuel_level" locale="en" />);
    expect(a.container.querySelector('[data-empty-detail]')!.textContent).toContain('"fuel_level"');
    a.unmount();
    const b = render(<WidgetEmptyState kind="no-data" measurement="fuel_level" hint="Last value 4 · 3 days ago" locale="en" />);
    expect(b.container.querySelector('[data-empty-detail]')!.textContent).toContain('"fuel_level"');
    expect(b.container.querySelector('[data-empty-hint]')!.textContent).toBe('Last value 4 · 3 days ago');
  });

  it('is neutral: no warning glyph and no severity colour', () => {
    for (const kind of KINDS) {
      const { container, unmount } = render(<WidgetEmptyState kind={kind} />);
      const root = container.firstElementChild as HTMLElement;
      expect(root.textContent).not.toMatch(/[⚠!]/);
      expect(root.style.color).toBe('hsl(var(--muted-foreground))');
      expect(root.getAttribute('role')).toBe('status');
      unmount();
    }
  });

  it('speaks Spanish for an es viewer', () => {
    const { container } = render(<WidgetEmptyState kind="no-data" measurement="t" locale="es-MX" />);
    expect(container.querySelector('[data-empty-title]')!.textContent).toBe('Sin datos en este rango');
    expect(widgetEmptyStrings('es').forbidden.title).toBe('Sin acceso');
    expect(lastValueHint('4', 'hace 3 d', 'es')).toBe('Último valor 4 · hace 3 d');
  });

  it('explains every empty state in Chinese and preserves measurement names', () => {
    for (const kind of KINDS) {
      const { container, unmount } = render(<WidgetEmptyState kind={kind} measurement="fuel_level" locale="zh-CN" />);
      expect(container.querySelector('[data-empty-title]')!.textContent).toMatch(/[\u3400-\u9fff]/u);
      expect(container.querySelector('[data-empty-detail]')!.textContent).toMatch(/[\u3400-\u9fff]/u);
      if (kind === 'not-reported' || kind === 'no-data') expect(container.textContent).toContain('fuel_level');
      unmount();
    }
    expect(lastValueHint('4', '3天前', 'zh-CN')).toBe('上次读数 4 · 3天前');
  });

  it('gives way to the title as the widget shrinks: the sentence, then the hint, then the glyph', () => {
    const at = (width: number, height: number) =>
      render(
        <WidgetBodySizeProvider size={{ width, height }}>
          <WidgetEmptyState kind="no-data" hint="h" locale="en" />
        </WidgetBodySizeProvider>,
      );
    const roomy = at(300, 200);
    expect(roomy.container.querySelector('[data-empty-hint]')).not.toBeNull();
    expect(roomy.container.querySelector('[aria-hidden]')).not.toBeNull();
    roomy.unmount();
    const medium = at(300, 90);
    expect(medium.container.querySelector('[data-empty-detail]')).not.toBeNull();
    expect(medium.container.querySelector('[data-empty-hint]')).toBeNull();
    medium.unmount();
    const tiny = at(120, 40);
    expect(tiny.container.querySelector('[data-empty-title]')).not.toBeNull();
    expect(tiny.container.querySelector('[data-empty-detail]')).toBeNull();
    expect(tiny.container.querySelector('[aria-hidden]')).toBeNull();
  });

  // Nothing is clipped, so nothing needs a tooltip: the text is whole and the browser's own title is gone.
  for (const theme of ['light', 'dark']) {
    it(`keeps the whole text visible and carries no native title (${theme})`, () => {
      const { container } = render(
        <div data-theme={theme}>
          <WidgetBodySizeProvider size={{ width: 300, height: 200 }}>
            <WidgetEmptyState kind="not-reported" measurement="fuel_level" hint="Last value 4" locale="en" />
          </WidgetBodySizeProvider>
        </div>,
      );
      expect(container.querySelector('[data-empty-state]')!.hasAttribute('title')).toBe(false);
      for (const sel of ['[data-empty-title]', '[data-empty-detail]', '[data-empty-hint]']) {
        const el = container.querySelector<HTMLElement>(sel)!;
        expect(el.style.overflow, sel).toBe('');
        expect(el.style.getPropertyValue('-webkit-line-clamp'), sel).toBe('');
      }
    });
  }

  it('drops the glyph in a card too short to hold it above a wrapped title, and tightens its padding', () => {
    const at = (height: number) =>
      render(
        <WidgetBodySizeProvider size={{ width: 120, height }}>
          <WidgetEmptyState kind="not-reported" locale="en" />
        </WidgetBodySizeProvider>,
      );
    const pads = new Map<number, string>();
    for (const [height, glyph, padded] of [[50, false, false], [70, false, true], [120, true, true]] as const) {
      const { container, unmount } = at(height);
      expect(container.querySelector('[aria-hidden]') !== null, `${height} glyph`).toBe(glyph);
      const pad = (container.querySelector('[data-empty-state]') as HTMLElement).style.padding;
      pads.set(height, pad);
      void padded;
      unmount();
    }
    expect(pads.get(50)).not.toBe(pads.get(120));
    expect(pads.get(70)).toBe(pads.get(120));
  });
});

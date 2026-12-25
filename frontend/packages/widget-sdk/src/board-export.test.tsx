// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { createBoardExport } from './board-export';
import { useRegisterWidgetImage } from './context';
import { WidgetFrame } from './frame';

afterEach(cleanup);

it('captures only visible mounted frames, including a titleless chart, at click time', async () => {
  const evidence = createBoardExport();
  const chartImage = vi.fn(() => 'data:image/png;base64,iVBORw0KGgo=');
  const hiddenRows = vi.fn(() => ({ name: 'hidden', columns: ['Hidden'], rows: [[999]] }));
  const rows = (reading: number) => ({ name: 'pump-2-fixed-hour', columns: ['Name', 'Value'], rows: [['=metric', reading]] });

  function Chart() {
    useRegisterWidgetImage(chartImage);
    return <div>Chart</div>;
  }
  function Board({ reading, extra }: { reading: number; extra: boolean }) {
    return (
      <evidence.Provider>
        <div style={{ backgroundColor: 'rgb(10, 20, 30)' }}>
          <WidgetFrame><Chart /></WidgetFrame>
          <WidgetFrame title="History" exportRows={() => rows(reading)}><div>History rows</div></WidgetFrame>
          <section style={{ display: 'none' }}><WidgetFrame exportRows={hiddenRows}><div>Hidden rows</div></WidgetFrame></section>
          {extra && <WidgetFrame exportRows={hiddenRows}><div>Previous selection</div></WidgetFrame>}
        </div>
      </evidence.Provider>
    );
  }
  const view = render(<Board reading={7} extra />);
  view.rerender(<Board reading={42} extra={false} />);
  for (const label of ['Chart', 'History rows']) {
    const frame = screen.getByText(label).closest('[data-widget-body]')!.parentElement!;
    vi.spyOn(frame, 'getClientRects').mockReturnValue([new DOMRect(0, 0, 100, 100)] as unknown as DOMRectList);
  }
  const captured = evidence.capture('Operations');
  view.rerender(<Board reading={91} extra={false} />);
  const snapshot = await captured;
  expect(hiddenRows).not.toHaveBeenCalled();
  expect(chartImage).toHaveBeenCalledWith({ backgroundColor: 'rgb(10, 20, 30)' });
  expect(snapshot.files.map(({ name }) => name.split('.').pop()).sort()).toEqual(['csv', 'png']);
  expect(snapshot.files.find(({ name }) => name.endsWith('.csv'))).toEqual({
    name: expect.stringMatching(/pump-2-fixed-hour\.csv$/),
    data: '\uFEFFName,Value\r\n\'=metric,42\r\n',
  });
  expect(Array.from(new Uint8Array(await (snapshot.files.find(({ name }) => name.endsWith('.png'))!.data as Blob).arrayBuffer())))
    .toEqual([137, 80, 78, 71, 13, 10, 26, 10]);
});

it('rejects a board snapshot when a visible chart fails to produce its image', async () => {
  const evidence = createBoardExport();
  function Chart() {
    useRegisterWidgetImage(() => undefined);
    return <div>Missing image</div>;
  }
  render(<evidence.Provider><WidgetFrame><Chart /></WidgetFrame></evidence.Provider>);
  const frame = screen.getByText('Missing image').closest('[data-widget-body]')!.parentElement!;
  vi.spyOn(frame, 'getClientRects').mockReturnValue([new DOMRect(0, 0, 100, 100)] as unknown as DOMRectList);
  await expect(evidence.capture('Operations')).rejects.toThrow('Chart image is unavailable');
});

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { createPortal } from 'react-dom';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { afterEach, describe, expect, it } from 'vitest';
import { DataTable, DataTableBody, DataTableCell, DataTableLink, DataTableRow, dataTableLinkedRow } from './data-table';

afterEach(cleanup);

const Where = () => <p data-testid="where">{useLocation().pathname}</p>;

function renderRow() {
  render(
    <MemoryRouter>
      <Routes>
        <Route
          path="/"
          element={
            <DataTable>
              <DataTableBody>
                <DataTableRow {...dataTableLinkedRow}>
                  <DataTableCell>
                    <DataTableLink to="/detail/one">One</DataTableLink>
                  </DataTableCell>
                  <DataTableCell>plain text</DataTableCell>
                  <DataTableCell>
                    <button type="button">row action</button>
                    {createPortal(<p>question of the row</p>, document.body)}
                  </DataTableCell>
                </DataTableRow>
              </DataTableBody>
            </DataTable>
          }
        />
        <Route path="*" element={<Where />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe('a linked row', () => {
  it('is a row with a real link in it, not a button', () => {
    renderRow();
    expect(screen.getAllByRole('row')[0].getAttribute('role')).toBeNull();
    expect(screen.getAllByRole('row')[0].getAttribute('tabindex')).toBeNull();
    expect(screen.getByRole('link', { name: 'One' }).getAttribute('href')).toBe('/detail/one');
  });

  it('follows the link when a plain cell is clicked', () => {
    renderRow();
    fireEvent.click(screen.getByText('plain text'));
    expect(screen.getByTestId('where').textContent).toBe('/detail/one');
  });

  it('leaves a control inside the row alone', () => {
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'row action' }));
    expect(screen.queryByTestId('where')).toBeNull();
  });

  it('ignores a click in a dialog the row opened, which React passes on to it', () => {
    renderRow();
    fireEvent.click(screen.getByText('question of the row'));
    expect(screen.queryByTestId('where')).toBeNull();
  });
});

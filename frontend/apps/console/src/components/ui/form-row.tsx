// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Written out in full: Tailwind reads the class names from the source.
const COLUMNS = { 2: 'sm:grid-cols-2', 3: 'sm:grid-cols-3', 4: 'sm:grid-cols-4' };

// Fields side by side. The labels, controls and hints of one row share their lines (`.form-row` in
// index.css), so a label that wraps does not push its own control below the others.
export function FormRow({ cols = 2, children }: { cols?: 2 | 3 | 4; children: React.ReactNode }) {
  return <div className={`form-row grid gap-x-3 gap-y-4 sm:gap-y-1.5 ${COLUMNS[cols]}`}>{children}</div>;
}

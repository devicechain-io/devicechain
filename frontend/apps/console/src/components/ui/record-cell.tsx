// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId, type ReactNode } from 'react';
import { Button } from '@/components/ui/button';
import { DataTableLink } from '@/components/ui/data-table';
import { recordName, type NamedRecord } from '@/lib/record-name';

/**
 * The identifying cell of every list: the name, and the ID under it when they differ. A list
 * therefore has one "Name" column and no "ID" column.
 */
export function RecordCell({
  record,
  to,
  onOpen,
  children,
}: {
  record: NamedRecord;
  /** Where the name leads. Leave out where the whole cell already is a link. */
  to?: string;
  /** For a record that opens in a drawer and has no page of its own. */
  onOpen?: () => void;
  /** Badges beside the name. */
  children?: ReactNode;
}) {
  const name = recordName(record);
  const id = useId();
  // Two records may share a name: a list of links then still tells them apart.
  const link = name === record.token ? {} : { id: `${id}n`, 'aria-labelledby': `${id}n ${id}t` };
  return (
    <span className="flex min-w-36 flex-col">
      <span className="inline-flex flex-wrap items-center gap-x-2 font-medium text-foreground">
        {to ? (
          <DataTableLink to={to} {...link}>{name}</DataTableLink>
        ) : onOpen ? (
          <Button variant="link" className="h-auto p-0 font-medium text-foreground" onClick={onOpen} {...link}>{name}</Button>
        ) : (
          name
        )}
        {children}
      </span>
      {name !== record.token && (
        <span id={`${id}t`} className="break-all font-mono text-xs font-normal text-muted-foreground">{record.token}</span>
      )}
    </span>
  );
}

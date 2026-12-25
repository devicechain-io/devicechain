// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Shared column builders for registry list tables. Every family's list repeats the
// same name / description / created cells; these keep that one definition.
// `header` is an i18n key (the list page resolves it).

import { appearanceOf, TypeCapsule, type TypeAppearance } from '@/components/TypeCapsule';
import { RecordCell } from '@/components/ui/record-cell';
import { recordName, type NamedRecord } from '@/lib/record-name';
import type { RegistryColumn } from './types';
import { formatDate } from '@/lib/format';

/** Prefer `recordColumn`. */
export function tokenColumn<T extends { token: string }>(): RegistryColumn<T> {
  return {
    header: 'common:colToken',
    cell: (x) => <span className="font-mono text-xs text-foreground">{x.token}</span>,
  };
}

/** Prefer `recordColumn`. */
export function nameColumn<T extends { name?: string | null }>(): RegistryColumn<T> {
  return { header: 'common:colName', cell: (x) => x.name || '—', className: 'font-medium text-foreground' };
}

/** The first column of every family: the name, with the ID under it. */
export function recordColumn<T extends NamedRecord>(): RegistryColumn<T> {
  return { header: 'common:colName', cell: (x) => <RecordCell record={x} /> };
}

export function descriptionColumn<T extends { description?: string | null }>(): RegistryColumn<T> {
  return {
    header: 'common:colDescription',
    cell: (x) => x.description || '—',
    className: 'text-muted-foreground',
  };
}

export function createdColumn<T extends { createdAt?: string | null }>(): RegistryColumn<T> {
  return {
    header: 'common:colCreated',
    cell: (x) => formatDate(x.createdAt),
    className: 'text-muted-foreground',
  };
}

export function groupColumns<
  T extends NamedRecord & { description?: string | null; createdAt?: string | null },
>(): RegistryColumn<T>[] {
  return [recordColumn<T>(), descriptionColumn<T>(), createdColumn<T>()];
}

/** The columns of a family of types: each name is drawn the way the type is drawn elsewhere. */
export function typeColumns<
  T extends TypeAppearance & { description?: string | null; createdAt?: string | null },
>(): RegistryColumn<T>[] {
  return [
    {
      header: 'common:colName',
      cell: (x) => (
        <span className="flex flex-col items-start gap-1">
          <TypeCapsule appearance={appearanceOf(x)} />
          {recordName(x) !== x.token && <span className="font-mono text-xs text-muted-foreground">{x.token}</span>}
        </span>
      ),
    },
    descriptionColumn<T>(),
    createdColumn<T>(),
  ];
}

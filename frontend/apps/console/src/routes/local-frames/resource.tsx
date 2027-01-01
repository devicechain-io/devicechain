// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  createdColumn,
  recordColumn,
  RegistryTypeForm,
  type RegistryResource,
} from '@/components/registry';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
} from '@/components/ui/data-table';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { NumberField } from '@/components/ui/number-field';
import { QueryBoundary } from '@/components/ui/query-boundary';
import {
  createLocalFrame,
  deleteLocalFrame,
  getLocalFrame,
  listLocalFrameRevisions,
  listLocalFrames,
  updateLocalFrame,
  type LocalFrame,
} from '@/lib/api/local-frames';
import { useQuery } from '@/lib/hooks/use-query';
import { formatTime } from '@/lib/utils';
import '@/i18n/lazy/entities';

const ANY_STEP = 'any';

/** The placement fields, with the bounds the server applies. */
const FIELDS = [
  { key: 'latitude', label: 'entities:localFrameLatitude', min: -90, max: 90 },
  { key: 'longitude', label: 'entities:localFrameLongitude', min: -180, max: 180 },
  { key: 'elevationMeters', label: 'entities:localFrameElevation', min: -100_000, max: 100_000 },
  { key: 'yawDegrees', label: 'entities:localFrameYaw', min: 0, max: 359.999999 },
] as const;

type Placement = Record<(typeof FIELDS)[number]['key'], number>;

function LocalFrameForm({ entity, onDone }: { entity?: LocalFrame; onDone: (message: string) => void }) {
  const { t } = useTranslation(['entities']);
  const [draft, setDraft] = useState<Record<keyof Placement, string>>(() => ({
    latitude: String(entity?.latitude ?? ''),
    longitude: String(entity?.longitude ?? ''),
    elevationMeters: String(entity?.elevationMeters ?? ''),
    yawDegrees: String(entity?.yawDegrees ?? 0),
  }));
  const usable = (field: (typeof FIELDS)[number]) => {
    const text = draft[field.key].trim();
    return text !== '' && Number(text) >= field.min && Number(text) <= field.max;
  };
  const placement = () =>
    Object.fromEntries(FIELDS.map(({ key }) => [key, Number(draft[key])])) as Placement;

  return (
    <RegistryTypeForm<LocalFrame>
      entity={entity}
      i18nKey="localFrame"
      entityType="local-frame"
      create={(request) => createLocalFrame({ ...request, ...placement() })}
      update={(token, { name, description }) => {
        // Only what moved is named, so a rename cannot put back an older placement.
        const moved = Object.entries(placement()).filter(([key, value]) => value !== entity?.[key as keyof Placement]);
        return updateLocalFrame(token, { name, description, ...Object.fromEntries(moved) });
      }}
      onDone={onDone}
      extraInvalid={!FIELDS.every(usable)}
      renderExtra={(disabled) => (
        <div className="space-y-3">
          <p className="text-muted-foreground text-xs">{t('entities:localFrameHelp')}</p>
          <FormRow>
            {FIELDS.map((field) => (
              <FormField key={field.key} label={t(field.label)} htmlFor={`lf-${field.key}`}>
                <NumberField
                  id={`lf-${field.key}`}
                  value={draft[field.key]}
                  min={field.min}
                  max={field.max}
                  step={ANY_STEP}
                  disabled={disabled}
                  emptyOnInvalid
                  onValueChange={(text) => setDraft((old) => ({ ...old, [field.key]: text }))}
                />
              </FormField>
            ))}
          </FormRow>
        </div>
      )}
    />
  );
}

function RevisionsPanel({ frame }: { frame: LocalFrame }) {
  const { t } = useTranslation(['entities']);
  const revisions = useQuery(() => listLocalFrameRevisions(frame.token), [frame.token, frame.revision]);
  return (
    <div className="space-y-3">
      <p className="text-muted-foreground text-sm">{t('entities:localFrameRevisionsHelp')}</p>
      <QueryBoundary query={revisions}>
        <DataTable>
          <DataTableHead>
            <DataTableHeaderCell>{t('entities:localFrameRevision')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('entities:localFrameSaved')}</DataTableHeaderCell>
            {FIELDS.map((field) => (
              <DataTableHeaderCell key={field.key}>{t(field.label)}</DataTableHeaderCell>
            ))}
          </DataTableHead>
          <DataTableBody>
            {(revisions.data ?? []).map((row) => (
              <DataTableRow key={row.revision}>
                <DataTableCell className="tabular-nums">{row.revision}</DataTableCell>
                <DataTableCell>{formatTime(row.createdAt)}</DataTableCell>
                {FIELDS.map((field) => (
                  <DataTableCell key={field.key} className="tabular-nums">{row[field.key]}</DataTableCell>
                ))}
              </DataTableRow>
            ))}
          </DataTableBody>
        </DataTable>
      </QueryBoundary>
    </div>
  );
}

export const localFrameResource: RegistryResource<LocalFrame> = {
  basePath: '/local-frames',
  i18nKey: 'localFrame',
  list: listLocalFrames,
  load: getLocalFrame,
  remove: deleteLocalFrame,
  idOf: (f) => f.id,
  tokenOf: (f) => f.token,
  nameOf: (f) => f.name,
  columns: [
    recordColumn<LocalFrame>(),
    {
      header: 'entities:localFrameOrigin',
      cell: (f) => <span className="tabular-nums">{`${f.latitude}, ${f.longitude}`}</span>,
    },
    { header: 'entities:localFrameRevision', cell: (f) => <span className="tabular-nums">{f.revision}</span> },
    createdColumn<LocalFrame>(),
  ],
  renderForm: (frame, onDone) => (
    <LocalFrameForm key={frame ? `${frame.id}-${frame.revision}` : 'new'} entity={frame} onDone={onDone} />
  ),
  detailTabs: [
    {
      value: 'revisions',
      label: 'entities:localFrameRevisionsTab',
      render: (frame) => <RevisionsPanel frame={frame} />,
    },
  ],
};

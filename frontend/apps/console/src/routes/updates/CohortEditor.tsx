// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The cohorts of a new rollout, in the order they are updated. The closing cohort (every remaining
// device) is not editable: a plan always ends with the whole fleet.

import { Plus, Trash2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Combobox, type ComboboxOption } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { HintText } from '@/components/ui/hint-text';
import { IconButton } from '@/components/ui/icon-button';
import { Input } from '@/components/ui/input';
import { IntegerInput } from '@/components/ui/integer-input';
import { addCohort, cohortProblems, MAX_COHORTS, type CohortDraft } from './rolloutPlan';
import '@/i18n/lazy/updates';

export function CohortEditor({
  cohorts,
  groupOptions,
  onChange,
}: {
  cohorts: CohortDraft[];
  groupOptions: ComboboxOption[];
  onChange: (next: CohortDraft[]) => void;
}) {
  const { t } = useTranslation('updates');
  const problems = cohortProblems(cohorts, t('cohortClosingName'));
  const edit = (id: number, change: Partial<CohortDraft>) =>
    onChange(cohorts.map((c) => (c.id === id ? { ...c, ...change } : c)));
  const add = (kind: CohortDraft['kind']) => () =>
    onChange(addCohort(cohorts, kind, (position) => t(kind === 'group' ? 'cohortDefaultCanary' : 'cohortDefaultName', { position })));
  const addGroup = add('group');
  const addPercentage = add('percentage');
  const full = cohorts.length >= MAX_COHORTS - 1;

  return (
    <div className="space-y-3">
      <ol className="space-y-3">
        {cohorts.map((c, i) => {
          const id = `rollout-cohort-${c.id}`;
          return (
            <li key={c.id} aria-label={t('cohortPosition', { position: i + 1 })} className="space-y-3 rounded-md border p-3">
              <div className="flex items-start gap-2">
                <div className="flex-1">
                  <FormField label={t('cohortFieldName')} htmlFor={`${id}-name`}>
                    <Input id={`${id}-name`} value={c.name} onChange={(e) => edit(c.id, { name: e.target.value })} />
                  </FormField>
                </div>
                <IconButton label={t('cohortRemove', { name: c.name || i + 1 })} onClick={() => onChange(cohorts.filter((o) => o.id !== c.id))}>
                  <Trash2 className="size-4" />
                </IconButton>
              </div>
              {c.kind === 'group' ? (
                <FormField label={t('cohortFieldGroup')} htmlFor={`${id}-group`} description={t('cohortFieldGroupHelp')}>
                  <Combobox
                    id={`${id}-group`}
                    options={groupOptions}
                    value={c.groupToken}
                    onChange={(groupToken) => edit(c.id, { groupToken })}
                    placeholder={t('rolloutGroupPlaceholder')}
                    ariaLabel={t('cohortFieldGroup')}
                  />
                </FormField>
              ) : (
                <FormField label={t('cohortFieldPercentage')} htmlFor={`${id}-percentage`} description={t('cohortFieldPercentageHelp')}>
                  <IntegerInput id={`${id}-percentage`} value={c.percentage} onChange={(percentage) => edit(c.id, { percentage })} />
                </FormField>
              )}
              <label className="flex items-center gap-2 text-sm">
                <Checkbox checked={c.approval} onCheckedChange={(on) => edit(c.id, { approval: on === true })} />
                {t('cohortFieldApproval')}
              </label>
              {problems[i] && <p className="text-sm text-destructive">{t(problems[i])}</p>}
            </li>
          );
        })}
        <li className="rounded-md border border-dashed p-3 text-sm">
          <span className="font-medium">{t('cohortClosingName')}</span>
          <HintText size="md">{t('cohortClosingHelp')}</HintText>
        </li>
      </ol>
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" size="sm" disabled={full} onClick={addGroup}>
          <Plus className="size-4" />
          {t('cohortAddGroup')}
        </Button>
        <Button variant="outline" size="sm" disabled={full} onClick={addPercentage}>
          <Plus className="size-4" />
          {t('cohortAddPercentage')}
        </Button>
      </div>
    </div>
  );
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The AI starting point: a sentence in, the same recipe a template gives out. Nothing here creates
// anything; the draft goes to the form, and from there through the same test and approval.
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { SectionPanel } from '@/components/ui/section-panel';
import { Textarea } from '@/components/ui/textarea';
import { draftSolutionFromText, setupNotServedYet, type SolutionDraft } from '@/lib/api/solution-setup';
import { errMessage } from '@/routes/common';
import '@/i18n/lazy/solutionSetup';
import type { Recipe } from './recipe';

/** The service's own limit on a description, in bytes. */
const MAX_BYTES = 1200;

export function DescribeSolution({ onDraft }: { onDraft: (recipe: Recipe) => void }) {
  const { t } = useTranslation('solutionSetup');
  const [text, setText] = useState('');
  const [draft, setDraft] = useState<SolutionDraft | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // An answer that arrives after a template was chosen must not replace it.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const tooLong = new TextEncoder().encode(text.trim()).length > MAX_BYTES;
  // Every other diagnostic is about an answer the person never saw and cannot fix.
  const limitMissing = draft?.status === 'NEEDS_DETAIL' && draft.diagnostics.some((d) => d.code === 'UNSTATED_LIMIT');
  const submit = async () => {
    setBusy(true);
    setDraft(null);
    setError(null);
    try {
      const result = await draftSolutionFromText(text.trim());
      if (!mounted.current) return;
      if (result.status === 'DRAFTED' && result.recipeJson) onDraft(JSON.parse(result.recipeJson) as Recipe);
      else setDraft(result);
    } catch (err) {
      if (mounted.current) setError(setupNotServedYet(err) ? t('stillUpgrading') : errMessage(err));
    } finally {
      if (mounted.current) setBusy(false);
    }
  };

  return (
    <SectionPanel title={t('describeTitle')} description={t('describeHelp')}>
      <div className="space-y-3">
        <FormField label={t('describeLabel')} htmlFor="solution-text" description={t(tooLong ? 'describeTooLong' : 'describePrivacy')}>
          <Textarea
            id="solution-text"
            className="min-h-32"
            style={{ fontFamily: 'inherit' }} // Prose, in the page's own font.
            value={text}
            disabled={busy}
            aria-invalid={tooLong || undefined}
            placeholder={t('describeExample')}
            onChange={(e) => setText(e.target.value)}
          />
        </FormField>
        <Button variant="outline" loading={busy} disabled={!text.trim() || tooLong} onClick={() => void submit()}>{t('describeDraft')}</Button>
        {busy && <p role="status" className="text-sm text-muted-foreground">{t('describeBusy')}</p>}
        {error && <ErrorBanner message={error} />}
        {draft && (
          <div role="status" className="rounded-md border border-amber-500/40 bg-amber-500/10 px-4 py-3 text-sm">
            <p>{t(`draft_${limitMissing ? 'UNSTATED_LIMIT' : draft.status}`)}</p>
            {/* The model's own words, set apart from the console's. */}
            {draft.question && <p className="mt-1">{t('describeQuestion', { question: draft.question })}</p>}
          </div>
        )}
      </div>
    </SectionPanel>
  );
}

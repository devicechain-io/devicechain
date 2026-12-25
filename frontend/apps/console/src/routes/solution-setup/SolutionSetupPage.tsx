// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Set up a solution: choose a starting point, fill it in, see it tested, approve exactly what was
// shown, and create it as drafts. The page is a view over one saved setup (see attempt.ts), so a
// reload lands where the person left off and a setup cut short is finished rather than repeated.
import { useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { ArrowRight, CheckCircle2, Circle, Loader2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { PageShell } from '@/components/ui/page-shell';
import { SectionPanel } from '@/components/ui/section-panel';
import { compileSolution, setupNotServedYet, type SolutionCheck, type SolutionDiagnostic } from '@/lib/api/solution-setup';
import { useFunctionalAreaStatus } from '@/lib/capabilities';
import { mayWrite } from '@/lib/scope';
import { cn } from '@/lib/utils';
import { errMessage } from '@/routes/common';
import '@/i18n/lazy/solutionSetup';
import {
  approve, createSolution, DashboardDiffersError, IdTakenError, idInUse, loadSetup, saveSetup, setupKey, type ApprovedPlan, type SavedSetup,
} from './attempt';
import { DescribeSolution } from './DescribeSolution';
import { Diagnostics } from './Diagnostics';
import { PlanReview } from './PlanReview';
import { dashboardText, recipeDashboard, templateRecipe, TEMPLATES, type Recipe } from './recipe';
import { RecipeForm } from './RecipeForm';

/** A plan that was tested and is on screen, not approved yet. */
interface Proposal {
  plan: ApprovedPlan;
  checks: readonly SolutionCheck[];
}

export default function SolutionSetupPage() {
  const { t } = useTranslation(['solutionSetup', 'common']);
  const { claims } = useAuth();
  const absent = [useFunctionalAreaStatus('event-processing'), useFunctionalAreaStatus('dashboard-management')].includes('absent');
  const refusal = absent ? t('notInstalled')
    : !mayWrite(claims, 'device:write') || !mayWrite(claims, 'dashboard:write') ? t('notAllowed') : null;
  const key = setupKey(claims);
  return (
    <PageShell title={t('title')} description={t('intro')} banner="devices">
      {/* Keyed by who is signed in and where, so one tenant's setup is never shown in another. */}
      {refusal ? <EmptyState description={refusal} /> : <Setup key={key} storageKey={key} />}
    </PageShell>
  );
}

function Setup({ storageKey }: { storageKey: string }) {
  const { t } = useTranslation(['solutionSetup', 'common']);
  const [setup, setSetup] = useState<SavedSetup | null>(() => loadSetup(storageKey));
  const [proposal, setProposal] = useState<Proposal | null>(null);
  const [diagnostics, setDiagnostics] = useState<readonly SolutionDiagnostic[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [drafted, setDrafted] = useState(false);
  const offersAi = useFunctionalAreaStatus('ai-inference') !== 'absent';
  const numbers = useNumberValidity();

  // The buttons are below a long form, so what replaces it, and what must be fixed, is brought into view.
  const top = useRef<HTMLDivElement>(null);
  const view = !setup ? 'choose' : setup.approved ? 'create' : proposal ? 'review' : 'form';
  const shownView = useRef(view);
  const attention = error ?? (diagnostics.length > 0 ? diagnostics : null);
  useEffect(() => {
    if (shownView.current === view && !attention) return;
    shownView.current = view;
    top.current?.focus({ preventScroll: true });
    top.current?.scrollIntoView?.({ block: 'start' });
  }, [view, attention]);

  const keep = (next: SavedSetup | null) => {
    saveSetup(storageKey, next);
    setSetup(next);
  };
  const edit = (recipe: Recipe) => {
    keep({ recipe });
    setProposal(null); // What was tested is no longer what would be created.
    setDiagnostics([]);
    setError(null);
  };
  const run = async (work: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    try {
      await work();
    } catch (err) {
      setError(
        setupNotServedYet(err) ? t('stillUpgrading')
          : err instanceof IdTakenError ? t('idInUse', { id: err.message })
          : err instanceof DashboardDiffersError ? t('dashboardDiffers', { id: err.message })
            : errMessage(err),
      );
    } finally {
      setBusy(false);
    }
  };

  const review = (recipe: Recipe) => run(async () => {
    const result = await compileSolution(JSON.stringify(recipe));
    setDiagnostics(result.diagnostics);
    if (!result.deviceBundleJson) return;
    if (await idInUse(recipe.token)) {
      setError(t('idInUse', { id: recipe.token }));
      return;
    }
    const definition = dashboardText(recipeDashboard(recipe, t));
    setProposal({
      plan: approve(recipe.token, recipe.name, recipe.description ?? '', result.deviceBundleJson, definition),
      checks: result.checks,
    });
  });

  const create = (recipe: Recipe, plan: ApprovedPlan) => run(async () => {
    keep({ recipe, approved: plan });
    setProposal(null);
    try {
      await createSolution(plan, (approved) => keep({ recipe, approved }));
    } catch (err) {
      if (err instanceof IdTakenError) keep({ recipe }); // Back to the form: finishing could never succeed.
      throw err;
    }
  });

  const body = 'outline-none mx-auto w-full max-w-6xl space-y-4 px-4 pb-6 sm:px-6';
  const banner = error && <ErrorBanner message={error} />;

  if (!setup) {
    return (
      <div ref={top} tabIndex={-1} className={body}>
        <TemplateChoice onChoose={(recipe) => { setDrafted(false); edit(recipe); }} />
        {offersAi && <DescribeSolution onDraft={(recipe) => { setDrafted(true); edit(recipe); }} />}
      </div>
    );
  }
  const { recipe, approved } = setup;
  if (approved) {
    const done = approved.devicesDone && approved.dashboardDone;
    return (
      <div ref={top} tabIndex={-1} className={body}>
        {banner}
        {done ? <Done recipe={recipe} onAnother={() => keep(null)} /> : (
          <SectionPanel title={busy ? t('creating') : t('unfinishedTitle')} description={busy ? undefined : t(approved.devicesDone ? 'unfinishedDashboard' : 'unfinishedHelp', { name: recipe.name })}>
            <ul role="list" aria-live="polite" className="space-y-1 text-sm">
              <Step label={t('stepDevices')} done={approved.devicesDone} busy={busy} />
              <Step label={t('stepDashboard')} waiting={!approved.devicesDone} busy={busy} />
            </ul>
            {!busy && <div className="mt-4 flex flex-wrap gap-2">
              <Button onClick={() => void create(recipe, approved)}>{t('finish')}</Button>
              {approved.devicesDone
                ? <Button variant="outline" onClick={() => keep(null)}>{t('stopHere')}</Button>
                : <Button variant="outline" onClick={() => edit(recipe)}>{t('changePlan')}</Button>}
            </div>}
          </SectionPanel>
        )}
      </div>
    );
  }
  if (proposal) {
    const failed = proposal.checks.some((c) => !c.passed);
    return (
      <div ref={top} tabIndex={-1} className={body}>
        {banner}
        <PlanReview recipe={recipe} plan={proposal.plan} checks={proposal.checks} />
        <div className="flex flex-wrap items-center gap-2">
          <Button loading={busy} disabled={failed} disabledReason={failed ? t('checkFailed') : null} onClick={() => void create(recipe, proposal.plan)}>
            {t('approveAndCreate')}
          </Button>
          <Button variant="outline" disabled={busy} onClick={() => setProposal(null)}>{t('back')}</Button>
          <p className="text-sm text-muted-foreground">{t('draftNote')}</p>
        </div>
      </div>
    );
  }
  return (
    <div ref={top} tabIndex={-1} className={body}>
      {banner}
      {drafted && <p role="status" className="rounded-md border border-border bg-muted/40 px-4 py-3 text-sm">{t('draftedNote')}</p>}
      <Diagnostics diagnostics={diagnostics} />
      <NumberValidityScope validity={numbers}>
        <RecipeForm recipe={recipe} onChange={edit} />
      </NumberValidityScope>
      <div className="flex flex-wrap gap-2">
        <Button
          loading={busy}
          disabled={numbers.unreadable}
          disabledReason={numbers.unreadable ? t('common:numberFieldsUnreadable') : null}
          onClick={() => void review(recipe)}
        >
          {t('testAndReview')}
        </Button>
        <Button variant="outline" disabled={busy} onClick={() => { edit(recipe); keep(null); }}>{t('startOver')}</Button>
      </div>
    </div>
  );
}

function Step({ label, done, busy, waiting }: { label: string; done?: boolean; busy: boolean; waiting?: boolean }) {
  const { t } = useTranslation('solutionSetup');
  const active = busy && !done && !waiting;
  const Icon = done ? CheckCircle2 : active ? Loader2 : Circle;
  return (
    <li className="flex items-start gap-2">
      <Icon aria-hidden className={cn('mt-0.5 size-4 shrink-0 text-muted-foreground', done && 'text-success', active && 'animate-spin text-primary')} />
      <span>
        {label} <span className="text-muted-foreground">· {t(done ? 'stepDone' : active ? 'stepBusy' : waiting ? 'stepOpen' : 'stepUnknown')}</span>
      </span>
    </li>
  );
}

function TemplateChoice({ onChoose }: { onChoose: (recipe: Recipe) => void }) {
  const { t } = useTranslation('solutionSetup');
  return (
    <SectionPanel title={t('chooseTitle')} description={t('chooseHelp')}>
      <ul role="list" className="grid gap-3 sm:grid-cols-3">
        {TEMPLATES.map(({ id, image }) => (
          <li key={id} className="min-w-0">
            <Button
              type="button"
              variant="outline"
              aria-label={t(`template_${id}`)}
              aria-describedby={`solution-${id}`}
              className="flex h-full w-full flex-col items-stretch justify-start gap-0 overflow-hidden whitespace-normal rounded-lg p-0 text-start hover:border-primary"
              onClick={() => onChoose(templateRecipe(id, t))}
            >
              {/* The dashboard gallery's captures of the same layouts; the hidden theme never loads. */}
              <img src={`/dashboard-templates/${image}-light.webp`} alt="" width={640} height={280} loading="lazy" className="aspect-[16/7] w-full border-b border-border object-cover dark:hidden" />
              <img src={`/dashboard-templates/${image}-dark.webp`} alt="" width={640} height={280} loading="lazy" className="hidden aspect-[16/7] w-full border-b border-border object-cover dark:block" />
              <span className="flex flex-1 flex-col gap-1 px-3 py-2.5">
                <span className="flex items-center justify-between gap-2 font-semibold">
                  {t(`template_${id}`)}
                  <ArrowRight aria-hidden className="text-muted-foreground" />
                </span>
                <span id={`solution-${id}`} className="text-xs font-normal leading-relaxed text-foreground/80">
                  {t(`templateHelp_${id}`)}
                </span>
              </span>
            </Button>
          </li>
        ))}
      </ul>
    </SectionPanel>
  );
}

function Done({ recipe, onAnother }: { recipe: Recipe; onAnother: () => void }) {
  const { t } = useTranslation('solutionSetup');
  const id = encodeURIComponent(recipe.token);
  const link = 'font-medium text-primary underline-offset-4 hover:underline';
  return (
    <SectionPanel title={t('doneTitle', { name: recipe.name })} description={t('doneHelp')}>
      <ol className="mb-4 list-decimal space-y-1 ps-5 text-sm">
        <li><Link className={link} to={`/device-profiles/${id}`}>{t('nextProfile')}</Link></li>
        <li><Link className={link} to={`/device-types/${id}`}>{t('nextDevices')}</Link></li>
        <li><Link className={link} to={`/dashboards/${id}`}>{t('nextDashboard')}</Link></li>
      </ol>
      <Button variant="outline" onClick={onAnother}>{t('setUpAnother')}</Button>
    </SectionPanel>
  );
}

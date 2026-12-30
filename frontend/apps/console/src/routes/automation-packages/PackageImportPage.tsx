// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Add alarm rules from a file to a protected profile, one at a time: choose the file, say where its
// readings are, see what every alarm would do here, then add one to the draft. Approval and
// publication stay the change review's.
import { useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { FileUp } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { GraphQLRequestError } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { Detail, DetailList } from '@/components/ui/detail-list';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { FilePicker } from '@/components/ui/file-picker';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { PageShell } from '@/components/ui/page-shell';
import { SectionPanel } from '@/components/ui/section-panel';
import { applyPackageRule, packageProblem, planPackage, type PackageAlarm, type PackageApplied } from '@/lib/api/automation-packages';
import { listDetectionRules, listMetricDefinitions } from '@/lib/api/device-management';
import { newUuid } from '@/lib/uuid';
import { errMessage } from '@/routes/common';
import '@/i18n/lazy/automationPackages';
import { mayImport, usePackageOffer } from './access';
import { NotificationNote, PlanResult, profileTab, type Checked } from './PlanResult';
import { TargetForm } from './TargetForm';
import { bindings, forProfile, keepWork, keptWork, noChoices, thisSession, type Choices, type PackageWork, type PendingApply } from './work';

const MAX_FILE_BYTES = 32 * 1024; // The server's limit, checked first so that a huge file is not read at all.
const JSON_FILES = '.json,application/json';
const LINK = 'font-medium text-primary underline-offset-4 hover:underline';

/** Nothing of the service's came back: the request failed on the way, or a gateway answered for it. */
const noAnswer = (err: unknown) => err instanceof GraphQLRequestError && !err.errors?.length && (err.status === 0 || err.status >= 500);

export default function PackageImportPage() {
  const { t } = useTranslation('automationPackages');
  const { claims } = useAuth();
  const session = useTenantSession();
  const allowed = mayImport(claims);
  const { data: offer, error, refetch } = usePackageOffer(allowed, session);
  return (
    <PageShell title={t('importTitle')} titleAdornment={<Badge variant="secondary">{t('preview')}</Badge>} description={t('importIntro')} banner="devices">
      {!allowed ? <EmptyState description={t('notAllowed')} />
        : offer === 'on' ? <Import key={session} />
          : offer === 'upgrading' ? <EmptyState description={t('problem_UPGRADE_IN_PROGRESS')} />
            : offer === 'off' ? <EmptyState description={t('turnedOff')} />
              : error ? <ErrorState description={error} onRetry={refetch} /> : <LoadingState description={t('loading')} />}
    </PageShell>
  );
}

function Import() {
  const { t } = useTranslation('automationPackages');
  const confirm = useConfirm();
  const [session] = useState(thisSession);
  const [work, setWork] = useState(keptWork);
  const [checked, setChecked] = useState<(Checked & { choices: Choices }) | null>(null);
  const [added, setAdded] = useState<PackageApplied | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [changed, setChanged] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => keepWork(session, work), [session, work]);
  // A check counts only for the choices it was made with.
  const result = checked && checked.choices === work?.choices ? checked : null;

  // What replaces the form, and what must be read, is brought into view.
  const top = useRef<HTMLDivElement>(null);
  const results = useRef<HTMLDivElement>(null);
  const view = added ? 'added' : work?.pending ? 'pending' : 'form';
  const shownView = useRef(view);
  useEffect(() => {
    if (shownView.current === view && !failure) return;
    shownView.current = view;
    top.current?.focus({ preventScroll: true });
    top.current?.scrollIntoView?.({ block: 'start' });
  }, [view, failure]);
  useEffect(() => {
    if (!checked) return;
    results.current?.focus({ preventScroll: true });
    results.current?.scrollIntoView?.({ block: 'start' });
  }, [checked]);

  const run = async (task: () => Promise<void>) => {
    setBusy(true);
    setFailure(null);
    setChanged(false);
    try {
      await task();
    } catch (err) {
      const problem = packageProblem(err);
      if (session.ownsSession()) setFailure(problem ? t(`problem_${problem}`) : errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const open = (file: File) => run(async () => {
    if (file.size > MAX_FILE_BYTES) {
      setFailure(t('refusal_TOO_LARGE'));
      return;
    }
    const packageJson = await file.text();
    const plan = await planPackage(packageJson, bindings(noChoices), session);
    if (!session.ownsSession()) return;
    if (plan.refusal) {
      setFailure(t(`refusal_${plan.refusal}`));
      return;
    }
    setChecked(null);
    // The same file again keeps what was chosen for it.
    setWork((w) => (w?.packageJson === packageJson ? { ...w, file: plan } : { packageJson, file: plan, choices: noChoices }));
  });

  const compare = async ({ packageJson, choices }: PackageWork) => {
    // An older result must not stand, with its button, under the error of a newer comparison.
    setChecked(null);
    const plan = await planPackage(packageJson, bindings(choices), session);
    if (!session.ownsSession()) return;
    if (plan.refusal) {
      setFailure(t(`refusal_${plan.refusal}`));
      return;
    }
    const [rules, metrics] = await Promise.all([
      plan.alarms.some((a) => a.existingRuleTokens.length > 0) ? listDetectionRules(choices.profile) : [],
      listMetricDefinitions(choices.profile),
    ]);
    if (session.ownsSession()) setChecked({ plan, rules, metrics, choices });
  };

  // The request is kept before it is sent. Until an answer comes it is the only one that can be sent
  // for this rule, and sending it again never adds a second one.
  const send = (current: PackageWork, pending: PendingApply, retry: boolean) => run(async () => {
    const { pending: _, ...settled } = current;
    setWork({ ...settled, pending });
    try {
      const answer = await applyPackageRule({ ...pending, packageJson: current.packageJson, bindings: bindings(current.choices) }, session);
      if (!session.ownsSession()) return;
      setWork(settled);
      setChecked(null);
      setAdded(answer);
    } catch (err) {
      if (!session.ownsSession()) return;
      const problem = packageProblem(err);
      if (problem === 'CONFLICT') {
        setWork(settled);
        await compare(settled);
        setChanged(true);
        return;
      }
      // A refusal of the first try wrote nothing. After a try without an answer nobody knows yet.
      if (problem && !retry) setWork(settled);
      // Without an answer the panel already says all there is to say.
      if (noAnswer(err)) return;
      throw err;
    }
  });

  const add = async (current: PackageWork, alarm: PackageAlarm) => {
    if (!alarm.reviewedDigest) return;
    const yes = await confirm({
      title: t('confirmTitle', { alarm: alarm.alarmKey }),
      description: <span className="block space-y-2"><span className="block">{t('savedEnabled')}</span><span className="block">{t('notifications')}</span></span>,
      confirmLabel: t('add'),
      destructive: false,
    });
    if (yes && session.ownsSession()) await send(current, { requestId: newUuid(), alarmKey: alarm.alarmKey, reviewedDigest: alarm.reviewedDigest }, false);
  };

  const body = 'outline-none mx-auto w-full max-w-6xl space-y-4';
  const banner = failure && <ErrorBanner message={failure} />;

  if (added && work) {
    return (
      <div ref={top} tabIndex={-1} className={body}>
        <Added added={added} busy={busy} onNext={() => { setAdded(null); void run(() => compare(work)); }} />
      </div>
    );
  }
  if (work?.pending) {
    const { pending } = work;
    return (
      <div ref={top} tabIndex={-1} className={body}>
        {banner}
        <SectionPanel title={t(busy ? 'adding' : 'pendingTitle', { alarm: pending.alarmKey })} description={busy ? undefined : t('pendingHelp')}>
          {!busy && (
            <div className="flex flex-wrap gap-2">
              <Button onClick={() => void send(work, pending, true)}>{t('sendAgain')}</Button>
              <Button variant="outline" onClick={() => { const { pending: _, ...rest } = work; setWork(rest); void run(() => compare(rest)); }}>{t('checkInstead')}</Button>
            </div>
          )}
        </SectionPanel>
      </div>
    );
  }
  return (
    <div ref={top} tabIndex={-1} className={body}>
      {banner}
      <SectionPanel title={t('fileTitle')} description={t('fileHelp')}>
        <div className="space-y-4">
          {work && (
            <DetailList>
              <Detail label={t('fileName')} className="wrap-anywhere">{work.file.label}</Detail>
              <Detail label={t('revision')}>{work.file.revision}</Detail>
              <Detail label={t('alarms')} className="wrap-anywhere">{work.file.alarms.map((a) => a.alarmKey).join(', ')}</Detail>
            </DetailList>
          )}
          <FilePicker accept={JSON_FILES} disabled={busy} onPick={(file) => void open(file)}>
            <FileUp size={16} /> {t(work ? 'chooseOther' : 'chooseFile')}
          </FilePicker>
        </div>
      </SectionPanel>
      {work && (
        <>
          <TargetForm
            // Another file starts the form again.
            key={work.packageJson}
            work={work}
            onProfile={(profile) => { setFailure(null); setChanged(false); setChecked(null); setWork((w) => w && forProfile(w, profile)); }}
            onEdit={(change) => { setFailure(null); setChanged(false); setWork((w) => w && { ...w, choices: change(w.choices) }); }}
          />
          <div>
            <Button loading={busy} disabled={!work.choices.profile} disabledReason={work.choices.profile ? null : t('missing_PROFILE')} onClick={() => void run(() => compare(work))}>
              {t('check')}
            </Button>
          </div>
          {result && (
            <div ref={results} tabIndex={-1} className="space-y-4 outline-none">
              {changed && <Notice role="alert"><p>{t('problem_CONFLICT')}</p></Notice>}
              <PlanResult checked={result} profile={work.choices.profile} busy={busy} onAdd={(alarm) => void add(work, alarm)} />
            </div>
          )}
        </>
      )}
    </div>
  );
}

function Added({ added, busy, onNext }: { added: PackageApplied; busy: boolean; onNext: () => void }) {
  const { t } = useTranslation('automationPackages');
  // The answer speaks of the first time this request ran. What is in the draft now is for the person to see.
  if (added.drifted) {
    return (
      <SectionPanel title={t('driftedTitle', { rule: added.ruleToken })} description={t('driftedHelp')}>
        <div className="space-y-4 text-sm">
          <p><Link className={LINK} to={profileTab(added.profileToken, 'detection-rules')}>{t('openDraft')}</Link></p>
          <Button variant="outline" loading={busy} onClick={onNext}>{t('checkRest')}</Button>
        </div>
      </SectionPanel>
    );
  }
  return (
    <SectionPanel title={t('addedTitle', { rule: added.ruleToken })} description={t('addedHelp')}>
      <div className="space-y-4 text-sm">
        <ol className="list-decimal space-y-1 ps-5">
          <li><Link className={LINK} to={profileTab(added.profileToken, 'change-review')}>{t('nextReview')}</Link></li>
          <li><Link className={LINK} to={profileTab(added.profileToken, 'versions')}>{t('nextPublish')}</Link></li>
          <li>{t('nextRule')}</li>
        </ol>
        <NotificationNote />
        <Button variant="outline" loading={busy} onClick={onNext}>{t('checkRest')}</Button>
      </div>
    </SectionPanel>
  );
}

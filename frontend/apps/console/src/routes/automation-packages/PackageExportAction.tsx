// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Take alarm rules of one published version out as a file: choose them, read exactly what leaves,
// then download that text.
import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Download, FileDown } from 'lucide-react';
import { normalizeToken } from '@devicechain/client';
import { useTenantSession } from '@/auth/useTenantSession';
import { FormDrawer } from '@/components/registry';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { IntegerInput } from '@/components/ui/integer-input';
import { LoadingState } from '@/components/ui/loading-state';
import { exportPackage, packageProblem } from '@/lib/api/automation-packages';
import { useQuery } from '@/lib/hooks/use-query';
import { recordLabel } from '@/lib/record-name';
import { errMessage } from '@/routes/common';
import '@/i18n/lazy/automationPackages';
import { thisSession } from './work';

const MAX_RULES = 8;
const MAX_LABEL = 80;

/** Named after what the person called the file, never after where the rules came from. */
export function packageFileName(label: string, revision: number): string {
  return `${normalizeToken(label) || 'alarm-rules'}-r${revision}.json`;
}

interface Source {
  profileToken: string;
  version: number;
}

export default function PackageExportAction(source: Source) {
  const { t } = useTranslation('automationPackages');
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button variant="ghost" size="sm" data-shot="package-export" aria-label={t('exportLabel', { version: source.version })} onClick={() => setOpen(true)}>
        <FileDown size={14} /> {t('exportAction')}
      </Button>
      <FormDrawer
        shot="package-export"
        open={open}
        onOpenChange={setOpen}
        title={t('exportTitle', { version: source.version })}
        description={t('exportHelp')}
      >
        <ExportForm key={useTenantSession()} {...source} />
      </FormDrawer>
    </>
  );
}

function ExportForm({ profileToken, version }: Source) {
  const { t } = useTranslation('automationPackages');
  const [session] = useState(thisSession);
  const [selected, setSelected] = useState<readonly string[]>([]);
  const [label, setLabel] = useState('');
  const [revision, setRevision] = useState(1);
  const [text, setText] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // No selection: a verdict for every rule of the version, and no file.
  const { data, loading, error, refetch } = useQuery(async () => {
    try {
      return await exportPackage({ profileToken, version, ruleTokens: [], label: '', revision: 1 }, session);
    } catch (err) {
      const problem = packageProblem(err);
      throw problem ? new Error(t(`problem_${problem}`)) : err;
    }
  }, [profileToken, version]);

  // The text shown is the text of these choices. Any edit takes it away again.
  const asked = useRef(0);
  const edited = () => { asked.current += 1; setText(null); setFailure(null); };
  const show = async () => {
    setBusy(true);
    edited();
    const mine = asked.current;
    try {
      const answer = await exportPackage({ profileToken, version, ruleTokens: [...selected], label: label.trim(), revision }, session);
      if (!session.ownsSession() || mine !== asked.current) return;
      if (answer.fileJson) setText(answer.fileJson);
      else setFailure(t(answer.refusal === 'INVALID_FILE' ? 'exportInvalid' : `refusal_${answer.refusal ?? 'CHECK_UNAVAILABLE'}`));
    } catch (err) {
      if (mine !== asked.current) return;
      const problem = packageProblem(err);
      setFailure(problem ? t(`problem_${problem}`) : errMessage(err));
    } finally {
      setBusy(false);
    }
  };
  const download = () => {
    if (!text) return;
    const url = URL.createObjectURL(new Blob([text], { type: 'application/json' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = packageFileName(label, revision);
    a.click();
    URL.revokeObjectURL(url);
  };

  if (loading && !data) return <LoadingState description={t('exportLoading')} />;
  if (error && !data) return <ErrorState description={error} onRetry={refetch} />;
  if (data?.refusal) return <ErrorState description={t(`refusal_${data.refusal}`)} onRetry={refetch} />;
  const rules = data?.rules ?? [];
  if (rules.length === 0) return <EmptyState description={t('exportNoRules')} />;

  const full = selected.length >= MAX_RULES;
  const missing = selected.length === 0 ? t('exportSelectFirst') : !label.trim() ? t('exportNameFirst') : revision < 1 ? t('exportRevisionFirst') : null;
  return (
    <div className="space-y-4">
      <Badge variant="secondary">{t('preview')}</Badge>
      <fieldset className="space-y-2">
        <legend className="mb-2 text-sm font-medium">{t('exportRules', { selected: selected.length, max: MAX_RULES })}</legend>
        {rules.map((rule) => {
          const checked = selected.includes(rule.ruleToken);
          return (
            <CheckboxField
              key={rule.ruleToken}
              label={recordLabel({ token: rule.ruleToken, name: rule.name })}
              hint={rule.exportable ? undefined : t(`reason_${rule.reason ?? 'INVALID_RULE'}`)}
              checked={checked}
              disabled={!rule.exportable || (full && !checked)}
              onChange={(on) => {
                setSelected(on ? [...selected, rule.ruleToken] : selected.filter((token) => token !== rule.ruleToken));
                edited();
              }}
            />
          );
        })}
      </fieldset>
      <FormField label={t('exportName')} description={t('exportNameHelp')}>
        <Input value={label} maxLength={MAX_LABEL} onChange={(e) => { setLabel(e.target.value); edited(); }} />
      </FormField>
      <FormField label={t('revision')} description={t('exportRevisionHelp')}>
        <IntegerInput value={revision} maxLength={6} onChange={(next) => { setRevision(next); edited(); }} />
      </FormField>
      {failure && <ErrorBanner message={failure} />}
      <div>
        <Button variant={text ? 'outline' : 'default'} loading={busy} disabled={missing !== null} disabledReason={missing} onClick={() => void show()}>
          {t('exportShow')}
        </Button>
      </div>
      {text && (
        <div className="space-y-2">
          <p className="text-sm font-medium" role="status">{t('exportTextTitle')}</p>
          <p className="text-sm text-muted-foreground">{t('exportTextHelp')}</p>
          <pre data-testid="package-text" className="max-h-80 overflow-auto whitespace-pre-wrap rounded-md bg-muted p-3 text-xs wrap-anywhere">{text}</pre>
          <Button onClick={download}><Download size={16} /> {t('exportDownload')}</Button>
        </div>
      )}
    </div>
  );
}

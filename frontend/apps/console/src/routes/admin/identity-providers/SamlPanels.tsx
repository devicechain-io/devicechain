// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The rest of a SAML connection's page: what to enter at the provider, the accepted ways of
// authenticating, and the accounts that are linked by hand.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { getSamlServiceProvider, linkIdentity, setSamlAuthnContexts, unlinkIdentity, type SamlServiceProvider } from '@/lib/api/saml-connections';
import { useQuery } from '@/lib/hooks/use-query';
import { CopyField } from '@/components/CopyField';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { Input } from '@/components/ui/input';
import { LoadingState } from '@/components/ui/loading-state';
import { SectionPanel } from '@/components/ui/section-panel';
import { Textarea } from '@/components/ui/textarea';
import type { SamlPanelProps } from './SamlConnectionPage';
import { splitList } from './idpForm';
import '@/i18n/lazy/identityProviders';

// Kept out of the JSX so that the i18n lint rule does not read them as prose.
const PARTS = { entity: 'entityId', answer: 'acsUrl', metadata: 'metadata' } as const;
const EXAMPLE_CONTEXT = 'https://refeds.org/profile/mfa';

export function ProviderSetupPanel({ token }: { token: string }) {
  const { t } = useTranslation('identityProviders');
  const { data, loading, error, refetch } = useQuery(() => getSamlServiceProvider(token), [token], [token]);
  const field = (part: keyof SamlServiceProvider, label: string) => (
    <CopyField id={`saml-sp-${part}`} label={label} value={data?.[part] ?? ''} copyLabel={t('samlCopy', { label })} />
  );
  return (
    <SectionPanel title={t('samlSetupTitle')} description={t('samlSetupDescription')}>
      {data ? (
        <div className="space-y-4">
          {field(PARTS.entity, t('samlSpEntityIdLabel'))}
          {field(PARTS.answer, t('samlAcsUrlLabel'))}
          {field(PARTS.metadata, t('samlSpMetadataLabel'))}
        </div>
      ) : loading ? (
        <LoadingState />
      ) : (
        <ErrorState description={error ?? ''} onRetry={refetch} />
      )}
    </SectionPanel>
  );
}

export function AuthnContextsPanel({ connection: c, locked, off, run }: SamlPanelProps) {
  const { t } = useTranslation('identityProviders');
  const [text, setText] = useState(c.authnContexts.join('\n'));
  const contexts = splitList(text);
  const changed = contexts.join() !== c.authnContexts.join();
  return (
    <SectionPanel title={t('samlContextsTitle')} description={t('samlContextsDescription')}>
      <div className="space-y-3">
        <FormField label={t('samlContextsLabel')} htmlFor="saml-contexts" description={t('samlContextsHint')}>
          <Textarea code id="saml-contexts" rows={4} value={text} disabled={off != null} placeholder={EXAMPLE_CONTEXT} onChange={(e) => setText(e.target.value)} />
        </FormField>
        <Button
          disabled={locked || off != null || contexts.length === 0 || !changed}
          disabledReason={off}
          onClick={() => void run(() => setSamlAuthnContexts(c.token, contexts, c.trustRevision), t('savedToast'))}
        >
          {t('saveButton')}
        </Button>
      </div>
    </SectionPanel>
  );
}

export function AccountsPanel({ connection: c, locked, off, run }: SamlPanelProps) {
  const { t } = useTranslation('identityProviders');
  const confirm = useConfirm();
  const [email, setEmail] = useState('');
  const [subject, setSubject] = useState('');
  const who = email.trim();
  const clear = (ok: boolean) => {
    if (!ok) return;
    setEmail('');
    setSubject('');
  };
  const unlink = async () => {
    const question = { title: t('samlUnlinkTitle'), description: t('samlUnlinkDescription', { email: who }), confirmLabel: t('samlUnlinkButton') };
    if (!(await confirm(question))) return;
    const act = async () => {
      if (!(await unlinkIdentity(who, c.token))) throw new Error(t('samlNotLinked', { email: who }));
    };
    clear(await run(act, t('samlUnlinkedToast', { email: who })));
  };
  return (
    <SectionPanel title={t('samlAccountsTitle')} description={t('samlAccountsDescription')}>
      <div className="space-y-3">
        <FormRow>
          <FormField label={t('samlAccountEmailLabel')} htmlFor="saml-email">
            <Input id="saml-email" type="email" autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} />
          </FormField>
          <FormField label={t('samlSubjectLabel')} htmlFor="saml-subject" description={t('samlSubjectDescription')}>
            <Input id="saml-subject" autoComplete="off" value={subject} onChange={(e) => setSubject(e.target.value)} />
          </FormField>
        </FormRow>
        <div className="flex flex-wrap gap-2">
          <Button
            disabled={locked || off != null || who === '' || subject.trim() === ''}
            disabledReason={off}
            onClick={() => void run(() => linkIdentity(who, c.token, subject.trim()), t('samlLinkedToast', { email: who })).then(clear)}
          >
            {t('samlLinkButton')}
          </Button>
          <Button variant="outline" disabled={locked || who === ''} onClick={() => void unlink()}>
            {t('samlUnlinkButton')}
          </Button>
        </div>
      </div>
    </SectionPanel>
  );
}

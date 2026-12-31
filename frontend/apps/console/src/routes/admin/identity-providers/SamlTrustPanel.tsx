// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What a SAML connection trusts of its provider: the sign-in address and the signing certificates.
// Metadata only proposes; each proposal has its own tick and its own button.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ShieldCheck } from 'lucide-react';
import {
  approveSamlEndpoint,
  confirmSamlCertificate,
  importSamlMetadata,
  retireSamlCertificate,
  type SamlCertificate,
} from '@/lib/api/saml-connections';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { Detail, DetailList } from '@/components/ui/detail-list';
import { Disclosure } from '@/components/ui/disclosure';
import { SectionPanel } from '@/components/ui/section-panel';
import { formatTime } from '@/lib/utils';
import type { SamlPanelProps } from './SamlConnectionPage';
import { MetadataInput } from './SamlConnections';
import { checkMetadata, inValidity } from './samlForm';
import '@/i18n/lazy/identityProviders';

export function SamlTrustPanel(props: SamlPanelProps) {
  const { connection: c, locked, off, run } = props;
  const { t } = useTranslation('identityProviders');
  const [metadata, setMetadata] = useState('');
  const current = c.certificates.filter((x) => x.state !== 'retired');
  const retired = c.certificates.filter((x) => x.state === 'retired');
  const by = (who?: string | null, at?: string | null) => t('approvedBy', { by: who ?? t('none'), at: at ? formatTime(at) : t('none') });
  return (
    <div className="space-y-4">
      <SectionPanel title={t('samlEndpointTitle')} description={t('samlEndpointDescription')}>
        <div className="space-y-4">
          <DetailList>
            <Detail label={t('samlEntityIdLabel')} className="break-all">{c.entityId}</Detail>
            <Detail label={t('samlSsoUrlLabel')} className="break-all">
              {c.ssoUrl ? `${c.ssoUrl} · ${by(c.ssoUrlApprovedBy, c.ssoUrlApprovedAt)}` : t('none')}
            </Detail>
            {c.pendingSsoUrl && (
              <Detail label={t('samlPendingSsoUrlLabel')} className="break-all">
                {c.pendingSsoUrl} <Badge variant="warning">{t('discoveryPendingBadge')}</Badge>
              </Detail>
            )}
          </DetailList>
          {c.pendingSsoUrl && (
            <Acknowledged
              key={c.pendingSsoUrl}
              label={t('samlEndpointReviewed')}
              button={t('samlApproveEndpointButton')}
              locked={locked}
              reason={off}
              onAct={() => run(() => approveSamlEndpoint(c.token, c.pendingSsoUrl ?? '', c.trustRevision), t('samlEndpointApprovedToast'))}
            />
          )}
        </div>
      </SectionPanel>

      <SectionPanel title={t('samlCertificatesTitle')} description={t('samlCertificatesDescription')}>
        <div className="space-y-3">
          {current.length === 0 && <p className="text-sm text-muted-foreground">{t('samlNoCertificates')}</p>}
          {current.map((cert) => <CertificateCard key={cert.fingerprintSha256} cert={cert} {...props} />)}
          {retired.length > 0 && (
            <Disclosure summary={t('samlRetiredCertificates', { count: retired.length })} contentClassName="mt-2 space-y-3">
              {retired.map((cert) => <CertificateCard key={cert.fingerprintSha256} cert={cert} {...props} />)}
            </Disclosure>
          )}
        </div>
      </SectionPanel>

      <SectionPanel title={t('samlImportTitle')} description={t('samlImportDescription')}>
        <div className="space-y-3">
          <MetadataInput value={metadata} onChange={setMetadata} disabled={locked || off != null} />
          <Button
            disabled={locked || off != null || metadata.trim() === '' || checkMetadata(metadata) != null}
            disabledReason={off}
            onClick={() => void run(() => importSamlMetadata(c.token, metadata), t('samlImportedToast')).then((ok) => ok && setMetadata(''))}
          >
            {t('samlImportButton')}
          </Button>
        </div>
      </SectionPanel>
    </div>
  );
}

const STATES = {
  staged: ['warning', 'samlCertStaged'],
  active: ['success', 'samlCertActive'],
  retired: ['outline', 'samlCertRetired'],
} as const;

function CertificateCard({ cert, connection: c, locked, off, run }: SamlPanelProps & { cert: SamlCertificate }) {
  const { t } = useTranslation('identityProviders');
  const confirm = useConfirm();
  const [tone, label] = STATES[cert.state as keyof typeof STATES] ?? STATES.retired;
  const fingerprint = cert.fingerprintSha256;
  const at = (time?: string | null) => (time ? formatTime(time) : t('none'));
  const retire = async () => {
    const question = { title: t('samlRetireTitle'), description: t('samlRetireDescription', { fingerprint }), confirmLabel: t('samlRetireButton') };
    if (await confirm(question)) await run(() => retireSamlCertificate(c.token, fingerprint), t('samlRetiredToast'));
  };
  return (
    <div className="space-y-3 rounded-md border border-border p-4" data-testid={`certificate-${fingerprint}`}>
      <div className="flex flex-wrap items-center gap-2">
        <span className="break-all text-sm font-medium">{cert.subject}</span>
        <Badge variant={tone}>{t(label)}</Badge>
        {cert.state !== 'retired' && !inValidity(cert) && <Badge variant="destructive">{t('samlCertOutsideValidity')}</Badge>}
      </div>
      <DetailList>
        <Detail label={t('samlFingerprintLabel')} className="break-all font-mono text-xs">{fingerprint}</Detail>
        <Detail label={t('samlValidityLabel')}>{`${at(cert.notBefore)} – ${at(cert.notAfter)}`}</Detail>
        <Detail label={t('samlStagedLabel')}>{t('approvedBy', { by: cert.stagedBy, at: at(cert.stagedAt) })}</Detail>
        {cert.confirmedBy && <Detail label={t('samlConfirmedLabel')}>{t('approvedBy', { by: cert.confirmedBy, at: at(cert.confirmedAt) })}</Detail>}
        {cert.retiredBy && <Detail label={t('samlRetiredLabel')}>{t('approvedBy', { by: cert.retiredBy, at: at(cert.retiredAt) })}</Detail>}
      </DetailList>
      {cert.state === 'staged' && (
        <Acknowledged
          label={t('samlFingerprintCompared')}
          button={t('samlConfirmCertificateButton')}
          locked={locked}
          reason={off ?? (inValidity(cert) ? null : t('samlCertOutsideValidity'))}
          onAct={() => run(() => confirmSamlCertificate(c.token, fingerprint, c.trustRevision), t('samlCertificateConfirmedToast'))}
        />
      )}
      {cert.state === 'active' && (
        <Button variant="outline" size="sm" disabled={locked} onClick={() => void retire()}>
          {t('samlRetireButton')}
        </Button>
      )}
    </div>
  );
}

/** A tick that somebody checked, and only then the button. */
function Acknowledged({ label, button, locked, reason, onAct }: {
  label: string;
  button: string;
  locked: boolean;
  reason: string | null;
  onAct: () => void;
}) {
  const [checked, setChecked] = useState(false);
  return (
    <div className="space-y-3">
      <CheckboxField label={label} checked={checked} onChange={setChecked} disabled={locked || reason != null} />
      <Button size="sm" disabled={locked || reason != null || !checked} disabledReason={reason} onClick={onAct}>
        <ShieldCheck size={14} /> {button}
      </Button>
    </div>
  );
}

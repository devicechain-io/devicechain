// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The way in from Solution setup. It shows nothing where the installation has packages turned off.
import { Link } from 'react-router-dom';
import { FileUp } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { SectionPanel } from '@/components/ui/section-panel';
import '@/i18n/lazy/automationPackages';
import { mayImport, usePackageOffer } from './access';

const IMPORT_PATH = '/solution-setup/import';

export function PackageImportCard() {
  const { t } = useTranslation('automationPackages');
  const { claims } = useAuth();
  const { data } = usePackageOffer(mayImport(claims), useTenantSession());
  if (data !== 'on' && data !== 'upgrading') return null;
  return (
    <SectionPanel title={t('cardTitle')} description={t('cardHelp')}>
      {data === 'upgrading' ? <p className="text-sm">{t('problem_UPGRADE_IN_PROGRESS')}</p> : (
        <div className="flex flex-wrap items-center gap-3">
          <Button asChild variant="outline"><Link to={IMPORT_PATH}><FileUp size={16} /> {t('cardAction')}</Link></Button>
          <Badge variant="secondary">{t('preview')}</Badge>
        </div>
      )}
    </SectionPanel>
  );
}

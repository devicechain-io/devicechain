// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId } from 'react';
import { ArrowRight, Plus } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from '@/components/ui/dialog';
import type { ImportSource } from './DashboardImportDrawer';
import { DASHBOARD_TEMPLATES, templateJson } from './templates';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/dashboards';

const PREVIEW_THEMES = ['light', 'dark'] as const;

export function DashboardTemplateGallery({
  open,
  onOpenChange,
  onBlank,
  onTemplate,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onBlank: () => void;
  onTemplate: (source: ImportSource) => void;
}) {
  const { t } = useTranslation('dashboards');
  const galleryId = useId();

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button data-shot="new-button"><Plus /> {t('newDashboard')}</Button>
      </DialogTrigger>
      <DialogContent
        data-shot="drawer"
        data-shot-drawer="dashboard-new"
        className="flex max-h-[calc(100dvh-2rem)] max-w-6xl flex-col gap-0 overflow-hidden p-0"
      >
        <div className="flex shrink-0 flex-wrap items-start justify-between gap-3 px-4 py-4 pe-11 sm:px-6 sm:pe-12">
          <div className="min-w-0">
            <DialogTitle className="text-xl font-semibold">{t('newDashboard')}</DialogTitle>
            <DialogDescription className="mt-1 text-sm text-muted-foreground">{t('templatesNote')}</DialogDescription>
          </div>
          <Button variant="outline" onClick={() => { onOpenChange(false); onBlank(); }}>
            <Plus /> {t('templateStartBlank')}
          </Button>
        </div>
        <div className="min-h-0 overflow-y-auto px-4 pb-4 pt-1 sm:px-6 sm:pb-6">
          <ul role="list" className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
            {DASHBOARD_TEMPLATES.map((template) => {
              const name = t(template.definition.title);
              const description = t('template' + template.copy + 'Description');
              const devices = t('template' + template.copy + 'Devices');
              const detailId = galleryId + template.id;
              return (
                <li key={template.id} className="min-w-0">
                  <Button
                    type="button"
                    variant="outline"
                    aria-label={name}
                    aria-describedby={detailId}
                    data-shot="dashboard-template"
                    className="flex h-full w-full flex-col items-stretch justify-start gap-0 overflow-hidden whitespace-normal rounded-lg p-0 text-start hover:border-primary"
                    onClick={() => {
                      onOpenChange(false);
                      onTemplate({ text: templateJson(template, t), name });
                    }}
                  >
                    {/* Sample capture of this layout using the shipped dashboard renderer. */}
                    {/* One capture per Console theme; the hidden one never loads. */}
                    {PREVIEW_THEMES.map((theme) => (
                      <img
                        key={theme}
                        src={'/dashboard-templates/' + template.id + '-' + theme + '.webp'}
                        alt=""
                        width={640}
                        height={280}
                        loading="lazy"
                        decoding="async"
                        className={cn('aspect-[16/7] w-full border-b border-border bg-muted object-cover', theme === 'dark' ? 'hidden dark:block' : 'dark:hidden')}
                      />
                    ))}
                    <span className="flex flex-1 flex-col gap-1 px-3 py-2.5">
                      <span className="flex items-center justify-between gap-2 font-semibold">
                        {name}
                        <ArrowRight aria-hidden className="text-muted-foreground" />
                      </span>
                      <span id={detailId} className="flex flex-1 flex-col gap-2 text-xs font-normal leading-relaxed">
                        <span className="flex-1 text-foreground/80">{description}</span>
                        <span className="font-medium">{devices}</span>
                      </span>
                    </span>
                  </Button>
                </li>
              );
            })}
          </ul>
        </div>
      </DialogContent>
    </Dialog>
  );
}

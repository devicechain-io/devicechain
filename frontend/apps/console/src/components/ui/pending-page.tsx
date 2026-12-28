// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import type { QueryState } from '@/lib/hooks/use-query';
import { EMPTY_STATE_ACTION_CLASS, EmptyState } from './empty-state';
import { ErrorState } from './error-state';
import { LoadingState } from './loading-state';
import { PageShell, type PageShellProps } from './page-shell';

/** A record that is not there. Not an error: say so calmly and offer the way back to the list. */
export function NotFoundState({ id, back = '..' }: {
  id: string;
  /** The list. Relative to the URL path, so `..` is right for `/things/:token`. */
  back?: string;
}) {
  const { t } = useTranslation('common');
  return (
    <EmptyState
      description={t('recordNotFound', { id })}
      action={<Link to={back} relative="path" className={EMPTY_STATE_ACTION_CLASS}>{t('backToList')}</Link>}
    />
  );
}

interface Pending {
  id: string;
  query: Pick<QueryState<unknown>, 'loading' | 'error' | 'refetch'>;
  back?: string;
}

/** `PendingPage` without its page, for a record shown inside something else. */
export function PendingRecord({ id, query, back }: Pending) {
  return query.loading ? <LoadingState />
    : query.error ? <ErrorState description={query.error} onRetry={query.refetch} />
      : <NotFoundState id={id} back={back} />;
}

/**
 * What a detail page shows until it has its record: loading, a failed read with Retry, or not
 * found with the way back. Return it whenever the record is missing (`if (!record) return …`),
 * so a refresh of a loaded record never takes the page over.
 */
export function PendingPage({ banner, description, ...pending }: Pending & Pick<PageShellProps, 'banner' | 'description'>) {
  return <PageShell title={pending.id} banner={banner} description={description}><PendingRecord {...pending} /></PageShell>;
}

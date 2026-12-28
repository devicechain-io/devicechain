// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useContext, type ReactNode } from 'react';
import { CopyToken } from '@/components/ui/copy-token';
import { PageShell, type PageShellProps } from '@/components/ui/page-shell';

/**
 * Set by the approvals inbox around a review it shows in place. A review drawn without it is on its own page.
 */
export interface EmbeddedReviewValue {
  /** Where a sign-in made for a fresh second factor comes back to. */
  returnTo: string;
  /** Called after the review changed something, so the list is read again. */
  onChanged: () => void;
  /** Changes whenever the inbox is read again: what the review says this person may do is then read again too. */
  round: number;
}
/** The facts of a review: a quiet name beside its value, or above it on a phone. */
export const FACTS = 'grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-[12rem_1fr] [&>dt]:text-muted-foreground';
/** The digest a decision is bound to: always in full, and copied with one click. */
export const Digest = ({ value }: { value: string }) =>
  <CopyToken value={value} className="max-w-full text-left [&>span]:whitespace-normal [&>span]:wrap-anywhere" />;
const noop = () => {};
export const EmbeddedReview = createContext<EmbeddedReviewValue | null>(null);
export const useEmbedded = () => useContext(EmbeddedReview) !== null;
export const useReturnPath = (ownPage: string) => useContext(EmbeddedReview)?.returnTo ?? ownPage;
export const useInboxRound = () => useContext(EmbeddedReview)?.round ?? 0;
export const useReviewChanged = () => useContext(EmbeddedReview)?.onChanged ?? noop;

/**
 * The frame of one review, on its own page or opened in the inbox. In the inbox what is being decided comes
 * first and the decision last, with `notices` (refusals, the second factor, a rejection note) next to the
 * buttons that caused them.
 */
export function ReviewFrame({ title, parent, titleAdornment, description, action, notices, banner, children }: {
  title: string;
  /** On its own page: where the top bar leads back to. */
  parent?: PageShellProps['parent'];
  titleAdornment?: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
  notices?: ReactNode;
  banner?: string;
  children?: ReactNode;
}) {
  if (useEmbedded()) {
    return <section aria-label={title} className="space-y-4">
      {children}
      {notices}
      {action && <div className="flex flex-wrap items-center gap-2">{action}</div>}
    </section>;
  }
  return <PageShell title={title} parent={parent} titleAdornment={titleAdornment} description={description} action={action} banner={banner}>
    <div className="space-y-4">{notices}{children}</div>
  </PageShell>;
}

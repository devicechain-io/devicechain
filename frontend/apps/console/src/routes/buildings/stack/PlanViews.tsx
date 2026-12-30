// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The choice between the flat plan and the building in 3D. three.js is loaded when 3D is chosen. When it
// cannot be shown, or stops, the flat plan is back with a word about why, and what was chosen stays.
import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Box, Layers, Square, type LucideIcon } from 'lucide-react';
import type { StageLoss } from '@devicechain/host-widgets/viewport3d';
import { Button } from '@/components/ui/button';
import { Notice } from '@/components/ui/notice';
import { SegmentedControl } from '@/components/ui/segmented-control';
import '@/i18n/lazy/buildings';
import { StackView, type StackViewProps } from './StackView';

export type Shown = 'plan' | StackViewProps['kind'];
export const FLAT: Shown = 'plan';
const VIEWS: { value: Shown; label: 'viewPlanFlat' | 'viewStack' | 'viewFull'; Icon: LucideIcon }[] = [
  { value: FLAT, label: 'viewPlanFlat', Icon: Square }, { value: 'stack', label: 'viewStack', Icon: Layers }, { value: 'full', label: 'viewFull', Icon: Box },
];

interface PlanViewsProps extends Omit<StackViewProps, 'kind' | 'onUnavailable'> {
  shown: Shown;
  onShow: (view: Shown) => void;
  /** The flat plan of the chosen floor. */
  children: ReactNode;
}

export function PlanViews({ shown, onShow, children, ...stack }: PlanViewsProps) {
  const { t } = useTranslation('buildings');
  const [gone, setGone] = useState<{ why: StageLoss; from: StackViewProps['kind']; focused: boolean }>();
  const root = useRef<HTMLDivElement>(null);
  const notice = useRef<HTMLDivElement>(null);
  // Whoever worked in the 3D view with the keyboard would otherwise start at the top of the page again.
  useLayoutEffect(() => { if (gone?.focused) notice.current?.focus(); }, [gone]);
  const choose = (next: Shown) => { setGone(undefined); onShow(next); };
  return (
    <div ref={root} className="space-y-3">
      <SegmentedControl<Shown>
        ariaLabel={t('view')}
        value={shown}
        onValueChange={choose}
        options={VIEWS.filter(({ value }) => value !== 'stack' || stack.floors.length > 1).map(({ value, label, Icon }) => ({ value, label: <><Icon size={14} aria-hidden />{t(label)}</> }))}
      />
      {gone && (
        <Notice ref={notice} tabIndex={-1} role="alert" className="outline-none" action={<Button variant="outline" size="sm" onClick={() => choose(gone.from)}>{t('common:tryAgain')}</Button>}>
          {t(gone.why === 'lost' ? 'stackLost' : 'stackMissing')}
        </Notice>
      )}
      {shown === 'plan' ? children : (
        <StackView {...stack} kind={shown} onUnavailable={(why) => {
          setGone({ why, from: shown, focused: !!root.current?.contains(document.activeElement) });
          onShow(FLAT);
        }} />
      )}
    </div>
  );
}

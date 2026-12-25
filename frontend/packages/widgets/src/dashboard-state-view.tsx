// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  MAX_STATE_DEPTH, popDashboardState, pushDashboardState, readStateStack, resolveStateStack,
  validateBinds, withStateStack, type DeviceResolver,
} from '@devicechain/dashboards';
import { useEffect, useMemo, useState } from 'react';
import { StateBreadcrumbs, stateWords } from './state-breadcrumbs';
import type { DashboardLayout, DashboardRendererProps } from './dashboard-renderer';

export interface StateNavigation {
  search: string;
  navigate: (params: URLSearchParams) => void;
  /** The signed-in resolver. Synthetic previews omit it. */
  resolver?: Pick<DeviceResolver, 'deviceExists' | 'deviceType'>;
}

export default function DashboardStateView({ Layout, ...props }: DashboardRendererProps & { stateNavigation: StateNavigation; Layout: typeof DashboardLayout }) {
  const { definition, stateNavigation: { search, navigate, resolver } } = props;
  const stack = useMemo(() => readStateStack(search), [search]);
  const resolved = useMemo(() => resolveStateStack(definition, stack), [definition, stack]);
  const slot = resolved?.device?.slot;
  const token = resolved?.device?.token;
  const [verified, setVerified] = useState<{ slot: string; token: string; allowed: boolean }>();
  useEffect(() => {
    setVerified(undefined);
    if (!resolver || !slot || !token) return;
    let current = true;
    void validateBinds({ [slot]: token }, resolver, definition).then(({ ok }) => {
      if (current) setVerified({ slot, token, allowed: ok[slot] === token });
    });
    return () => { current = false; };
  }, [definition, resolver, slot, token]);
  const verifiedCurrent = verified?.slot === slot && verified?.token === token ? verified : undefined;
  const checking = resolver && slot && !verifiedCurrent;
  const refused = !resolved || verifiedCurrent?.allowed === false;
  const words = stateWords();
  const go = (next: NonNullable<typeof stack>) => navigate(withStateStack(search, next));
  const breadcrumbs = (refused || checking || stack?.length)
    ? <StateBreadcrumbs root={definition.title} names={resolved?.names ?? []}
        pop={(depth) => go(popDashboardState(stack ?? [], depth))} />
    : undefined;

  if (refused || checking) {
    return <>{breadcrumbs}<p role={refused ? 'alert' : 'status'}>{refused ? words.refused : words.checking}</p></>;
  }
  const push = (id: string, deviceToken: string) => {
    const next = pushDashboardState(definition, stack ?? [], id, deviceToken);
    if (next) go(next);
  };
  const bindings = slot && token ? { ...props.bindings, [slot]: { kind: 'device' as const, deviceToken: token } } : props.bindings;
  const { candidates, select } = props;
  const slots = slot && definition.slots
    ? { ...definition.slots, [slot]: { ...definition.slots[slot], boardPicker: false } }
    : definition.slots;
  return <Layout
    {...props}
    key={withStateStack('', stack ?? []).toString()}
    commandBoard={definition}
    definition={resolved.widgets === definition.widgets ? definition : { ...definition, slots, widgets: resolved.widgets }}
    bindings={bindings}
    select={select && ((target) => { if (target.slot !== slot) select(target); })}
    candidates={slot && candidates ? (name) => name === slot ? Promise.resolve([]) : candidates(name) : candidates}
    breadcrumbs={breadcrumbs}
    pushState={(stack?.length ?? 0) >= MAX_STATE_DEPTH ? undefined : { label: words.open, open: push }}
  />;
}

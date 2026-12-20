// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  BROADCAST_HOLD_SECONDS, BROADCAST_MAX_SCENES, BROADCAST_MAX_WIDGETS, BROADCAST_SCENE_SECONDS,
  BROADCAST_SEVERITIES, BROADCAST_TRANSITIONS, broadcastAlarmScopes, parseBroadcastShow,
  type AlarmRow, type AlarmStreamSink, type AlarmSubscription, type BroadcastAlarmScope, type BroadcastScene, type BroadcastShow,
} from '@devicechain/dashboards';
import BroadcastPlayer, { type BroadcastPlayerProps } from '@devicechain/host-widgets/broadcast';
import '@devicechain/host-widgets/broadcast.css';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Combobox } from '@/components/ui/combobox';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { IntegerInput } from '@/components/ui/integer-input';
import '@/i18n/lazy/dashboards';

const CURRENT_STEP = { 'aria-current': 'step' } as const;

function createPreviewFeed() {
  const slots = new Map<AlarmStreamSink, AlarmSubscription>();
  const publish = (sink: AlarmStreamSink, alarms: AlarmRow[]) => sink.next({ alarms, total: alarms.length });
  return {
    subscribeAlarms(subscription: AlarmSubscription, sink: AlarmStreamSink) {
      slots.set(sink, subscription);
      publish(sink, []);
      return () => { slots.delete(sink); };
    },
    raise(scope: BroadcastAlarmScope, name: string) {
      const { datasource } = scope;
      const raisedTime = new Date().toISOString();
      const row: AlarmRow = {
        token: 'preview', originatorType: 'device', originatorToken: datasource.kind === 'device' ? datasource.deviceToken : 'preview',
        alarmKey: name, metricKey: scope.frames.flatMap((frame) => frame.measurements)[0] ?? '',
        severity: 'CRITICAL', state: 'ACTIVE', raisedTime, lastValue: null,
        acknowledged: false, clearedTime: null, acknowledgedTime: null, acknowledgedBy: null,
      };
      for (const [sink, sub] of slots) publish(sink, JSON.stringify(sub.datasource) === JSON.stringify(datasource) ? [row] : []);
    },
  };
}

export default function BroadcastEditor({ renderer, close, apply }: {
  renderer: BroadcastPlayerProps['renderer'];
  close: () => void;
  apply: (show: BroadcastShow | undefined) => void;
}) {
  const { t, i18n } = useTranslation('dashboards');
  const definition = renderer.definition;
  const [enabled, setEnabled] = useState(!!definition.broadcast);
  const [show, setShow] = useState<BroadcastShow>(() => definition.broadcast ?? {
    scenes: [{ title: definition.title, durationSeconds: 12, transition: 'push' }],
  });
  const [selected, setSelected] = useState(0);
  const [preview, setPreview] = useState(false);
  const [previewFeed] = useState(createPreviewFeed);
  const scene = show.scenes[selected];
  const parsed = parseBroadcastShow(show);
  // Keep the show envelope through normalization, including its opaque stored fields.
  // Parsed optional fields may be absent after the author clears them.
  const { site: _site, alarm: _alarm, ...envelope } = show;
  const valid = parsed && { ...envelope, ...parsed };
  const previewScope = preview && valid?.alarm ? broadcastAlarmScopes(definition, valid, renderer.bindings)[0] : undefined;
  const fieldClass = 'grid gap-1 text-sm font-medium';

  function sceneChange(patch: Partial<BroadcastScene>) {
    setShow({ ...show, scenes: show.scenes.map((item, index) => index === selected ? { ...item, ...patch } : item) });
  }
  function add() {
    setSelected(show.scenes.length);
    setShow({ ...show, scenes: [...show.scenes, { title: '', durationSeconds: 12, transition: 'pan' }] });
  }
  function move(step: -1 | 1) {
    const scenes = [...show.scenes];
    [scenes[selected], scenes[selected + step]] = [scenes[selected + step], scenes[selected]];
    setShow({ ...show, scenes });
    setSelected(selected + step);
  }
  function remove() {
    const scenes = show.scenes.filter((_, index) => index !== selected);
    setSelected(Math.min(selected, scenes.length - 1));
    setShow({ ...show, scenes });
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent className="max-w-5xl">
        <DialogTitle>{t('broadcastEdit')}</DialogTitle>
        <DialogDescription>{t('broadcastDescription')}</DialogDescription>
        <label className="flex items-center gap-2 text-sm font-medium">
          <Checkbox checked={enabled} onCheckedChange={(on) => { setEnabled(on === true); setPreview(false); }} />
          {t('broadcastEnable')}
        </label>
        {enabled && preview && valid ? (
          <div className="h-[min(64vh,680px)] min-h-72 overflow-hidden rounded-md border">
            {/* The keyboard scope is a prop value, not prose. */}
            {/* eslint-disable-next-line i18next/no-literal-string */}
            <BroadcastPlayer show={valid} renderer={renderer} demo demoAlarms={previewFeed} keyboard="local"
              locale={i18n.resolvedLanguage ?? i18n.language}
              label={(key, values) => key === 'more' ? t('broadcast_more', { count: values?.count ?? 0 }) : t(`broadcast_${key}`)} />
          </div>
        ) : enabled && (
          <>
            <label className={fieldClass}>{t('broadcastSite')}
              <Input value={show.site ?? ''} onChange={(e) => setShow({ ...show, site: e.target.value })} />
            </label>
            <div className="grid gap-4 md:grid-cols-[minmax(10rem,1fr)_2fr]">
              <div className="space-y-2">
                <h3 className="text-sm font-semibold">{t('broadcastScenes')}</h3>
                <ol className="max-h-48 space-y-1 overflow-auto">
                  {show.scenes.map((item, index) => (
                    <li key={index}>
                      <Button variant={index === selected ? 'secondary' : 'outline'} size="sm" className="w-full justify-start"
                        {...(index === selected ? CURRENT_STEP : {})} onClick={() => setSelected(index)}>
                        {index + 1}. {item.title || t('broadcast_scene')}
                      </Button>
                    </li>
                  ))}
                </ol>
                <Button variant="outline" size="sm" onClick={add} disabled={show.scenes.length >= BROADCAST_MAX_SCENES}>{t('broadcastAdd')}</Button>
              </div>
              <div className="grid content-start gap-3 rounded-md border p-3">
                <label className={fieldClass}>{t('broadcastTitle')}
                  <Input value={scene.title} onChange={(e) => sceneChange({ title: e.target.value })} />
                </label>
                <label className={fieldClass}>{t('broadcastCaption')}
                  <Input value={scene.caption ?? ''} onChange={(e) => sceneChange({ caption: e.target.value })} />
                </label>
                <div className="grid grid-cols-2 gap-3">
                  <label className={fieldClass}>{t('broadcastDuration')}
                    <IntegerInput value={scene.durationSeconds} onChange={(durationSeconds) => sceneChange({ durationSeconds })} />
                    <span className="text-xs font-normal text-muted-foreground">
                      {t('broadcastRange', { min: BROADCAST_SCENE_SECONDS[0], max: BROADCAST_SCENE_SECONDS[1] })}
                    </span>
                  </label>
                  <label className={fieldClass}>{t('broadcastTransition')}
                    <Combobox allowClear={false} ariaLabel={t('broadcastTransition')} value={scene.transition}
                      options={BROADCAST_TRANSITIONS.map((name) => ({ value: name, label: t(`broadcastTransition_${name}`) }))}
                      onChange={(transition) => sceneChange({ transition: transition as BroadcastScene['transition'] })} />
                  </label>
                </div>
                <fieldset className="grid max-h-36 gap-1 overflow-auto text-sm">
                  <legend className="font-medium">{t('broadcastFrame')}</legend>
                  <label className="flex items-center gap-2">
                    <Checkbox checked={scene.widgetIds === undefined} onCheckedChange={() => sceneChange({ widgetIds: undefined })} />
                    {t('broadcastWhole')}
                  </label>
                  {[...new Set([...definition.widgets.map((widget) => widget.id), ...(scene.widgetIds ?? [])])].map((id) => {
                    const widget = definition.widgets.find((item) => item.id === id);
                    const title = widget?.options?.title;
                    const selectedIds = scene.widgetIds ?? [];
                    const included = selectedIds.includes(id);
                    return (
                      <label key={id} className="flex items-center gap-2">
                        <Checkbox checked={included} disabled={!included && selectedIds.length >= BROADCAST_MAX_WIDGETS}
                          onCheckedChange={() => {
                            const widgetIds = included ? selectedIds.filter((key) => key !== id) : [...selectedIds, id];
                            sceneChange({ widgetIds: widgetIds.length > 0 ? widgetIds : undefined });
                          }} />
                        {widget ? (typeof title === 'string' && title) || id : t('broadcastMissingWidget', { id })}
                      </label>
                    );
                  })}
                </fieldset>
                <div className="flex flex-wrap gap-2">
                  <Button size="sm" variant="outline" disabled={selected === 0} onClick={() => move(-1)}>{t('broadcastEarlier')}</Button>
                  <Button size="sm" variant="outline" disabled={selected === show.scenes.length - 1} onClick={() => move(1)}>{t('broadcastLater')}</Button>
                  <Button size="sm" variant="outline" disabled={show.scenes.length === 1} onClick={remove}>{t('broadcastRemove')}</Button>
                </div>
              </div>
            </div>
            <label className="flex items-center gap-2 text-sm font-medium">
              <Checkbox checked={!!show.alarm} onCheckedChange={(on) => setShow({ ...show,
                alarm: on === true ? { minimumSeverity: 'MAJOR', holdSeconds: 8 } : undefined,
              })} />
              {t('broadcastCut')}
            </label>
            {show.alarm && (
              <div className="grid grid-cols-2 gap-3">
                <label className={fieldClass}>{t('broadcastMinimum')}
                  <Combobox allowClear={false} ariaLabel={t('broadcastMinimum')} value={show.alarm.minimumSeverity}
                    options={BROADCAST_SEVERITIES.map((severity) => ({ value: severity, label: t(`broadcastSeverity_${severity}`) }))}
                    onChange={(minimumSeverity) => setShow({ ...show, alarm: { holdSeconds: show.alarm!.holdSeconds,
                      minimumSeverity: minimumSeverity as NonNullable<BroadcastShow['alarm']>['minimumSeverity'] } })} />
                </label>
                <label className={fieldClass}>{t('broadcastHold')}
                  <IntegerInput value={show.alarm.holdSeconds}
                    onChange={(holdSeconds) => setShow({ ...show, alarm: { minimumSeverity: show.alarm!.minimumSeverity, holdSeconds } })} />
                  <span className="text-xs font-normal text-muted-foreground">
                    {t('broadcastRange', { min: BROADCAST_HOLD_SECONDS[0], max: BROADCAST_HOLD_SECONDS[1] })}
                  </span>
                </label>
              </div>
            )}
          </>
        )}
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="outline" onClick={close}>{t('broadcastCancel')}</Button>
          {previewScope && <Button variant="outline" onClick={() => previewFeed.raise(previewScope, t('broadcastTestAlarm'))}>
            {t('broadcastRaise')}
          </Button>}
          {enabled && <Button variant="outline" disabled={!valid || (!!show.alarm && !valid.alarm)}
            onClick={() => setPreview((value) => !value)}>{t(preview ? 'broadcastBack' : 'broadcastPreview')}</Button>}
          <Button disabled={enabled && (!valid || (!!show.alarm && !valid.alarm))} onClick={() => apply(enabled ? valid : undefined)}>
            {t('broadcastApply')}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

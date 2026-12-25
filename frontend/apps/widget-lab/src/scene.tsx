// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { SyntheticDataSource, parseDashboardDefinition, type SlotBinding } from '@devicechain/dashboards';
import { createHostWidgetRegistry } from '@devicechain/host-widgets';
import { SceneSource, sceneTable, scenes, upgradeTable, widgets, words } from '@devicechain/host-widgets/scene3d';
import { DashboardRenderer } from '@devicechain/widgets';
import { useEffect, useMemo, useState } from 'react';
import { createRoot } from 'react-dom/client';
import './lab.css';
import './scene-lab.css';

const registry = createHostWidgetRegistry(widgets);
type Name = keyof typeof scenes;
const t = words();

// The lab owns every simulated input. The extension sees only SDK snapshots.
class SampleSource extends SyntheticDataSource {
  constructor(private readonly name: Name) {
    super();
  }
  override subscribeWidget(...[ds, sink]: Parameters<SyntheticDataSource['subscribeWidget']>) {
    if (ds.kind !== 'device') return () => {};
    let step = 0;
    const send = () => {
      const values =
        this.name === 'pump'
          ? [52.4, 1485 + Math.round(7 * Math.sin(step)), 83.6, 4.2, Math.round(65 + 13 * Math.sin(step / 5))]
          : [21.8, 23.6, 25.2, 19.3, 22.4, 29.7, 20.7, 24.6, 18.4];
      scenes[this.name].parts.forEach((part, i) => {
        sink.next({
          deviceToken: ds.deviceToken,
          id: part.id + step,
          occurredTime: new Date(Date.now() - (part.id === 'store' ? 90000 : 0)).toISOString(),
          name: part.measurement,
          value: values[i],
          eventType: 1,
          classifier: null,
        });
      });
      step++;
    };
    send();
    const timer = setInterval(send, 1200);
    return () => clearInterval(timer);
  }
  override subscribeAlarms(...[sub, sink]: Parameters<SyntheticDataSource['subscribeAlarms']>) {
    const ds = sub.datasource;
    if (ds?.kind === 'device')
      sink.next({
        total: 1,
        alarms: [
          {
            token: 'heat',
            originatorToken: ds.deviceToken,
            originatorType: 'DEVICE',
            alarmKey: 'temperature',
            metricKey: this.name === 'pump' ? 'bearing_temp' : 'zone_203',
            alarmName: t('band'),
            state: 'ACTIVE',
            severity: 'MAJOR',
            acknowledged: false,
            raisedTime: new Date().toISOString(),
            clearedTime: null,
            acknowledgedBy: null,
            acknowledgedTime: null,
            lastValue: null,
          },
        ],
      });
    return () => {};
  }
}

function Preview() {
  const [root, setRoot] = useState<HTMLElement | null>(null);
  const [name, setName] = useState<Name>('pump');
  const [dark, setDark] = useState(true);
  const [selection, setSelection] = useState<Record<string, SlotBinding>>({});
  const source = useMemo(() => new SampleSource(name), [name]);
  useEffect(() => () => source.disposeAll(), [source]);
  const definition = useMemo(() => {
    const scene = scenes[name];
    const item = sceneTable(scene, name, name === 'tower' ? 11 : 9, 'selected');
    const layout = { ...item.layout, medium: { ...item.layout.base, rows: 7 }, wide: { ...item.layout.base, rows: 6 } };
    return parseDashboardDefinition(
      {
        schemaVersion: 3,
        title: t(name),
        canvas: { breakpoints: { medium: 740, wide: 1500 } },
        slots: { [scene.slot]: { type: 'device' }, selected: { type: 'device' } },
        widgets: [upgradeTable({ ...item, layout })],
      },
      { catalog: registry.catalog },
    );
  }, [name]);
  return (
    <main ref={setRoot} className={'sc-lab lab-theme lab-theme-' + (dark ? 'dark' : 'light')}>
      <header>
        <strong>
          <svg
            viewBox="0 0 32 32"
            width="30"
            height="30"
            fill="none"
            stroke="currentColor"
            strokeWidth="2.4"
            strokeLinejoin="round"
          >
            <path d="M16 2 29 9.5 16 17 3 9.5ZM3 16l13 7.5L29 16M3 22.5 16 30l13-7.5" />
          </svg>
          {t('scene')}
        </strong>
        <nav>
          {(['pump', 'tower'] as const).map((id) => (
            <button
              key={id}
              aria-pressed={name === id}
              onClick={() => {
                setName(id);
                setSelection({});
              }}
            >
              {t(id)}
            </button>
          ))}
        </nav>
        <aside>
          <span>
            {selection.selected?.kind === 'device' && selection.selected.deviceToken + ' · '}
            {t('sample')}
          </span>
          <button aria-label={t('theme')} onClick={() => setDark(!dark)}>
            <svg
              width="22"
              height="22"
              viewBox="0 0 24 24"
              stroke="currentColor"
              strokeWidth="1.7"
              strokeLinecap="round"
              fill="none"
            >
              {dark ? (
                <>
                  <circle cx="12" cy="12" r="4" />
                  <path d="M12 1v2m0 18v2M1 12h2m18 0h2M4 4l2 2m12 12 2 2M4 20l2-2M18 6l2-2" />
                </>
              ) : (
                <path d="M21 14A9 9 0 0 1 10 3a9 9 0 1 0 11 11Z" />
              )}
            </svg>
          </button>
        </aside>
      </header>
      {root && (
        <SceneSource.Provider value={source}>
          <DashboardRenderer
            key={name}
            registry={registry}
            definition={definition}
            hub={source}
            themeRoot={root}
            seedHistory={false}
            bindings={{
              [scenes[name].slot]: { kind: 'device', deviceToken: name === 'pump' ? 'CHW-07' : 'RND-03' },
              ...selection,
            }}
            select={({ slot, binding }) => setSelection({ [slot]: binding })}
          />
        </SceneSource.Provider>
      )}
    </main>
  );
}

document.documentElement.lang = navigator.language;
createRoot(document.getElementById('scene')!).render(<Preview />);

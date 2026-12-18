// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { css, fontVar, optString, spaceVar, useSeverityColors, WidgetFrame, type WidgetProps } from '@devicechain/widget-sdk';

import { useDeviceInfo } from '../device-info-feed';
import { deviceInfoCell, infoColumns, metadataCell, metadataObject, presenceCell, snapshotText, textCell } from '../device-info-model';
import { deviceInfoStrings } from '../device-info-strings';
import { DeviceInfoValue } from '../device-info-value';
import { LevelEmpty } from '../level-readout';

export function EntityInfo({ widget, data }: WidgetProps) {
  const words = deviceInfoStrings();
  const colors = useSeverityColors();
  const token = widget.datasource?.kind === 'device' ? widget.datasource.deviceToken : undefined;
  const lookup = useDeviceInfo(token ? [token] : [], true);
  const title = optString(widget.options, 'title') ?? words.title;
  const info = token && lookup.status === 'ready' ? lookup.rows.get(token) : undefined;
  if (!info) {
    const message = !token ? words.choose : lookup.status === 'ready' ? words.unavailable : snapshotText(lookup.status, words).text;
    return <WidgetFrame title={title}><LevelEmpty message={message} /></WidgetFrame>;
  }

  const fleet = data.members;
  const presence = fleet?.members.find((member) => member.token === token)?.presence;
  const status = fleet?.status;
  const presenceValue = (source: 'presence' | 'lastSeen') =>
    status === 'forbidden' || status === 'unsupported'
      ? snapshotText(status, words)
      : presenceCell(presence, source, words);
  const attributes = Array.isArray(widget.options?.attributes)
    ? infoColumns(widget.options.attributes.map((item: unknown) =>
        item && typeof item === 'object' ? { ...item, source: 'metadata' } : item,
      ), words)
    : [];
  const metadata = attributes.length ? metadataObject(info.metadata) : undefined;
  const fields = [
    { key: 'token', label: words.token, cell: textCell(info.token, words) },
    { key: 'externalId', label: words.externalId, cell: textCell(info.externalId, words) },
    { key: 'presence', label: words.presence, cell: presenceValue('presence') },
    { key: 'lastSeen', label: words.lastSeen, cell: presenceValue('lastSeen') },
    { key: 'deviceType', label: words.deviceType, cell: deviceInfoCell(info, 'deviceType', words) },
    { key: 'location', label: words.location, cell: deviceInfoCell(info, 'location', words) },
    { key: 'area', label: words.area, cell: deviceInfoCell(info, 'area', words) },
    { key: 'customers', label: words.customers, cell: deviceInfoCell(info, 'customers', words) },
    ...attributes.map(({ id, key, heading }) => ({ key: id, label: heading, cell: metadataCell(metadata, key, words) })),
  ];
  return (
    <WidgetFrame title={title}>
      <div role="region" aria-label={title || words.title} tabIndex={0} style={{ height: '100%', overflow: 'auto', overflowWrap: 'anywhere', color: css('foreground') }}>
        <div style={{ fontSize: fontVar('lg'), fontWeight: 600 }}>{info.name || info.token}</div>
        {info.description && <p style={{ margin: `${spaceVar(1)} 0`, fontSize: fontVar('sm') }}>{info.description}</p>}
        <dl style={{ margin: `${spaceVar(2)} 0 0`, fontSize: fontVar('md') }}>
          {fields.map(({ key, label, cell }) => (
            <div key={key} style={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr) minmax(0, 2fr)', gap: spaceVar(2), marginBottom: spaceVar(1) }}>
              <dt style={{ color: css('muted-foreground') }}>{label}</dt>
              <dd style={{ margin: 0 }}><DeviceInfoValue cell={cell} words={words} colors={colors} /></dd>
            </div>
          ))}
        </dl>
      </div>
    </WidgetFrame>
  );
}

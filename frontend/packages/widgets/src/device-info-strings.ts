// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { viewerLocale } from '@devicechain/widget-sdk';

const en = {
  title: 'Device information', deviceType: 'Device type', token: 'Device token', externalId: 'External ID',
  location: 'Installed location', area: 'Areas', customers: 'Customers',
  presence: 'Presence', lastSeen: 'Last seen', since: 'Since', online: 'Online', offline: 'Offline',
  unknown: 'No status yet', loading: 'Loading…', failed: 'Could not read', forbidden: 'Access denied',
  unsupported: 'Unavailable from this data source', missing: 'Not recorded', unavailable: 'Device unavailable',
  choose: 'Choose a device', yes: 'Yes', no: 'No',
};

const es: typeof en = {
  title: 'Información del dispositivo', deviceType: 'Tipo de dispositivo', token: 'Token del dispositivo',
  externalId: 'ID externo', location: 'Ubicación de instalación', area: 'Áreas',
  customers: 'Clientes', presence: 'Conectividad', lastSeen: 'Última actividad', since: 'Desde',
  online: 'En línea', offline: 'Sin conexión', unknown: 'Sin estado todavía', loading: 'Cargando…',
  failed: 'No se pudo leer', forbidden: 'Acceso denegado', unsupported: 'No disponible en esta fuente de datos',
  missing: 'Sin registrar', unavailable: 'Dispositivo no disponible', choose: 'Elija un dispositivo', yes: 'Sí', no: 'No',
};

const zh: typeof en = {
  title: '设备信息', deviceType: '设备类型', token: '设备令牌', externalId: '外部 ID',
  location: '安装位置', area: '区域', customers: '客户', presence: '连接状态', lastSeen: '最后活动时间',
  since: '始于', online: '在线', offline: '离线', unknown: '暂无状态', loading: '正在加载…',
  failed: '无法读取', forbidden: '无访问权限', unsupported: '此数据源不提供此信息', missing: '未记录',
  unavailable: '设备不可用', choose: '请选择设备', yes: '是', no: '否',
};

const de: typeof en = {
  title: 'Geräteinformationen', deviceType: 'Gerätetyp', token: 'Gerätetoken', externalId: 'Externe ID',
  location: 'Installationsort', area: 'Bereiche', customers: 'Kunden',
  presence: 'Verbindungsstatus', lastSeen: 'Letzte Aktivität', since: 'Seit', online: 'Online', offline: 'Offline',
  unknown: 'Noch kein Status', loading: 'Wird geladen…', failed: 'Lesen fehlgeschlagen', forbidden: 'Zugriff verweigert',
  unsupported: 'In dieser Datenquelle nicht verfügbar', missing: 'Nicht erfasst', unavailable: 'Gerät nicht verfügbar',
  choose: 'Gerät auswählen', yes: 'Ja', no: 'Nein',
};

export type DeviceInfoStrings = typeof en;

export function deviceInfoStrings(): DeviceInfoStrings {
  const language = viewerLocale()?.toLowerCase().split('-')[0];
  return language === 'es' ? es : language === 'zh' ? zh : language === 'de' ? de : en;
}

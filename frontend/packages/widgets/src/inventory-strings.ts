// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { viewerLocale } from '@devicechain/widget-sdk';

const words = {
  en: {
    inventory: 'Fleet inventory', browse: 'Browse by', devices: 'Devices', assets: 'Asset tree', groups: 'Device groups',
    allDevices: 'All devices', roots: 'Root assets', children: 'Child assets', up: 'Parent level',
    pickAsset: 'Choose an asset to see its devices.', pickGroup: 'Choose a group to see its devices.',
    loading: 'Loading…', empty: 'No results on this page.', denied: 'This view is unavailable with your access.',
    failed: 'Couldn’t load this page.', retry: 'Retry', previous: 'Previous', next: 'Next',
    page: (n: string) => `Page ${n}`, picked: (name: string) => `Selected device: ${name}`,
  },
  es: {
    inventory: 'Inventario de la flota', browse: 'Explorar por', devices: 'Dispositivos', assets: 'Árbol de activos', groups: 'Grupos de dispositivos',
    allDevices: 'Todos los dispositivos', roots: 'Activos raíz', children: 'Activos secundarios', up: 'Nivel superior',
    pickAsset: 'Elige un activo para ver sus dispositivos.', pickGroup: 'Elige un grupo para ver sus dispositivos.',
    loading: 'Cargando…', empty: 'No hay resultados en esta página.', denied: 'Tu nivel de acceso no permite abrir esta vista.',
    failed: 'No se pudo cargar esta página.', retry: 'Reintentar', previous: 'Anterior', next: 'Siguiente',
    page: (n: string) => `Página ${n}`, picked: (name: string) => `Dispositivo seleccionado: ${name}`,
  },
  'zh-CN': {
    inventory: '设备清单', browse: '浏览方式', devices: '设备', assets: '资产树', groups: '设备组',
    allDevices: '所有设备', roots: '根资产', children: '子资产', up: '上一级',
    pickAsset: '选择资产以查看其设备。', pickGroup: '选择设备组以查看其设备。',
    loading: '正在加载…', empty: '此页没有结果。', denied: '当前权限无法访问此视图。',
    failed: '无法加载此页。', retry: '重试', previous: '上一页', next: '下一页',
    page: (n: string) => `第 ${n} 页`, picked: (name: string) => `已选设备：${name}`,
  },
  de: {
    inventory: 'Flotteninventar', browse: 'Durchsuchen nach', devices: 'Geräte', assets: 'Asset-Baum', groups: 'Gerätegruppen',
    allDevices: 'Alle Geräte', roots: 'Oberste Assets', children: 'Untergeordnete Assets', up: 'Übergeordnete Ebene',
    pickAsset: 'Wählen Sie ein Asset, um seine Geräte zu sehen.', pickGroup: 'Wählen Sie eine Gruppe, um ihre Geräte zu sehen.',
    loading: 'Wird geladen…', empty: 'Keine Ergebnisse auf dieser Seite.', denied: 'Ihre Zugriffsrechte erlauben diese Ansicht nicht.',
    failed: 'Diese Seite konnte nicht geladen werden.', retry: 'Erneut versuchen', previous: 'Zurück', next: 'Weiter',
    page: (n: string) => `Seite ${n}`, picked: (name: string) => `Ausgewähltes Gerät: ${name}`,
  },
};

export function inventoryStrings() {
  const language = viewerLocale()?.toLowerCase().split('-')[0];
  if (language === 'es' || language === 'de') return words[language];
  return language === 'zh' ? words['zh-CN'] : words.en;
}

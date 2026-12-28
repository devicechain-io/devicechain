// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Keep the selector's words with its lazy implementation, outside the shared viewer catalog.
import { viewerLocale } from '@devicechain/widget-sdk';
import { inLanguage } from './in-language';

const SELECTION_STRINGS = {
  en: {
    selectionUnavailable: 'Selection isn’t available here.', noTarget: 'No target slot configured.',
    liveSelection: 'Selection is available on the live dashboard.', selectTarget: (target: string) => `Select ${target}`,
    loading: 'Loading…', noOptions: 'No options', select: 'Select…', optionsFailed: 'Couldn’t load options.',
  },
  es: {
    selectionUnavailable: 'La selección no está disponible aquí.', noTarget: 'No se ha configurado una ranura de destino.',
    liveSelection: 'La selección está disponible en el panel en vivo.', selectTarget: (target: string) => `Seleccionar ${target}`,
    loading: 'Cargando…', noOptions: 'No hay opciones', select: 'Seleccionar…', optionsFailed: 'No se pudieron cargar las opciones.',
  },
  de: {
    selectionUnavailable: 'Eine Auswahl ist hier nicht verfügbar.', noTarget: 'Kein Zielplatz konfiguriert.',
    liveSelection: 'Die Auswahl ist auf dem Live-Dashboard verfügbar.', selectTarget: (target: string) => `${target} auswählen`,
    loading: 'Wird geladen…', noOptions: 'Keine Optionen', select: 'Auswählen…', optionsFailed: 'Die Optionen konnten nicht geladen werden.',
  },
  'zh-CN': {
    selectionUnavailable: '此处无法进行选择。', noTarget: '尚未配置目标槽位。',
    liveSelection: '可在实时仪表板中进行选择。', selectTarget: (target: string) => `选择 ${target}`,
    loading: '正在加载…', noOptions: '暂无选项', select: '请选择…', optionsFailed: '无法加载选项。',
  },
};

export function selectionStrings(locale: string | undefined = viewerLocale()) {
  return inLanguage(SELECTION_STRINGS, locale);
}

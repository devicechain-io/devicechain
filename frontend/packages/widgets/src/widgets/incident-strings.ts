// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { viewerLocale } from '@devicechain/widget-sdk';

const STRINGS = {
  en: {
    log: 'Event log', time: 'Time', kind: 'Event type', source: 'Source',
    kinds: ['Relationship added', 'Location', 'Measurement', 'Alert', 'State change', 'Command sent', 'Command response'],
    selectDevice: 'Select a device to see its events.', unavailable: 'Event history is unavailable in this viewer.',
    first: 'First page', next: 'Next page', refresh: 'Refresh events',
    loading: 'Loading events…', failed: 'Could not load this event page. Refresh to try again.',
    truncated: 'This event page is incomplete. Refresh or narrow the time range.',
    end: 'No more events in this window.', empty: 'No events in this window.',
    brush: 'Select time range', from: 'Selection start', to: 'Selection end',
    apply: 'Apply to board', cancel: 'Cancel', invalid: 'This time range could not be applied.',
  },
  es: {
    log: 'Registro de eventos', time: 'Hora', kind: 'Tipo de evento', source: 'Origen',
    kinds: ['Relación añadida', 'Ubicación', 'Medición', 'Alerta', 'Cambio de estado', 'Comando enviado', 'Respuesta al comando'],
    selectDevice: 'Selecciona un dispositivo para ver sus eventos.', unavailable: 'El historial de eventos no está disponible en este visor.',
    first: 'Primera página', next: 'Página siguiente', refresh: 'Actualizar eventos',
    loading: 'Cargando eventos…', failed: 'No se pudo cargar esta página de eventos. Actualiza para volver a intentarlo.',
    truncated: 'Esta página de eventos está incompleta. Actualiza o acorta el intervalo.',
    end: 'No hay más eventos en este intervalo.', empty: 'No hay eventos en este intervalo.',
    brush: 'Seleccionar intervalo', from: 'Inicio de la selección', to: 'Fin de la selección',
    apply: 'Aplicar al panel', cancel: 'Cancelar', invalid: 'No se pudo aplicar este intervalo.',
  },
  'zh-CN': {
    log: '事件日志', time: '时间', kind: '事件类型', source: '来源',
    kinds: ['已添加关系', '位置', '测量', '告警', '状态变更', '已发送命令', '命令响应'],
    selectDevice: '请选择设备以查看事件。', unavailable: '此查看器无法显示事件历史记录。',
    first: '第一页', next: '下一页', refresh: '刷新事件',
    loading: '正在加载事件…', failed: '无法加载此页事件。请刷新后重试。',
    truncated: '此页事件不完整。请刷新或缩短时间范围。',
    end: '此时间范围内没有更多事件。', empty: '此时间范围内没有事件。',
    brush: '选择时间范围', from: '所选范围起点', to: '所选范围终点',
    apply: '应用到仪表板', cancel: '取消', invalid: '无法应用此时间范围。',
  },
  de: {
    log: 'Ereignisprotokoll', time: 'Zeit', kind: 'Ereignistyp', source: 'Quelle',
    kinds: ['Beziehung hinzugefügt', 'Standort', 'Messung', 'Warnmeldung', 'Statusänderung', 'Befehl gesendet', 'Befehlsantwort'],
    selectDevice: 'Wählen Sie ein Gerät aus, um seine Ereignisse zu sehen.', unavailable: 'Der Ereignisverlauf ist in dieser Ansicht nicht verfügbar.',
    first: 'Erste Seite', next: 'Nächste Seite', refresh: 'Ereignisse aktualisieren',
    loading: 'Ereignisse werden geladen…', failed: 'Diese Ereignisseite konnte nicht geladen werden. Aktualisieren Sie die Ansicht.',
    truncated: 'Diese Ereignisseite ist unvollständig. Aktualisieren oder verkürzen Sie den Zeitraum.',
    end: 'Keine weiteren Ereignisse in diesem Zeitraum.', empty: 'Keine Ereignisse in diesem Zeitraum.',
    brush: 'Zeitraum auswählen', from: 'Beginn der Auswahl', to: 'Ende der Auswahl',
    apply: 'Auf Dashboard anwenden', cancel: 'Abbrechen', invalid: 'Dieser Zeitraum konnte nicht angewendet werden.',
  },
};

export function incidentStrings() {
  const language = viewerLocale()?.toLowerCase().split('-')[0];
  return language === 'es' ? STRINGS.es : language === 'zh' ? STRINGS['zh-CN'] : language === 'de' ? STRINGS.de : STRINGS.en;
}

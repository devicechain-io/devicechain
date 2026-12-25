// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { viewerLocale } from '@devicechain/widget-sdk';

const strings = {
  en: {
    alarmTitle: 'Alarm timeline', presenceTitle: 'Presence transitions', currentCycle: 'Latest cycle for each alarm. An alarm raised again keeps only its newest cycle, so earlier ones are not shown.',
    loading: 'Loading incident history…', bindDevice: 'Select a device to review its history.',
    unavailable: 'This data source does not provide incident history.', failed: 'Could not load incident history.',
    denied: 'You do not have permission to read this history.', truncated: 'This range holds more results than can be listed. Only the newest are shown.',
    noAlarms: 'No alarm\'s latest cycle overlaps this range. An alarm raised again keeps only its newest cycle, so an earlier cycle in this range may not be shown.', noTransitions: 'No connect or disconnect events in this range.',
    raised: 'Raised', acknowledged: 'Acknowledged', cleared: 'Cleared', carriedIn: 'Raised before this range',
    connected: 'Connected', disconnected: 'Disconnected',
  },
  es: {
    alarmTitle: 'Cronología de alarmas', presenceTitle: 'Transiciones de presencia', currentCycle: 'Último ciclo de cada alarma. Una alarma que se vuelve a activar conserva solo su ciclo más reciente, así que los anteriores no se muestran.',
    loading: 'Cargando el historial de incidentes…', bindDevice: 'Selecciona un dispositivo para revisar su historial.',
    unavailable: 'Esta fuente de datos no ofrece un historial de incidentes.', failed: 'No se pudo cargar el historial de incidentes.',
    denied: 'No tienes permiso para consultar este historial.', truncated: 'Este intervalo contiene más resultados de los que se pueden mostrar. Solo se muestran los más recientes.',
    noAlarms: 'Ningún último ciclo de alarma coincide con este intervalo. Una alarma que se vuelve a activar conserva solo su ciclo más reciente, así que puede que no se muestre un ciclo anterior de este intervalo.', noTransitions: 'No hay eventos de conexión ni de desconexión en este intervalo.',
    raised: 'Activada', acknowledged: 'Reconocida', cleared: 'Resuelta', carriedIn: 'Activada antes de este intervalo',
    connected: 'Conectado', disconnected: 'Desconectado',
  },
  'zh-CN': {
    alarmTitle: '告警时间线', presenceTitle: '连接状态变化', currentCycle: '每条告警的最新周期。告警再次触发后只保留其最新周期，因此不显示更早的周期。',
    loading: '正在加载事件历史记录…', bindDevice: '请选择设备以查看其历史记录。',
    unavailable: '此数据源不提供事件历史记录。', failed: '无法加载事件历史记录。',
    denied: '您没有权限查看此历史记录。', truncated: '此时间范围内的结果超出可列出的数量，仅显示最新的结果。',
    noAlarms: '没有告警的最新周期与此时间范围重叠。告警再次触发后只保留其最新周期，因此此时间范围内更早的周期可能不会显示。', noTransitions: '此时间范围内没有连接或断开事件。',
    raised: '触发', acknowledged: '已确认', cleared: '已清除', carriedIn: '在此时间范围之前触发',
    connected: '已连接', disconnected: '已断开',
  },
  de: {
    alarmTitle: 'Alarm-Zeitachse', presenceTitle: 'Verbindungswechsel', currentCycle: 'Letzter Zyklus je Alarm. Ein erneut ausgelöster Alarm behält nur seinen neuesten Zyklus, frühere werden nicht angezeigt.',
    loading: 'Vorfallsverlauf wird geladen…', bindDevice: 'Wählen Sie ein Gerät aus, um seinen Verlauf anzuzeigen.',
    unavailable: 'Diese Datenquelle stellt keinen Vorfallsverlauf bereit.', failed: 'Der Vorfallsverlauf konnte nicht geladen werden.',
    denied: 'Sie sind nicht berechtigt, diesen Verlauf anzuzeigen.', truncated: 'Dieser Zeitraum enthält mehr Ergebnisse, als aufgelistet werden können. Nur die neuesten werden angezeigt.',
    noAlarms: 'Kein letzter Alarmzyklus überschneidet sich mit diesem Zeitraum. Ein erneut ausgelöster Alarm behält nur seinen neuesten Zyklus, daher wird ein früherer Zyklus in diesem Zeitraum möglicherweise nicht angezeigt.', noTransitions: 'In diesem Zeitraum wurde keine Verbindung hergestellt oder getrennt.',
    raised: 'Ausgelöst', acknowledged: 'Quittiert', cleared: 'Aufgehoben', carriedIn: 'Vor diesem Zeitraum ausgelöst',
    connected: 'Verbunden', disconnected: 'Getrennt',
  },
};

export function historyStrings() {
  const language = viewerLocale()?.toLowerCase().split('-')[0];
  if (language === 'zh') return strings['zh-CN'];
  if (language === 'es' || language === 'de') return strings[language];
  return strings.en;
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The fixed words the process symbols render themselves: what each symbol is doing, in its own
// vocabulary (a valve is open, a breaker closed, a pump running). The widget packages carry no i18n
// runtime, so this is the one small per-language table (modelled on level-strings.ts); option labels
// are translated in the console's catalogs, not here.

import { viewerLocale } from '@devicechain/widget-sdk';

import type { ScadaState, ScadaSymbol } from './scada-model';
import { inLanguage, type ByLanguage } from './in-language';

export interface ScadaStrings {
  // The name of each symbol, for the accessible label.
  symbols: Record<ScadaSymbol, string>;
  // What the symbol is doing, per symbol.
  states: Record<ScadaSymbol, Record<ScadaState, string>>;
  // A pipe's flow, in words (the colour and the motion are never the only cue).
  forward: string;
  reverse: string;
  // "Pump: Running"
  label: (symbol: string, state: string) => string;
}

const SWITCH = (stopped: string, running: string, fault: string, unknown: string): Record<ScadaState, string> => ({ stopped, running, fault, unknown });

const ENERGY_EN = SWITCH('Stopped', 'Running', 'Fault', 'No data');
const ENERGY_ES = SWITCH('Inactivo', 'En funcionamiento', 'Falla', 'Sin datos');
const ENERGY_DE = SWITCH('Gestoppt', 'In Betrieb', 'Störung', 'Keine Daten');
const ENERGY_ZH_CN = SWITCH('已停止', '运行中', '故障', '暂无数据');
export const SCADA_STRINGS: ByLanguage<ScadaStrings> = {
  en: {
    symbols: {
      pump: 'Pump', valve: 'Valve', tank: 'Tank', motor: 'Motor', fan: 'Fan', pipe: 'Pipe', sensor: 'Sensor', breaker: 'Breaker', light: 'Light',
      'solar-panel': 'Solar panel', 'wind-turbine': 'Wind turbine', generator: 'Generator', transformer: 'Transformer', inverter: 'Inverter', grid: 'Grid', meter: 'Meter', 'heat-pump': 'Heat pump', filter: 'Filter',
    },
    states: {
      'solar-panel': ENERGY_EN,
      'wind-turbine': ENERGY_EN,
      generator: ENERGY_EN,
      transformer: ENERGY_EN,
      inverter: ENERGY_EN,
      grid: ENERGY_EN,
      meter: ENERGY_EN,
      'heat-pump': ENERGY_EN,
      filter: ENERGY_EN,
      pump: SWITCH('Stopped', 'Running', 'Fault', 'No data'),
      valve: SWITCH('Closed', 'Open', 'Fault', 'No data'),
      tank: SWITCH('Level', 'Level', 'Alarm', 'No data'),
      motor: SWITCH('Stopped', 'Running', 'Fault', 'No data'),
      fan: SWITCH('Stopped', 'Running', 'Fault', 'No data'),
      pipe: SWITCH('No flow', 'Flowing', 'Fault', 'No data'),
      sensor: SWITCH('Reading', 'Reading', 'Alarm', 'No data'),
      breaker: SWITCH('Open', 'Closed', 'Tripped', 'No data'),
      light: SWITCH('Off', 'On', 'Fault', 'No data'),
    },
    forward: 'forward',
    reverse: 'reverse',
    label: (symbol, state) => `${symbol}: ${state}`,
  },
  es: {
    symbols: {
      pump: 'Bomba', valve: 'Válvula', tank: 'Depósito', motor: 'Motor', fan: 'Ventilador', pipe: 'Tubería', sensor: 'Sensor', breaker: 'Interruptor', light: 'Luz',
      'solar-panel': 'Panel solar', 'wind-turbine': 'Aerogenerador', generator: 'Generador', transformer: 'Transformador', inverter: 'Inversor', grid: 'Red eléctrica', meter: 'Medidor', 'heat-pump': 'Bomba de calor', filter: 'Filtro',
    },
    states: {
      'solar-panel': ENERGY_ES,
      'wind-turbine': ENERGY_ES,
      generator: ENERGY_ES,
      transformer: ENERGY_ES,
      inverter: ENERGY_ES,
      grid: ENERGY_ES,
      meter: ENERGY_ES,
      'heat-pump': ENERGY_ES,
      filter: ENERGY_ES,
      pump: SWITCH('Detenida', 'En marcha', 'Falla', 'Sin datos'),
      valve: SWITCH('Cerrada', 'Abierta', 'Falla', 'Sin datos'),
      tank: SWITCH('Nivel', 'Nivel', 'Alarma', 'Sin datos'),
      motor: SWITCH('Detenido', 'En marcha', 'Falla', 'Sin datos'),
      fan: SWITCH('Detenido', 'En marcha', 'Falla', 'Sin datos'),
      pipe: SWITCH('Sin flujo', 'Con flujo', 'Falla', 'Sin datos'),
      sensor: SWITCH('Lectura', 'Lectura', 'Alarma', 'Sin datos'),
      breaker: SWITCH('Abierto', 'Cerrado', 'Disparado', 'Sin datos'),
      light: SWITCH('Apagada', 'Encendida', 'Falla', 'Sin datos'),
    },
    forward: 'directo',
    reverse: 'inverso',
    label: (symbol, state) => `${symbol}: ${state}`,
  },
  de: {
    symbols: {
      pump: 'Pumpe', valve: 'Ventil', tank: 'Tank', motor: 'Motor', fan: 'Lüfter', pipe: 'Rohr', sensor: 'Sensor', breaker: 'Leistungsschalter', light: 'Leuchte',
      'solar-panel': 'Solarmodul', 'wind-turbine': 'Windkraftanlage', generator: 'Generator', transformer: 'Transformator', inverter: 'Wechselrichter', grid: 'Netz', meter: 'Zähler', 'heat-pump': 'Wärmepumpe', filter: 'Filter',
    },
    states: {
      'solar-panel': ENERGY_DE,
      'wind-turbine': ENERGY_DE,
      generator: ENERGY_DE,
      transformer: ENERGY_DE,
      inverter: ENERGY_DE,
      grid: ENERGY_DE,
      meter: ENERGY_DE,
      'heat-pump': ENERGY_DE,
      filter: ENERGY_DE,
      pump: ENERGY_DE,
      valve: SWITCH('Geschlossen', 'Offen', 'Störung', 'Keine Daten'),
      tank: SWITCH('Füllstand', 'Füllstand', 'Alarm', 'Keine Daten'),
      motor: ENERGY_DE,
      fan: ENERGY_DE,
      pipe: SWITCH('Kein Durchfluss', 'Durchfluss', 'Störung', 'Keine Daten'),
      sensor: SWITCH('Misst', 'Misst', 'Alarm', 'Keine Daten'),
      breaker: SWITCH('Offen', 'Geschlossen', 'Ausgelöst', 'Keine Daten'),
      light: SWITCH('Aus', 'Ein', 'Störung', 'Keine Daten'),
    },
    forward: 'vorwärts',
    reverse: 'rückwärts',
    label: (symbol, state) => `${symbol}: ${state}`,
  },
  'zh-CN': {
    symbols: {
      pump: '泵', valve: '阀门', tank: '储罐', motor: '电机', fan: '风机', pipe: '管道', sensor: '传感器', breaker: '断路器', light: '指示灯',
      'solar-panel': '太阳能板', 'wind-turbine': '风力发电机', generator: '发电机', transformer: '变压器', inverter: '逆变器', grid: '电网', meter: '电表', 'heat-pump': '热泵', filter: '过滤器',
    },
    states: {
      'solar-panel': ENERGY_ZH_CN,
      'wind-turbine': ENERGY_ZH_CN,
      generator: ENERGY_ZH_CN,
      transformer: ENERGY_ZH_CN,
      inverter: ENERGY_ZH_CN,
      grid: ENERGY_ZH_CN,
      meter: ENERGY_ZH_CN,
      'heat-pump': ENERGY_ZH_CN,
      filter: ENERGY_ZH_CN,
      pump: SWITCH('已停止', '运行中', '故障', '暂无数据'), valve: SWITCH('已关闭', '已打开', '故障', '暂无数据'),
      tank: SWITCH('液位', '液位', '告警', '暂无数据'), motor: SWITCH('已停止', '运行中', '故障', '暂无数据'),
      fan: SWITCH('已停止', '运行中', '故障', '暂无数据'), pipe: SWITCH('无流量', '流动中', '故障', '暂无数据'),
      sensor: SWITCH('读数', '读数', '告警', '暂无数据'), breaker: SWITCH('已断开', '已闭合', '已跳闸', '暂无数据'),
      light: SWITCH('关', '开', '故障', '暂无数据'),
    }, forward: '正向', reverse: '反向', label: (symbol, state) => `${symbol}：${state}`,
  },
};

export function scadaStrings(locale: string | undefined = viewerLocale()): ScadaStrings {
  return inLanguage(SCADA_STRINGS, locale);
}

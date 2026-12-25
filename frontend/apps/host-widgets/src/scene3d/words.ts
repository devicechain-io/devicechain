// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { viewerLocale } from '@devicechain/widget-sdk';

const phrases = {
  tower: ['Research centre', 'Centro de investigación', 'Forschungszentrum', '研发中心'],
  pump: ['Cooling pump', 'Bomba de refrigeración', 'Kühlpumpe', '冷却泵'],
  rooms: ['Rooms', 'Salas', 'Räume', '房间'],
  parts: ['Components', 'Componentes', 'Bauteile', '部件'],
  floor: ['Floor', 'Planta', 'Etage', '楼层'],
  reset: ['Reset view', 'Restablecer vista', 'Ansicht zurücksetzen', '重置视图'],
  pause: ['Pause motion', 'Pausar movimiento', 'Bewegung anhalten', '暂停动画'],
  play: ['Resume motion', 'Reanudar movimiento', 'Bewegung fortsetzen', '恢复动画'],
  alarm: ['Alarm', 'Alarma', 'Alarm', '报警'],
  alarmsUnknown: ['Alarm status unknown', 'Estado de alarma desconocido', 'Alarmstatus unbekannt', '报警状态未知'],
  unknown: ['Unknown', 'Sin datos', 'Unbekannt', '未知'],
  fallback: ['3D unavailable', 'Vista 3D no disponible', '3D nicht verfügbar', '三维视图不可用'],
  time: ['Last report', 'Último informe', 'Letzte Meldung', '上次报告'],
  motor: ['Motor', 'Motor', 'Motor', '电机'],
  shaft: ['Drive shaft', 'Eje de transmisión', 'Antriebswelle', '传动轴'],
  bearing: ['Bearing', 'Cojinete', 'Lager', '轴承'],
  outlet: ['Discharge line', 'Tubería de salida', 'Druckleitung', '排水管'],
  tank: ['Buffer tank', 'Depósito', 'Pufferspeicher', '缓冲罐'],
  studio: ['Design studio', 'Estudio', 'Atelier', '设计室'],
  meeting: ['Meeting room', 'Sala de reuniones', 'Konferenzraum', '会议室'],
  office: ['East office', 'Oficina este', 'Büro Ost', '东办公室'],
  lab: ['Materials lab', 'Laboratorio', 'Werkstofflabor', '材料室'],
  control: ['Control room', 'Sala de control', 'Leitwarte', '控制室'],
  server: ['Server room', 'Sala de servidores', 'Serverraum', '机房'],
  lobby: ['Reception', 'Recepción', 'Empfang', '前台'],
  workshop: ['Workshop', 'Taller', 'Werkstatt', '车间'],
  store: ['Storage', 'Almacén', 'Lagerraum', '仓库'],
  band: ['Temperature', 'Temperatura', 'Temperatur', '温度'],
  spin: ['Speed', 'Velocidad', 'Drehzahl', '转速'],
  fill: ['Level', 'Nivel', 'Füllstand', '液位'],
  glow: ['Temperature', 'Temperatura', 'Temperatur', '温度'],
  pressure: ['Pressure', 'Presión', 'Druck', '压力'],
  sample: ['Sample data', 'Datos de ejemplo', 'Beispieldaten', '示例数据'],
  theme: ['Change theme', 'Cambiar tema', 'Farbschema wechseln', '切换主题'],
  scene: ['3D view', 'Vista 3D', '3D-Ansicht', '三维视图'],
  target: ['Selection slot', 'Ranura de selección', 'Auswahlplatz', '选择槽位'],
  more: ['More alarms', 'Más alarmas', 'Weitere Alarme', '更多报警'],
};

export function words(locale = viewerLocale()) {
  const index = ['en', 'es', 'de', 'zh'].indexOf(locale?.split('-')[0] ?? 'en');
  return (key: string) => phrases[key as keyof typeof phrases]?.[Math.max(0, index)] ?? key;
}

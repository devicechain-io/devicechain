// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The words of the building widget. They match those of the console's building pages.
import { viewerLocale } from '@devicechain/widget-sdk';
import { inLanguage, type ByLanguage } from './in-language';

type State = 'alarm' | 'warning' | 'reporting' | 'silent';
interface BuildingStrings {
  title: string;
  choose: string;
  offline: string;
  loading: string;
  /** The board shows a fixed time window. */
  held: (since?: string) => string;
  off: string;
  forbidden: string;
  unsupported: string;
  unavailable: string;
  failed: string;
  withheld: string;
  noReadingRight: string;
  noAlarmRight: string;
  alarmsFailed: string;
  alarmsPartial: string;
  crowdedFloor: (count: number) => string;
  crowded: (count: number) => string;
  floors: string;
  floor: (number: number) => string;
  floorAlarms: (count: number) => string;
  room: (number: number) => string;
  roomsApart: string;
  list: string;
  devices: (count: number) => string;
  state: Record<State, string>;
  notRead: string;
  readingsFailed: string;
  noReadings: string;
}

const STRINGS: ByLanguage<BuildingStrings> = {
  en: {
    title: 'Building',
    choose: 'Choose a building in the widget’s settings.',
    offline: 'A building is shown on the live dashboard only. This view reads no live data.',
    loading: 'Loading…',
    held: (since) => `Held${since ? ` since ${since}` : ''}: the readings and alarms do not change while a fixed time window is set. They are not those of that window.`,
    off: 'Buildings are not switched on for this installation.',
    forbidden: 'You cannot see buildings. This needs the right to read devices.',
    unsupported: 'This server is still being upgraded. Buildings are shown when the upgrade is finished.',
    unavailable: 'This building is not available. It may be gone, not published, or have no room you may see.',
    failed: 'The building could not be read. It is read again in a minute.',
    withheld: 'You see which room a device is in, but not where it stands. That needs the right to read installed positions.',
    noReadingRight: 'You cannot see readings. That needs the right to read device state.',
    noAlarmRight: 'You cannot see alarms. A device without an alarm mark may still have one.',
    alarmsFailed: 'The alarms could not be read. A device without an alarm mark may still have one.',
    alarmsPartial: 'There are too many active alarms to read them all. A device without an alarm mark may still have one.',
    crowdedFloor: (n) => `This floor has more than ${n} devices. Choose a room to see its readings.`,
    crowded: (n) => `This building has more than ${n} devices. You see the readings of the floor shown.`,
    floors: 'Floors',
    floor: (n) => `Floor ${n}`,
    floorAlarms: (n) => n === 1 ? '1 device with an alarm' : `${n} devices with an alarm`,
    room: (n) => `Room ${n}`,
    roomsApart: 'Each room is drawn by itself. Their order says nothing about where they are in the building.',
    list: 'Rooms and devices',
    devices: (n) => n === 1 ? '1 device' : `${n} devices`,
    state: { alarm: 'Alarm', warning: 'Warning', reporting: 'Reporting', silent: 'No reading' },
    notRead: 'Not read',
    readingsFailed: 'The readings could not be read. They are read again in a minute.',
    noReadings: 'This device has not sent a reading yet.',
  },
  es: {
    title: 'Edificio',
    choose: 'Elige un edificio en los ajustes del widget.',
    offline: 'El edificio solo se muestra en el panel en vivo. Esta vista no lee datos en vivo.',
    loading: 'Cargando…',
    held: (since) => `Datos retenidos${since ? ` desde ${since}` : ''}: las lecturas y las alarmas no cambian mientras haya una ventana de tiempo fija. No son las de esa ventana.`,
    off: 'Los edificios no están activados en esta instalación.',
    forbidden: 'No puedes ver edificios. Necesitas permiso para leer los dispositivos.',
    unsupported: 'Este servidor aún se está actualizando. Los edificios se mostrarán cuando termine la actualización.',
    unavailable: 'Este edificio no está disponible. Puede que ya no exista, que no esté publicado o que no tenga salas que puedas ver.',
    failed: 'No se pudo leer el edificio. Se intentará de nuevo en un minuto.',
    withheld: 'Ves en qué sala está cada dispositivo, pero no su lugar exacto. Para eso necesitas permiso para leer las posiciones de instalación.',
    noReadingRight: 'No puedes ver las lecturas. Necesitas permiso para leer el estado de los dispositivos.',
    noAlarmRight: 'No puedes ver las alarmas. Un dispositivo sin marca de alarma también puede tener una.',
    alarmsFailed: 'No se pudieron leer las alarmas. Un dispositivo sin marca de alarma también puede tener una.',
    alarmsPartial: 'Hay demasiadas alarmas activas para leerlas todas. Un dispositivo sin marca de alarma también puede tener una.',
    crowdedFloor: (n) => `Esta planta tiene más de ${n} dispositivos. Elige una sala para ver sus lecturas.`,
    crowded: (n) => `Este edificio tiene más de ${n} dispositivos. Ves las lecturas de la planta mostrada.`,
    floors: 'Plantas',
    floor: (n) => `Planta ${n}`,
    floorAlarms: (n) => n === 1 ? '1 dispositivo con alarma' : `${n} dispositivos con alarma`,
    room: (n) => `Sala ${n}`,
    roomsApart: 'Cada sala está dibujada por separado. El orden no indica dónde están en el edificio.',
    list: 'Salas y dispositivos',
    devices: (n) => n === 1 ? '1 dispositivo' : `${n} dispositivos`,
    state: { alarm: 'Alarma', warning: 'Aviso', reporting: 'Envía datos', silent: 'Sin lectura' },
    notRead: 'Sin leer',
    readingsFailed: 'No se pudieron leer las lecturas. Se intentará de nuevo en un minuto.',
    noReadings: 'Este dispositivo todavía no ha enviado ninguna lectura.',
  },
  de: {
    title: 'Gebäude',
    choose: 'Wählen Sie in den Einstellungen des Widgets ein Gebäude.',
    offline: 'Ein Gebäude wird nur auf dem Live-Dashboard gezeigt. Diese Ansicht liest keine Live-Daten.',
    loading: 'Wird geladen…',
    held: (since) => `Angehalten${since ? ` seit ${since}` : ''}: Messwerte und Alarme ändern sich nicht, solange ein fester Zeitraum eingestellt ist. Sie stammen nicht aus diesem Zeitraum.`,
    off: 'Gebäude sind in dieser Installation nicht eingeschaltet.',
    forbidden: 'Sie können keine Gebäude sehen. Dafür brauchen Sie das Recht, Geräte zu lesen.',
    unsupported: 'Dieser Server wird noch aktualisiert. Gebäude werden gezeigt, sobald die Aktualisierung fertig ist.',
    unavailable: 'Dieses Gebäude ist nicht verfügbar. Vielleicht gibt es das Gebäude nicht mehr, es ist nicht veröffentlicht, oder es hat keinen Raum, den Sie sehen dürfen.',
    failed: 'Das Gebäude konnte nicht gelesen werden. In einer Minute wird es erneut versucht.',
    withheld: 'Sie sehen, in welchem Raum ein Gerät ist, aber nicht seine genaue Stelle. Dafür brauchen Sie das Recht, Einbaupositionen zu lesen.',
    noReadingRight: 'Sie können keine Messwerte sehen. Dafür brauchen Sie das Recht, den Gerätezustand zu lesen.',
    noAlarmRight: 'Sie können keine Alarme sehen. Auch ein Gerät ohne Alarmzeichen kann einen Alarm haben.',
    alarmsFailed: 'Die Alarme konnten nicht gelesen werden. Auch ein Gerät ohne Alarmzeichen kann einen Alarm haben.',
    alarmsPartial: 'Es gibt zu viele aktive Alarme, um alle zu lesen. Auch ein Gerät ohne Alarmzeichen kann einen Alarm haben.',
    crowdedFloor: (n) => `Auf diesem Stockwerk sind mehr als ${n} Geräte. Wählen Sie einen Raum, um seine Messwerte zu sehen.`,
    crowded: (n) => `In diesem Gebäude sind mehr als ${n} Geräte. Sie sehen die Messwerte des angezeigten Stockwerks.`,
    floors: 'Stockwerke',
    floor: (n) => `Etage ${n}`,
    floorAlarms: (n) => n === 1 ? '1 Gerät mit Alarm' : `${n} Geräte mit Alarm`,
    room: (n) => `Raum ${n}`,
    roomsApart: 'Jeder Raum ist für sich gezeichnet. Die Reihenfolge sagt nichts darüber, wo die Räume im Gebäude liegen.',
    list: 'Räume und Geräte',
    devices: (n) => n === 1 ? '1 Gerät' : `${n} Geräte`,
    state: { alarm: 'Alarm', warning: 'Warnung', reporting: 'Sendet', silent: 'Kein Messwert' },
    notRead: 'Nicht gelesen',
    readingsFailed: 'Die Messwerte konnten nicht gelesen werden. In einer Minute wird es erneut versucht.',
    noReadings: 'Dieses Gerät hat noch keinen Messwert gesendet.',
  },
  'zh-CN': {
    title: '建筑',
    choose: '请在组件设置中选择一栋建筑。',
    offline: '建筑仅在实时仪表板中显示。此视图不读取实时数据。',
    loading: '正在加载…',
    held: (since) => `${since ? `自 ${since} 起` : ''}已保持不变：设置固定时间窗口期间，读数和告警不会更新，它们也不是该时间窗口内的数据。`,
    off: '此安装未启用建筑功能。',
    forbidden: '你无法查看建筑。这需要读取设备的权限。',
    unsupported: '此服务器仍在升级。升级完成后即可显示建筑。',
    unavailable: '此建筑不可用。它可能已被删除、尚未发布，或没有你可以查看的房间。',
    failed: '无法读取此建筑。一分钟后会重试。',
    withheld: '你可以看到设备所在的房间，但看不到其确切位置。这需要读取安装位置的权限。',
    noReadingRight: '你无法查看读数。这需要读取设备状态的权限。',
    noAlarmRight: '你无法查看告警。没有告警标记的设备也可能有告警。',
    alarmsFailed: '无法读取告警。没有告警标记的设备也可能有告警。',
    alarmsPartial: '活动告警过多，无法全部读取。没有告警标记的设备也可能有告警。',
    crowdedFloor: (n) => `此楼层的设备超过 ${n} 台。选择一个房间以查看其读数。`,
    crowded: (n) => `此建筑有超过 ${n} 台设备。这里显示当前楼层的读数。`,
    floors: '楼层',
    floor: (n) => `第 ${n} 层`,
    floorAlarms: (n) => `${n} 台设备有告警`,
    room: (n) => `房间 ${n}`,
    roomsApart: '每个房间单独绘制，排列顺序不代表它们在建筑中的位置。',
    list: '房间和设备',
    devices: (n) => `${n} 台设备`,
    state: { alarm: '告警', warning: '警告', reporting: '有数据', silent: '无读数' },
    notRead: '未读取',
    readingsFailed: '无法读取读数。一分钟后会重试。',
    noReadings: '此设备尚未发送任何读数。',
  },
};

export const buildingStrings = (locale: string | undefined = viewerLocale()): BuildingStrings => inLanguage(STRINGS, locale);

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One saved board with a building widget, and a server that answers for two customers of that building.
// The browser tests of the console and of /dash read it, so both open the same board.

const ROOMS: Record<string, [string, [number, number][], [string, string, number, number][]]> = {
  plant: ['Plant room', [[0, 0], [21, 0], [21, 12], [0, 12]], [['tank-1', 'Buffer tank', 3, 6], ['pump-1', 'Pump 1', 9, 8.6], ['pump-2', 'Pump 2', 9, 3.4], ['fan-1', 'Air handler', 18.4, 6]]],
  store: ['Cold store', [[0, 0], [15, 0], [15, 8], [0, 8]], [['cold-1', 'Cold store temperature', 7, 4]]],
  lab: ['Laboratory', [[0, 0], [9, 0], [9, 5], [14, 5], [14, 11], [0, 11]], [['hood-1', 'Fume hood', 4, 8], ['temp-1', 'Laboratory temperature', 11, 8]]],
};
const READINGS: Record<string, [string, number][]> = {
  'tank-1': [['level', 72]], 'pump-1': [['flow', 3.2], ['speed', 1450]], 'pump-2': [['speed', 0]], 'cold-1': [['temperature', 9.6]], 'hood-1': [['flow', 410]], 'temp-1': [['temperature', 21.4]],
};
const ALARMS = [['cold-1', 'CRITICAL', 'too-warm', 'temperature'], ['pump-2', 'WARNING', 'stopped', 'speed']];
/** The floors each customer may see, bottom first. */
const SEES: Record<string, string[][]> = { harbor: [['plant', 'store'], ['store']], quayside: [['lab']] };

export const BUILDING_BOARD = JSON.stringify({
  schemaVersion: 2, title: 'Building overview', canvas: { grid: { columns: 12 } },
  widgets: [{ id: 'house', type: 'building', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 12, rows: 7 }, sm: { mode: 'grid', col: 0, row: 0, cols: 12, rows: 18 } }, options: { title: 'Building', buildingToken: 'juniper-house' } }],
});

export function buildingAnswer(query: string, variables: any, customer: string): object | undefined {
  const mine = SEES[customer].flat();
  const named = (names: [string, string][]) => variables.tokens.map((token: string) => ({ token, name: names.find(([key]) => key === token)?.[1] ?? null }));
  switch (/query (\w+)/.exec(query)?.[1]) {
    case 'DashboardBuildingView': return { buildingView: { name: 'Juniper House', positionWithheld: false, floors: SEES[customer].map((keys, floor) => ({
      number: floor + 1,
      rooms: keys.map((key) => ({ key: `${floor}-${key}`, areaToken: floor === 0 ? key : null, outline: ROOMS[key][1].map(([x, y]) => ({ x, y })), devices: floor === 0 ? ROOMS[key][2].map(([token, , x, y]) => ({ token, position: { x, y, z: 1 } })) : [] })),
    })) } };
    case 'DashboardAreaNames': return { areasByToken: named(Object.entries(ROOMS).map(([key, [name]]) => [key, name])) };
    case 'DashboardDeviceNames': return { devicesByToken: named(Object.values(ROOMS).flatMap(([, , devices]) => devices.map(([token, name]): [string, string] => [token, name]))) };
    case 'DashboardLatestMeasurements': return { latestMeasurements: (READINGS[variables.deviceToken] ?? []).map(([name, value]) => ({ id: name, deviceToken: variables.deviceToken, name, value, textValue: null, occurredTime: '2026-12-29T08:05:00Z', classifier: null })) };
    case 'DashboardAlarms': {
      const results = ALARMS.filter(([device]) => mine.some((key) => ROOMS[key][2].some(([token]) => token === device))).map(([device, severity, alarmKey, metricKey]) => ({
        token: `${device}-alarm`, originatorType: 'device', originatorToken: device, alarmKey, alarmName: null, metricKey, severity, state: 'ACTIVE', acknowledged: false, raisedTime: '2026-12-29T08:00:00Z', clearedTime: null, acknowledgedTime: null, acknowledgedBy: null, lastValue: 1,
      }));
      return { alarms: { results, pagination: { totalRecords: results.length } } };
    }
  }
  return undefined;
}

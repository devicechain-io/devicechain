// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The colours of the theme, as numbers for the scene. A tenant can set its own primary colour, so they
// are read from the page and never written down here.
export type Rgb = readonly [number, number, number];

const mixed = (a: Rgb, b: Rgb, part: number): Rgb => [0, 1, 2].map((i) => a[i] + (b[i] - a[i]) * part) as unknown as Rgb;

/** Lets the browser work out a colour, whatever way it is written. */
function reader(element: Element): (variable: string) => Rgb {
  const style = getComputedStyle(element);
  const pen = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
  return (variable) => {
    if (!pen) return [0.5, 0.5, 0.5];
    pen.fillStyle = `hsl(${style.getPropertyValue(variable).trim()})`;
    pen.fillRect(0, 0, 1, 1);
    const [r, g, b] = pen.getImageData(0, 0, 1, 1).data;
    return [r / 255, g / 255, b / 255];
  };
}

export type Palette = ReturnType<typeof paletteOf>;

export function paletteOf(element: Element, dark: boolean) {
  const of = reader(element);
  const [card, ink, primary, alarm, warning] = ['--card', '--foreground', '--primary', '--destructive-fill', '--warning-fill'].map(of);
  const room = mixed(card, ink, dark ? 0.16 : 0.035);
  return {
    card, primary, room,
    other: mixed(card, ink, dark ? 0.1 : 0.075),
    wall: mixed(card, ink, dark ? 0.42 : 0.32),
    chosen: mixed(room, primary, 0.42),
    alarm: mixed(room, alarm, 0.5),
    chosenAlarm: mixed(room, alarm, 0.8),
    warning: mixed(room, warning, 0.35),
    quiet: mixed(card, ink, 0.55),
    steel: mixed(card, ink, dark ? 0.62 : 0.5),
    chosenSteel: mixed(mixed(card, ink, 0.5), primary, 0.6),
    ink,
    alarmMark: alarm,
    warningMark: warning,
  };
}

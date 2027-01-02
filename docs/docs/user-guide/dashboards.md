---
title: Dashboards
sidebar_position: 8
---

import YouTubeLite from '@site/src/components/YouTubeLite';
import GuideShot from '@site/src/components/GuideShot';

# Dashboards

A dashboard arranges live widgets (charts, gauges, cards, alarm tables, command buttons, maps) on
one page. Dashboards belong to the tenant, and each one is versioned: you edit a draft, then publish
it as the version everyone else sees.

This chapter is for people who build and maintain dashboards. It covers the dashboard list,
creating a dashboard from scratch, from a template or from an exported file, viewing it, editing it
on the canvas, configuring widgets, previewing with synthetic data, exporting, and publishing and
rolling back versions. The screenshots use a test tenant whose *Widget Lab* dashboard holds one of
every built-in widget. For how dashboards work underneath, see [Dashboards](/concepts/dashboards).

**See dashboards in use.** In just over a minute, a campus finds out which building ran water all night: from the overview, to one building, to a shared link on a phone, to a screen that keeps watch. Recorded on v2.0 with sample data, in English with English captions. The boards in it were made for the video.

<YouTubeLite id="9wvRsSUYx3s" title="Where did the water go? Dashboards in DeviceChain 2.0" />

**Building one?** This older video follows this page: it builds a dashboard on the canvas, binds widgets to slots, and opens the result in the viewer-only /dash app. It was recorded against v1.1, has English audio, with English and Spanish captions, and has chapters.

<YouTubeLite id="nCxsli5rwzI" title="Build IoT dashboards in DeviceChain: canvas, slots, widgets, /dash" />

:::note Who can do what
You need `dashboard:read` to open a dashboard. If your access is limited to customers or device groups,
you can open only published dashboards shared with them. To create, edit, publish or delete a dashboard,
you need tenant-wide `dashboard:write`. Without write access, you see only the published version.
If a dashboard has never been published, you are told to ask an author to publish it.
:::

## The dashboard list

Choose **Monitor → Dashboards** in the sidebar.

<GuideShot id="dashboards-list" alt="The Dashboards page with Import dashboard and New dashboard buttons. Two dashboards are listed, Widget Lab — Stress and Widget Lab, each with a description, an updated time, and Share, Clone and Delete actions." />

Each row shows the dashboard's name, description and when it was last updated. Select a row to open
it. **Share** decides who can open it, **Clone** makes a copy under a new ID, and **Delete**
removes the dashboard after you confirm. Deleting cannot be undone.

## Creating a dashboard

**New dashboard** opens a gallery with previews, descriptions and the devices each starter uses.

<GuideShot id="dashboards-new" alt="The New dashboard gallery shows starter layouts with sample data and a Start with a blank dashboard button." />

Creating a draft needs tenant-wide `dashboard:write`.

- **From scratch.** Choose **Start with a blank dashboard**. Enter a unique ID, the dashboard's
  permanent ID. A name and description are optional. Choose **Create dashboard** to open it.
- **From a template.** Pick a starter to open the import review. You can bind your own devices there
  or create the draft first and bind them later. Previews show sample data.

If your device reports different measurement keys or units, change the widget settings in the editor.

| Starter | Device and measurement keys |
| --- | --- |
| Fleet overview | One featured device with `temperature` (°C) and optional location. |
| Device detail | One device with `temperature` (°C), `humidity` (%) and optional location. |
| Alarms board | Uses tenant alarms. No device binding is required. |
| Smart building | One room thermostat with `temperature` and `setpoint` (°C), and `humidity` (%). |
| Energy | One electricity meter with `power_kw` (kW), cumulative `energy_kwh` (kWh) and `voltage` (V). |
| Cold chain | One cold-storage logger with `temperature` (°C) and `battery` (%). The board shows active alarms for that device. |
| Indoor air quality | One monitor with `co2` (ppm), `pm25` (µg/m³) and `humidity` (%). |
| Operations wallboard | Two devices whose connectivity you want to watch. Alarm widgets show tenant alarms. |

## Creating a dashboard from a device type {#from-a-device-type}

On a device type's **Profile** tab, **Create dashboard** builds a starting board from what the
profile declares, so you reach a useful board in a minute instead of placing widgets one by one. The
button needs the dashboard write permission and is not offered to a member limited to part of the
tenant.

1. Choose **Create dashboard**. The drawer reads the profile and shows a **Layout preview**.
2. Give the board a name and an ID. Beneath the preview, the notes say how many cards, charts and
   buttons it will have and anything that was left out.
3. Choose **Create draft and open editor**. The board is created as a draft, never published, and
   opens in the editor.

The board uses only the widgets you can already add by hand:

- a **device selector**, with the slot set to a device of this type when one exists. The selector
  lists the tenant's devices, not only this type's, so pick a device of the type you built the board
  for. A note beside the selector on the board says so;
- a **latest-value card** for each declared measurement, in the profile's order, with its unit.
  A calculated metric gets a card too, marked **Calculated** in its title, and reads like any other;
- a **chart** of the first few numeric measurements, and an **alarm table** for the selected device;
- a **command button** for each declared command that is safe to send from a board. Commands
  declared disruptive or destructive, or whose impact is unknown, get no button; a note on the board
  says how many were left out.

A profile can declare dozens of measurements. The board shows the first twelve as cards and a note on
the board says how many were left out; add the rest in the editor. A profile that declares no
measurements is refused with an explanation, because there is nothing to build from.

The drawer reads the profile's active published version, which is what the platform checks readings
and commands against, whether or not the type has devices yet. Only a profile that was never
published is read from its draft, and the drawer says so; a measurement the draft names is not
accepted until the profile is published. Profiles do not declare severity bands, so the cards carry
none; add them in the editor.

## Importing a dashboard

**Import dashboard** creates a new dashboard from JSON exported from another dashboard or another
tenant.

<GuideShot id="dashboards-import" alt="The Import dashboard drawer. It explains that the new dashboard is saved as a draft under a new ID, and that nothing is overwritten or published. It has a Dashboard JSON text box, a hint that the dashboard can be up to 1 MiB not counting indentation, and Choose file and Review buttons." />

1. Paste the JSON into **Dashboard JSON**, or use **Choose file** to load a `.json` file.
2. Choose **Review**. The console checks the definition and lists anything you should look at
   before it is saved:
   - **Bindings to review**: slots that are not bound yet, or that name a device, customer, area or
     asset that does not exist in this tenant. Pick one from this tenant for each, or leave the picker
     at *Leave unbound* and bind it later.
   - widgets this console cannot show, which are kept as placeholders and block publishing until
     they are installed or removed;
   - widget options to fix;
   - external sites the dashboard loads images or map tiles from.
3. Give the new dashboard an ID and choose **Create draft**.

An import never overwrites an existing dashboard, and it is never published for you. **Clone** and
the templates use the same review.

## Viewing a dashboard

Opening a dashboard shows it with live data.

<GuideShot id="dashboard-view" alt="The Widget Lab dashboard in view mode. The header has the time ranges 15m, 1h (selected), 6h, 24h and 7d, Custom range, a Pause button, a Live indicator, a preview width picker reading Container, and Preview, Export, History, Share, Edit and Delete buttons. Widgets include a title label, a latest-value card and a gauge for temperature on wl-sensor-01, an Active alarms count for Zone 1, an image, a Temperature and humidity chart marked 15m, and a Latest values table listing battery, humidity, pressure and temperature." />

Along the top:

- **15m**, **1h**, **6h**, **24h** and **7d** set the time range the charts draw, and **Pause**
  freezes the dashboard. They work as they do in the /dash viewer; see
  [Time range and pause](/user-guide/viewing-dashboards-in-dash#time-range-and-pause).
  **Custom range** shows a fixed from-to window instead; see
  [Custom range](/user-guide/viewing-dashboards-in-dash#custom-range).
- **Live** shows that the dashboard's live connection is up; a device that is merely quiet does not
  change it. If the connection drops it reads **Reconnecting**, then **Offline** once it has been
  down for 20 seconds, or straight away if the browser itself goes offline. The widgets pick up again
  on their own when the connection returns.
- **Preview** swaps live data for generated data (see [Previewing with synthetic data](#previewing-with-synthetic-data)).
- **Export** copies or downloads the dashboard (see [Exporting](#exporting)).
- **History** opens the version history (see [Versions](#versions)).
- **Share** decides who can open the dashboard.
- The width list, **Container** at first, shows the dashboard as it looks on a narrower screen.
- **Edit** switches to the editor.
- **Delete** removes the dashboard.

Widgets that carry actions, such as acknowledging an alarm or sending a command, work here too. The
platform checks each action against your own permissions.

### Choosing a device, and sharing a link {#sharing-a-link}

Where a board has a slot that widgets follow (a **Target slot** on a map, a fleet table or an alarm
table, or an entity selector), choosing a device re-points the widgets bound to that slot. On a map,
click a marker, or tab to it and press Enter, to choose that device; set the map's **Target slot**
in the editor to turn this on. Without one, a marker is only a mark.

The address in your browser always reproduces what you are looking at. Choosing a device adds
`bind.<slot>=<device token>` to it, for example:

```text
/dashboards/pump-station?bind.machine=hauler-7
```

Copy the address and send it, and whoever opens it sees the board with that device chosen. The
`<slot>` is the slot's name as it appears in the editor, and the value is the device's ID. Several
slots can be set in one link by repeating the parameter.

A link is checked with the permissions of the person who opens it, never those of the person who
sent it. If the device does not exist, or exists but is outside what you are allowed to see, the
page says so instead of showing the board, and offers **Open the board without it**, which opens
the board on its own default device. Both cases read the same on purpose: the platform does not
confirm that a device you may not see exists. A link that names a slot the board does not have, or
something that is not a device ID, is refused the same way. So is a link that names the same
slot twice, and one that names a slot whose device follows another slot, since the board would show the device it derives rather than the one in the link. If the check
itself could not be completed, for example because the connection dropped, you can **Try again**.

Choosing a device replaces the address rather than adding a history entry, so **Back** leaves the
board instead of stepping through every device you clicked. The same link works in the /dash viewer;
see [Linking to a board with a device chosen](/user-guide/viewing-dashboards-in-dash#linking-to-a-device).

### What the widgets look like

The test tenant's *Widget Lab* dashboard holds one of every built-in widget. Further down the page:

<GuideShot id="dashboard-gauges" alt="Indicator widgets on wl-sensor-01: a linear gauge and a thermometer for temperature, with their threshold bands marked along the scale, a Tank level gauge filled to its humidity percentage, a Battery icon with its charge, a Status light, Signal bars, a Powered light, and below them a compass and two progress rings." />

The linear and level gauges, battery, status light, signal bars, compass and progress ring each show
one measurement of one device. Thresholds mark their bands along the scale, as on the linear gauge
and the thermometer above, and a reading in any band but the normal one takes that band's color.

<GuideShot id="dashboard-stat-cards" alt="Eight stat cards for wl-sensor-01: Average temperature, Peak temperature (in red), Lowest temperature and Readings, each labeled with its statistic and 1h; then Humidity total, Latest temperature showing its reading labeled Latest with how long ago it arrived, Average, last 5 min labeled Average · 5m, and Peak (smallest)." />

A stat card shows one figure over the dashboard's time range, labeled with the statistic and the
span it covers, such as *Maximum · 1h*. A card with its own **Time span** keeps it, like *Average,
last 5 min* above. Turn on **Show trend** and the card draws the measurement's trend over the
same span under the figure, so "is it rising?" is answered on the card itself. The line is always
the neutral color, whatever band the figure is in, and it is left out when the card is too small
to keep the figure readable.

With **Previous-period change** enabled, choose **Lower is better** under **Previous-period change color** for readings such as energy or water consumption. Choose **Neutral** to keep the arrows and values in the normal text color. The default, **Higher is better**, colors increases green and decreases red.

The **Fleet total** widget (in the Telemetry group) totals a whole fleet. Pick a device group, a
device type or a customer, set the measurement and a statistic (sum, average, minimum, maximum, or
the number of devices reporting), and the card shows the latest reading of every device in that
target **that the viewer may see**, added up, in the unit the platform reports it in (a count has
none, and the card has no unit setting of its own). Two viewers of one board can therefore see
different totals, and each card says what it covers once: *48 devices* when every visible device
contributes, and *48 of 50 devices, 2 stale* as soon as some do not (a reading older than the
card's **Maximum reading age**, or no numeric reading at all). The card also shows when the platform
calculated the result. The text wraps and can be scrolled in a small card. When no device contributes the card says *No data*,
never 0. If the platform refuses the total (more than 20,000 visible devices, devices that report the
measurement in different units, no access) the card says why and shows no number; if only a refresh
fails, the card keeps the previous result and its calculation time, and explains why the refresh failed. A fleet total
reads once a minute, at most one at a time for your organization, and not while its tab is hidden or the
board is paused. It shows the latest readings, so on a board with a fixed past window it carries a
*current state* badge. It has no trend, period comparison or link to one device, a viewer on an older
release shows it as an unsupported widget, and a board holding one cannot be published as a public link.

A viewer needs `state:read` and `device:read` to load a fleet total. See [Fleet latest readings](../reference/graphql-api.md#fleet-latest-readings) for the API fields and refusal codes.

A **fleet heat map** shows how one measurement moved across many devices: one row per device, one
column per time bucket, and a stronger color for a higher value. Choose a device, an anchor, or a
device group, device type or customer, then set the measurement and the bucket statistic. The columns
cover the board's time range, up to 31 days, and the text above the map names the bucket width. The
colors run from the lowest to the highest value shown, or between the **Min** and **Max** you set, and
the ends are printed beside the scale. An outlined cell means the device sent no reading in that
bucket. Point at a cell, tap it, or use the arrow keys to read its device, time and value.

The map shows 20 devices in name order unless you change **Max rows** (at most 50), and says how many
there are when it leaves some out. Each row is a separate history read, so more rows load more slowly.
A device whose history cannot be read says so in its own row. If a refresh fails, the map keeps the
last values and says when they were read. A viewer needs `event:read` and `device:read`. A member
limited to some customers cannot read a device group, so the map tells them they have no access;
use an anchor or a customer for them. A public link cannot show a fleet heat map, and a viewer on an older release shows it as an
unsupported widget.

<GuideShot id="dashboards-fleet-heat-map" alt="The Water by building, through the day fleet heat map for Alderbank Campus: one row for each of eight buildings and one column a minute, with a color scale in litres per hour. Three busy periods show as stronger columns across all the rows, with quiet stretches between them." />

A **correlation chart** plots one measurement against another, such as flow against pressure. Set the
two measurements in the widget's settings, or select exactly two on the data source: the first is
horizontal, the second vertical. The text under the chart always says how the two values of a point
belong together:

- With one device, each point is a time bucket within the board's time range, and its two values are
  the averages of both measurements in that bucket. A bucket with only one of the two has no point,
  and the chart counts them.
- With an anchor, a device group, a device type or a customer, each point is a device and its values
  are the latest reading of each measurement within the time range. The chart states the longest time
  between the two readings of a device, and counts the devices that lack one. It shows 50 devices in name
  order unless you change **Max devices** (at most 100).

Point at a dot, tap it, or use the arrow keys to read it, or choose **Show as table**. The chart draws
no trend line and calculates no correlation figure. The access rules, public links and older viewers work
as for the fleet heat map; for several devices the viewer also needs `state:read`.

<GuideShot id="dashboard-bar-pie" alt="Two bar charts of wl-sensor-01's latest temperature, humidity and battery: Latest readings with vertical bars in the data source's order, and Largest first with horizontal bars sorted largest first. Below them, two pie charts of the same readings." />

Bar and pie charts compare a device's latest readings. A bar chart can instead compare one
measurement across the devices of a group (see **One bar per** below). It draws columns in a wide
widget and rows in a tall one.

Time-series legends sit above the axis labels, wrap when needed, and use different line patterns as well as color for longer series lists. A comparison chart shows the bucket size and period ranges on one line. Hover for the full dates and times.

Widget subtitles, alarm tables and comparison legends use display names when the source supplies them. Their tooltips include the original ID or key. Alarm values show a unit when the source supplies one. A fleet count with no devices in an attention band shows a neutral count such as *0 of 8*.

<GuideShot id="dashboard-fleet-table" alt="The Sensors in the zone fleet table for Zone 1: one row per device (wl-sensor-01 and wl-sensor-03) with Temperature (C), sorted by that column, Humidity (%) and Battery (%), each value with its age. Below it, a smaller fleet table and a Temperature by sensor bar chart." />

The fleet table shows one row per device of a group and one column per measurement. Click a column
heading to sort by it. Its settings are described under [Configuring a widget](#configuring-a-widget).

A fleet count card puts a number above that table: how many of a group's devices need attention
(*3 of 21*), or simply how many devices the group holds. Its settings are described under
[Configuring a widget](#configuring-a-widget).

Two widgets answer the first question about a fleet, whether it is connected. A device status card
shows one device as *Online* or *Offline* with the time it was last seen, and an online doughnut
rings a group by how many of its devices are online, offline or have no status yet. They read the
platform's device status, not the devices' readings.

A history table lists one device's stored history as rows: a row per time bucket over the dashboard's
time range, a column per measurement. Every figure is the **average** of the readings in that bucket,
not a reading, and the table says so under the rows (*avg per 5m*); the time is the start of the
bucket. Use it to read the numbers behind a chart. Its settings are described under
[Configuring a widget](#configuring-a-widget).

A **flow diagram** shows where a total went over the board's time range: a site's water main and the buildings
behind it, or a feeder and its machines. You list the meters in the widget's settings, up to 24 of them in at
most 4 levels. Each entry has a name, a device token, a measurement and, under **Part of**, the name of the
entry it belongs to; an entry with nothing there is a source. All entries must share one unit. Say for each
entry what its readings are:

- **Amounts to add up**: every reading is an amount used since the one before, and the diagram adds them.
- **A rate per hour**, such as L/h or kW: each average counts until the next reading. Set the unit to
  the amount, L or kWh.
- **A running total**, a counter that only rises: the last value less the first. If the counter goes
  down in the range, it was reset or replaced, and the diagram says its total is not known. It compares
  each time bucket with the one before, so it can miss a reset inside a single bucket, above all the first
  one of the range. The total is then wrong.

The thickness of a flow is its amount, at one scale for the whole diagram. **What the parts do not explain is a
flow of its own**, hatched and called *Unaccounted*, with its amount and share. When a part has no readings or
only some, that flow is called *Unaccounted or not measured*, the part has a dashed outline, and the text under
the diagram says how much of the time range its readings cover. A silence of more than twice the meter's usual
interval counts as time without readings, and nothing is added for it. If the parts add up to more than their
parent measured, the diagram says by how much; it never scales a figure to make them fit.

**Show as table** lists every entry with its amount, its share of its parent and the time its readings cover.
Each entry costs one history read. The entries name their devices, so a slot does not re-point them. A public
link cannot show a flow diagram, and a viewer on an older release shows it as an unsupported widget.

<GuideShot id="dashboards-flow-diagram" alt="The Where the water went flow diagram: the Water main divides into eight buildings, each with its litres and its share, the Pool the widest, and a hatched Unaccounted flow for what no building meter explains. Below are a hint for reading a flow and a Show as table button." />

A board can put these together. This one follows a campus's water, from the main meter to each building:

<GuideShot id="dashboards-campus-water" alt="A campus water board in full page: a picture of the campus with each building's flow rate, the water supplied in one campus day against the previous one, a chart of water by building, a table of the buildings sorted by flow, the Where the water went flow diagram and the heat map of water by building through the day." />

A map can play back the trip of one device. Turn on **Trip playback** for a map that is bound to one
device, and the map draws the path that device took over the board's time range, up to 31 days. A control
under the map plays the path from start to end in about 30 seconds, or four times as fast, and the slider
moves to any moment of it. The marker stands only on positions the device reported, never between two, and
the text beside the slider gives the time of that position and the speed when the device sent one. The
line is broken where the device was silent for longer than ten minutes and for much longer than its
usual interval. The map shows up to 5,000 positions, the newest ones, and says from when the path is shown
when there are more. On a live board the marker stays at the current position until you move along the path;
drag the slider or press **Play** to look back. A marker in the past has no status colour and no measurement
label, because those describe the present. A map bound to several devices says that playback needs one
device and shows their current positions. A viewer on an older release shows the map without the path, and a
public link cannot show a map.

<GuideShot id="dashboards-trip-playback" alt="The Route map of the haul truck sp-hauler-01 with trip playback: the path along the haul road drawn as a closed loop with a marker on it, and under the map a Play button, a Speed 1× button, a time slider, and the time and speed at the marker." />

A **Building** widget (Preview) shows the rooms of a [building plan](./buildings.md) with their devices,
readings and alarms. Each viewer sees only the rooms and devices they may see. It shows the current state, and
a dashboard that holds one cannot get a public link. A viewer on an older release shows it as an unsupported
widget. See [A building on a dashboard](./buildings.md#dashboard) for its settings and the rights a viewer needs.

### Fleet history (Preview) {#fleet-history}

**Current membership applies to the whole range. Results can change on refresh.**
If you add a meter today, its readings from yesterday can enter yesterday’s total.
Late or corrected readings can also change earlier points. Check the calculation time below the chart.

On a signed-in dashboard, add **Fleet history**. Choose a static group or a dynamic group
with a published selector, the exact numeric measurement name and unit, and a statistic.
Choose an interval of 1, 5, 15 or 60 minutes and a maximum reading age of 1–900 seconds.
Use up to 120 completed intervals within the last 24 hours.

At each UTC endpoint each device contributes its latest reading younger than the maximum age.
**Count** counts contributing devices. A diamond marks partial coverage, even for a sum.
For example, 487 kW from 97 of 100 meters leaves two stale and one missing if two readings
expired and one meter had no verifiable reading in the scan. Hover for coverage.
A gap means no device contributed.

Preview is off by default. After all pods and viewers reach v2.4, enable
`fleetHistoryPreview.enabled` in a separate upgrade and list tenants in `fleetHistoryPreview.tenants`.
Viewers need a human session with tenant-wide `device:read` and `event:read`.
Public links cannot carry this chart. Older viewers show an unsupported widget.

A read allows 1,000 devices, 120,000 device-points and 250,000 candidate readings.
If it exceeds a limit or the five-second budget, try a shorter range.
One history calculation runs per tenant at a time. If two dashboards compete,
the chart retries briefly. Allow at least a minute between refreshes.

### Time-series styles and comparisons {#time-series-styles}

With dashboard edit access, set the time-series **Chart style** to **Bar** or **Area** to plot stored buckets for one device grouped by measurement. **Compare with** overlays the same bucket statistic from **Previous period**, **24 hours earlier** or **168 hours earlier**. Chart history requires `event:read`. Buckets and CSV use whole-minute boundaries. The earlier values keep their original timestamps in the tooltip and CSV. The chart marks gaps and partial buckets. Overlapping windows or a shift that is not a whole number of buckets show only the current period.

These modes support threshold bands and CSV. They omit alarm, command and note markers, the time brush, exact readings and PNG export. To issue a public link, publish a board with time-series charts set to Line, no comparison, grouped by measurement, using Average and Automatic bucket resolution.

Latest-value cards, gauges and stat cards can show the active threshold band label. When the editor reports a clipped label, give the widget more room or shorten its text. If you close widget settings with an invalid number, the editor reports that it kept the previous value.

**Compare with past days** shades, behind the line, the range from the lowest to the highest value at the
same time on the past days: 7 of them unless you set **Past days** (2 to 7). It needs one device, one
measurement and a chart range of up to 24 hours, and like the other comparisons it draws stored time buckets.
Each earlier day uses the same bucket width and the same statistic as the line. The text under the chart
says how many days the range comes from. A bucket for which fewer than two days have a value has no shading,
and a day that cannot be read is left out and counted. The past days are read again once an hour, one
history read for each day.

The shading tells where the values were on those days, and nothing more. It is not a forecast and not a
limit: a value outside it raises no alarm. "The same time" is exactly 24 hours, 48 hours and so on earlier, so on
the days after a clock change the earlier values come from one hour earlier or later on the clock. A public link shows
the chart as a plain line without the shading, and so does a viewer on an older release.

### Downloading a widget's data {#downloading-a-widgets-data}

A widget with data to hand over shows a download button at the right of its title bar. Open it to
choose **Download CSV** (the history table, the timeseries chart and the fleet table) or **Download
image (PNG)** (the charts drawn on a canvas: the timeseries chart, the gauge and the compass).

- The file holds what the widget is showing, not a new query: the same time range and the same time
  bucket. The file name says so. A history table over the last hour, in 5-minute buckets, saves as
  `Pump-3-history-pump-3-avg-per-5m-20261022T1300Z-20261022T1400Z.csv`: the title, the device, the
  bucket and the window it covers, in UTC.
- The history table's file holds every row, not only the page on screen. The timeseries chart's file
  has a row per point, with a **Basis** column that says whether a point is a bucket average (*avg
  per 1m*) or a reading that arrived live. The fleet table's file has a row per device, in the order
  on screen, with its latest reading and the time it was taken; a cell with no reading is empty.
- Units are in the headings. Times are ISO 8601 in UTC, for example `2026-10-22T14:00:00.000Z`.
  Values are numbers, rounded as the widget shows them.
- The CSV is UTF-8 with a byte-order mark, so Excel reads units such as °C correctly. A program that
  reads the raw bytes sees that mark at the start of the first heading.
- Text that a spreadsheet could read as a formula, a device or measurement name starting with `=`,
  `+`, `-` or `@`, is written with a leading apostrophe, so opening the file never runs anything.
- The button belongs to the title bar. A widget with no title and no subject line, and a dashboard
  that hides widget headings, have no button.

## Editing on the canvas

**Edit** turns the dashboard into a canvas. The buttons change to **Undo**, **Redo**, **Add
widget**, **Paste**, **Preview**, **Export**, **History**, **Broadcast show**,
**Share**, **Save** and **Done**, and a bar of
layout settings appears.

<GuideShot id="dashboard-edit" alt="The Widget Lab dashboard in edit mode. The header shows a Live indicator, Undo and Redo, Add widget, Broadcast show, Paste, a preview width picker, Preview, Export, History, Share, a disabled Save and Done. A settings bar shows Title Widget Lab, Columns 12, Min cell 56, Gutter 8, Padding 0, Size Fill area, Time range 1h, Density Comfortable, Palette Standard, Board look Flat, a checkbox for board downloads and Page layout Standard page. Below are a States button and a Breakpoint picker, then the canvas with its widgets, each showing its latest reading." />

- **Title** is the dashboard's name.
- **Columns**, **Min cell**, **Gutter** and **Padding** set the grid widgets snap to. The cells
  are square and stretch to fill the width; **Min cell** is the smallest a cell may get, in
  pixels. **Gutter** is the space between cells and **Padding** the margin around the dashboard.
- **Size** decides how the dashboard fills the page: **Fill area**, **Fixed width** or **Fixed
  height**.
- **Time range** is the span the dashboard's charts draw when it opens: 15m, 1h, 6h, 24h or 7d.
  One hour is the default. Viewers can pick another from the header and pause the board; see
  [Viewing dashboards in /dash](/user-guide/viewing-dashboards-in-dash#time-range-and-pause).
- **Density** scales the text and spacing of every widget: **Compact**, **Comfortable** (the
  default) or **Wall display**, for a screen read from across a room. The /dash viewer can override
  it for one display.

Drag a widget to move it. A dashed outline shows the cells it will take when you let go, and it
lands exactly there. A widget in its way moves to the nearest free space above or below, so
dropping one widget onto another swaps them. Nothing else moves: a gap you left on purpose stays
open. Widgets on the grid never overlap, and a new widget goes in the first free space it fits. Select a widget
and drag a handle on its edge or corner to resize it. The size shows as columns by rows, such as
*2×3*, while you drag, and the widget stops at the smallest and largest size it allows. A widget
that can only be resized in one direction has handles on that side only. Press **Esc** while
dragging to cancel. With a widget focused, the arrow keys move it one cell and **Shift** with the
arrow keys resizes it. A widget outside the sizes it supports, or running past the right edge,
carries a note saying so. A widget with nothing to draw says why, in a muted state rather than a blank card or a bare dash:

- **No device chosen**: the widget's slot has no device bound. Pick one from the board's selector, or bind the slot.
- **Not reported by this device**: the device's active profile does not declare the measurement the widget asks for, so it will never report it. The fix is in the widget (pick another measurement) or the profile, not in waiting.
- **No data in this range**: the profile declares the measurement, but nothing arrived in the time range on show. When a reading is known from before the range, the widget adds *Last value 21.4 °C · 3 days ago*.
- **No access**: the platform refused the read for you, because your access is limited to part of the tenant.
- **Data unavailable**: the data source did not answer. The message names the failure.

These states are deliberately quiet. They use the muted text color and no warning symbol or severity color, because on a board that styling means an alarm. A small widget shows the title only; a larger one adds the explanation and the last value. Hover the state to read the whole sentence. While a board is loading, a widget with no reading yet stays blank for a moment before it says why, so a reading on its way is never announced as missing.

The dashboard measures the space it is given, not the screen. While the columns fit at **Min
cell** or larger it shows your layout as you arranged it, with the cells stretching to fill the
width, so a wall display gets bigger cells rather than more of them. In a narrower space it uses as
many columns as fit and pours the widgets into them in reading order, top to bottom and left to
right. Below 600 px wide, as on a phone, each widget takes its own row at the full width, so the
dashboard reads as a single column. Each widget keeps its size within the limits it allows, and a
widget placed relative to another moves with it.

A dashboard saved by an earlier release is converted to the current grid when it opens. The
conversion is approximate, so the editor shows a note asking you to review the layout. Saving
keeps the dashboard in the current format and removes the note.

A timeseries chart saved by an earlier release kept a number of samples instead of a span of time.
A sample count has no span without knowing how often the device reports, so the chart is not
converted to a guessed span. It follows the dashboard's time range instead, and the editor names
the charts concerned. Set a **Time span** on any chart that should differ, then save.

**Save** stores your changes in the draft. It is greyed out until there is something to save.
**Done** returns to the view; unsaved changes stay, and **Save** remains available there. If you
close the tab or use the **Dashboards** back link with unsaved changes, the console asks before
discarding them. Choosing another page in the sidebar does not ask, so save first. Saving changes the
draft only. Viewers see nothing new until you publish a version.

### Adding a widget

**Add widget** opens the widget menu, grouped by what each widget does.

<GuideShot id="dashboard-add-widget" alt="The Add widget menu open in edit mode, showing its Telemetry group: Timeseries chart 6×4, Latest card 3×2, Gauge 3×3, Table 6×3, Linear gauge 4×3, Level gauge 3×4, Battery 3×2, Status light 2×2, Signal bars 2×2, Compass 4×4, Progress ring 3×3, Stat card 3×3, Fleet total 3×3 and Bar chart 6×4. The list continues below. Each entry shows its id and version, for example timeseries-chart · v1.0.0, and its size in cells." />

| Group | Widgets |
|---|---|
| Telemetry | Timeseries chart, Latest card, Gauge, Table, Linear gauge, Level gauge, Battery, Status light, Signal bars, Compass, Progress ring, Stat card, Bar chart, Pie chart, Fleet table, Fleet count, Fleet total, Device status, Online doughnut, History table, Status grid, State timeline, Scada symbol |
| Static | Label, Image |
| Alarms | Alarm table, Alarm count, Alarm severity |
| Control | Command button, Command slider, Command toggle |
| Navigation | Entity selector, which lets a viewer choose which device or entity the dashboard shows |
| Location | Map, which draws on the tenant's map (see [Tenant settings](/user-guide/tenant-settings)); [Building](./buildings.md#dashboard) (Preview) |

Each entry shows the size, in cells, the widget is added at, such as *4×3*. Scroll the menu for the
groups after **Telemetry**. Choose a widget to add it to the first free space on the canvas, then
configure it.

### Configuring a widget

Select a widget on the canvas to open its settings on the right. **Grid**, **Relative to…**,
**Duplicate**, **Copy** and **Delete** appear in a toolbar just above the widget (below it when
there is no room above), and handles on its edges and corners resize it.

<GuideShot id="dashboard-widget-config" alt="Edit mode with the Temperature latest card selected: Grid, Relative to…, Duplicate, Copy and Delete buttons in a toolbar just above the widget, and resize handles on its edges and corners. The settings panel on the right, titled Latest card, shows Title Temperature, a Context section with Binds to set to Scoped to a parent, Parent slot zone and Strategy Manual pick, and the start of a Data source section." />

The settings depend on the widget. Common ones:

- **Title** shown on the widget.
- **Context**: what the widget is bound to. **Root context** binds it directly to a device or
  entity. **Scoped to a parent** makes it follow another widget's context, for example a device
  inside the building chosen elsewhere on the dashboard. With a parent, **Strategy** decides whether
  it follows the parent's **First member** or a member you choose (**Manual pick**).
- **Data source** picks the device or entity the widget reads. For a widget scoped to a parent, it
  explains that the widget follows the parent. Fleet table, Fleet count and Status grid can read
  the readings from a device group's members. A bar chart can show one bar per device and a
  timeseries chart can show one line per device. Online doughnut shows the members' connection status.
- **Measurement** and display options such as units, range and precision.
- **Time span** (timeseries chart): how much history the chart draws, in seconds, from 60 to
  604800. Leave it empty and the chart follows the board's time range, which viewers can change.
  Set it and the chart keeps that span whatever range a viewer picks.
- **Min** and **Max** (timeseries chart): the ends of the value axis. Leave them empty and the
  chart picks its own range, which starts at zero for readings that never go near it. Set them to
  frame the readings that matter: a 92 °C engine on an axis from 70 to 130 sits where its overheat
  line can be seen above it, not as a flat line along the top of the chart. An end is never a cut
  off: a reading or threshold beyond it widens the axis, so nothing drawn falls off the chart.
- **Mark alarms** and **Mark commands** (timeseries chart): both off by default. **Mark alarms**
  draws the chart device's alarms over the readings: a faint band from the moment an alarm was
  raised to the moment it cleared (to the right edge while it is still active), with a thin strip
  along the top of the band and a line at the raise, colored by severity. An alarm with no severity of its own and the line where it cleared are
  drawn in the neutral color, because color on a board means severity and nothing else. **Mark
  commands** draws a dotted neutral line where each command was sent to the device, named by the
  command and, once known, its outcome (succeeded, failed, timed out, and so on). Hover or tap a
  marker for the same details as text. Under the chart, **Events in this range** opens a list of
  every marker, which a keyboard can reach. The markers follow the board's time range and the
  pause, and read only the chart's own device, for a range of any age. At most 30 events are
  drawn, the newest; the chart says exactly how many more fall in the range ("N more not shown").
  An alarm that cleared and was raised again is drawn from its latest raise only, because the
  platform keeps one record per alarm. **Alarms to mark** (timeseries chart) picks which alarms are
  drawn. *Only this chart's measurements* is the default for a new chart: it draws the alarms about
  a measurement the chart plots, so a tire-pressure alarm does not tint an engine-temperature
  chart. An alarm about another measurement, or one the platform cannot tie to a measurement, is
  not drawn; it is listed under the chart as **Other alarms on this device**. *Every alarm on the
  device* draws them all, as charts saved before this option existed do. On a replayed recording the markers come from the recording if it holds alarms or
  commands, and the chart says "not in this recording" for a channel it does not.
- **Mark notes** (timeseries chart): off by default. Draws the [notes](../concepts/dashboards.md#chart-notes)
  people pinned to this dashboard or to the chart's device: a dashed line at a moment, or a faint
  band between two dashed lines for a time range. The full text, the time and the author are in
  **Events in this range** under the chart, and notes share its limit of 30 drawn events. The chart
  looks for new notes every minute. Notes show when the board is viewed in the console or in
  `/dash`, not while it is edited, and never on a public link.
  **Add note** under the chart opens a dialog for the text, the time or time range (in your
  browser's time zone) and whether the note is about the whole dashboard or only this device. It
  appears if you may write notes; you need `alarm:write` or `dashboard:write`. Your own notes have
  **Edit** in the list of events, and everyone who can edit dashboards can delete any note.

  <GuideShot id="dashboard-notes" alt="The Lobby climate dashboard. The Temperature chart marks two notes: a faint band between two dashed lines for the time the front doors were held open, and a dashed line where the air filter was replaced. Under the chart are Events in this range (2) and an Add note button. Beside it is a Latest values table." />

- **Statistic** (stat card): which figure of the span to show: average (the default), minimum,
  maximum, sum, number of readings, or the latest reading. The card prints the statistic and the
  span it covers under the figure, for example "Maximum · 1h". The same **Time span** setting
  pins the card to its own span. A card says why it has no figure (the data source cannot compute
  aggregates, the read failed, or there were no readings in the span) instead of showing a number
  it could not compute. The number of readings of a span with none is 0.
- **Show trend** (stat card): off by default. On, the card draws the measurement's trend over its
  span in a thin neutral line under the figure, one point per bucket of the span's chart, for the
  statistic the card shows (the latest-reading card draws the bucket averages). A gap in the
  readings is a gap in the line, a single point is a dot, and a span with no readings draws
  nothing. The figure is the same number with or without it.
- **Maximum reading age** (fleet total): the oldest a device's latest reading may be, in seconds, and
  still count toward the total. Older readings are counted as stale in the coverage line under the
  figure. From 60 seconds to a week; the default is one hour.
- **Order** (bar chart, pie chart): the measurements in the order the data source lists them, or
  sorted smallest or largest first. A measurement that has not reported yet comes last. A bar chart
  draws columns in a wide widget and rows in a tall one.
- **One bar per** (bar chart): *Measurement* (the default) draws a bar for each measurement of one
  device. *Device* draws a bar for each device of the group the widget is bound to, for the one
  **Measurement** you choose, so the data source must be a device group, not a single device. A
  group too large to draw is cut to its first bars in the chosen order, and the chart says "Showing
  N of M devices".
- **One line per** (timeseries chart): *Measurement* (the default) draws a line for each measurement
  of one device. *Device* draws a line for each device of the group the widget is bound to, for the
  one **Measurement** you choose, over the board's time range (or the chart's own **Time span**), so
  the data source must be a device group. Lines keep the group's order and a device keeps its
  color as readings arrive. The stored history is drawn as the **average of each time bucket**, one
  point per bucket, and the chart labels it (for example "avg per 6m"); readings that arrive live
  after it are drawn as they came. Threshold lines are reference values drawn on the chart: a
  plotted history point is a bucket average, not a single reading, and the chart says so beside the
  lines. Alarm, command and note markers are not drawn in this mode.
- **Most lines** (timeseries chart, one line per device): the most devices drawn, 5 by default and
  at most 12; the chart's colors repeat after five. Each line costs one stored-history read, and
  the platform reads one device at a time, so keep it small. A group larger than the limit shows
  its first devices and the chart says "Showing N of M devices", so a group is never cut silently.
- **Group by** (alarm table): *Device type* shows a tab strip above the table, an **All** tab and then
  one tab per device type that has an active alarm in the widget's scope, each named by the device
  type's name. A tab's badge counts its **active** alarms and takes the color of the worst severity
  among them; a tab with no active alarm has no badge, and a tab whose worst alarm is indeterminate
  stays neutral. The counts come from one read for the whole table, and a tab's rows are read only
  when you choose it. On **All** the table adds a **Device type** column, which a type's own tab
  leaves out. Your tab stays selected when the data refreshes. The strip scrolls sideways on a
  narrow screen; use the left and right arrow keys, **Home** and **End** to move between tabs, and
  **Enter** or **Space** to choose one. The counts are exact, however many alarms the scope holds.
  A viewer limited to some customers gets tabs only for the devices they can see, and an alarm on a
  device they can no longer see appears under **All** only. **Device type tabs** (alarm table, with *Device type* grouping) lists device type
  IDs to show as tabs, in that order, instead of every type that has an alarm; a type not listed
  appears under **All** only.
- **Alarm severity**: how bad it is, at a glance. A stacked bar shows the widget's active alarms
  split by severity, and under it every severity is listed, most severe first, with its count:
  *Critical*, *Major*, *Minor*, *Warning* and *Indeterminate*. A severity with no alarms stays in the
  list, dimmed, so the list never changes shape as alarms come and go, and has no segment in the
  bar. A severity with alarms takes its severity color; *Indeterminate* stays neutral, and with no
  alarms at all the bar is an empty track. The list is real text ("Critical: 2"), so the counts are
  read aloud by a screen reader and the colors are never the only signal; the bar itself is
  decoration. **State** (active by default) and **Acknowledged** narrow which alarms are counted.
  With no data source the widget counts every alarm you can see, whatever raised it (a device, an
  asset, an area, a customer or a group), so its total matches an alarm count's; bound to a device,
  anchor or group it counts the alarms on the devices it covers. **Device type** counts only the
  alarms on devices of that type, by its ID, and the caption says so (*5 alarms on pump
  devices*). The counts are exact, however many alarms there are, and a viewer limited to some
  customers counts only the alarms they can see. A data source that cannot count alarms by
  severity says so instead of showing zeros. In a board replay the widget counts the recorded
  alarms; a recording carries no device types, so a widget set to one says it cannot be shown. The
  widget does not filter a linked alarm table when you click a severity.
- **Fleet table**: one row per device of the group the widget is bound to and one column per
  measurement the data source selects. Set the group on the widget's data source and pick the
  measurements to show. **Columns** gives a heading, unit and precision per measurement;
  **Thresholds** color the cells of one measurement's column (the normal band keeps the table's
  color); **Stale after** marks a reading older than that many seconds as stale, and without it
  the table only shows each reading's age. **Show age when behind** prints a reading's age only
  once it is that many seconds older than the newest reading in the table (or stale), so a fleet
  that reports every few seconds keeps one line a row and the device that went quiet stands out;
  the widget's footer still shows how old the newest reading is. Click a column heading, or press it from the keyboard,
  to sort; **Order by** and **Largest first** set the starting order, and devices with no value
  for the sorted column always come last. **Devices per page** pages a long fleet. **Target slot**
  makes the device name a link that selects that device in the widgets bound to the slot. On a
  narrow board the table becomes a card per device. A cell with no number says why: *no data in
  range*, *does not report this* (the device's published profile does not declare this measurement), or
  *could not be read*. The table reads the first 500 devices of a group and says "Showing 500 of N
  devices" when the group is larger. It follows the dashboard's time range, and a paused
  dashboard stops it moving.
- **Fleet count**: a number for a group of devices, bound like the fleet table. **Count** chooses
  what it counts. *Devices needing attention* (the default) counts the devices whose latest
  reading of the **Measurement** is in an abnormal band of the card's **Thresholds** and shows it
  as *3 of 21*, named after the band when every flagged device is in the same labelled one (a band
  labelled *Low* reads "Low") and otherwise "need attention". The number takes the color of the
  worst band among the flagged devices; with none flagged, or a fleet in its normal band, it stays
  the ordinary text color, so a healthy fleet is calm. A device with no reading of the measurement
  is neither healthy nor flagged: it is counted apart, as "2 not reporting" when it sent nothing
  in the span, including a sensor whose probe died while its other readings keep arriving, and as
  "1 could not be read" when its readings failed to load. A device whose published profile does not
  declare the measurement (a crusher in a count of fuel) is outside the question: it is left out of
  the *of 21* and noted as "1 does not report this". That is decided from the profile, not from
  what the device has sent, and a device whose profile cannot be read, or declares no measurement
  at all, is counted as not reporting rather than left out. While the group's
  readings are still loading, the card shows no number rather than a partial one. *Devices* shows
  how many devices the group holds, whatever they report. **Time span** works as for the fleet
  table; **Stale after** applies to the newest reading in the group, as on other cards. A group larger than the 500 devices read says "Showing 500 of N devices",
  and the attention count covers the devices shown.
- **Device status**: whether one device is connected. The card says *Online* or *Offline* and, under
  it, when the device was last seen (the time of its newest event). Online keeps the ordinary text
  color; only *Offline* takes a color, and the word says which, so the color is never the only
  signal. A device that has never sent anything has no status yet, and reads *No status yet* and
  *Never seen* in a muted color rather than as an outage. The widget's footer shows how old the
  status is, and **Stale after** marks the card stale once the status has not been read for that
  many seconds, which happens only when reading it keeps failing; a device that is merely quiet is
  not stale, since whether it is online is the status itself. Without it the age is shown and
  nothing is marked stale. Bound to a
  group it says so rather than showing one device of several. The status is read every 15 seconds
  and holds still while the dashboard is paused. Showing it needs permission to read device state;
  without it the card says you do not have access to this data.
- **Online doughnut**: how many of a group's devices are connected. A ring splits the group into
  *Online*, *Offline* and, only when some device has never sent anything, *No status yet* (a pale
  slice), with the online count in the middle (*18 of 21 online*) and every count listed under the
  ring. The online slice is a quiet gray; only the offline slice takes a color, so a group with
  nothing offline draws no color at all, and a zero is still listed. While the group's statuses are
  still loading the widget shows no ring rather than a partial one, and a device whose status could
  not be read is noted apart ("1 could not be read") and left out of the ring. It reads the first
  500 devices of a group and says "Showing 500 of N devices" when the group is larger. **Stale
  after** marks the ring stale once the group's status has not been read for that many seconds.
- **Scada symbol**: a process symbol bound to one measurement of a device, drawn in the state that
  measurement puts it in. **Symbol** picks a pump, valve, tank, motor, fan, pipe segment, sensor,
  breaker or light. A pump, motor or fan turns while it runs, a valve is open or closed, a breaker
  is closed, open or tripped, a light glows while it is on, and a pipe's dashes move along it in the
  direction of flow, the other way for a negative value. A tank fills to its level between **Min**
  and **Max** and prints the value; a sensor prints its reading. **On at** is the value at or above
  which the symbol is on (default 1, for a signal that is 1 while on and 0 while off); for a pipe it
  is the smallest flow that counts. A value in a major or critical band of **Thresholds** shows the
  symbol as faulted, in that band's color, with a pulsing "!" badge. What the symbol is doing is
  always printed under it as well (*Running*, *Closed*, *Tripped*, *Flowing (reverse)*), so color
  and motion are never the only cue, and a symbol with no reading is drawn hollow and says *No data*
  rather than looking stopped. The symbols take their colors from the theme, so they follow light
  and dark, and they stand still for a viewer whose system asks for reduced motion. Like any other
  widget it binds to a device or to a slot, so a board of symbols can be pointed at another site
  with a binding manifest.
- **Status grid**: one tile per device of a group, for one measurement, each coloured by the
  threshold band of that device's own latest reading and printing its name and value. It answers
  "which of my devices need me" at a glance where the fleet table answers "what are their numbers".
  A device with no reading is drawn hollow and dashed, and is counted apart in the legend (*No
  reading*); it is never drawn as OK. **Measurement** and **Thresholds** choose what is shown and
  where the bands start, **Worst first** leads with the most severe devices, and **Unit** and
  **Precision** format the value. It reads the first 400 devices of a group and says "Showing 400
  of N devices" when the group is larger.
- **State timeline**: discrete states over time. It has a lane per measurement of one device and
  draws each lane as runs of a state across the dashboard's time range. The states are the
  **Thresholds** rows: each starts a state at its value and lasts until the next row, and its
  label (for example *Stopped*, *Running*, *Fault*) and level name and colour it. Below the first
  row the lane reads *Normal*. Each stretch is the state of a time bucket's average, not an exact
  moment of change, and the widget says so ("state of the average per 5m"); a bucket with no
  readings is drawn hollow as *No readings* and is never merged into the state beside it.
- **History table**: one device's stored history as a table. It has a row per time bucket, newest
  first, and a column per measurement, each cell the average of that measurement's readings in the
  bucket. It follows the dashboard's time range, or its own **Time span** when you set one, and the
  bucket is the width the timeseries chart would use for that span (1 minute for an hour, 6 minutes
  for a day), named under the rows as *avg per 6m*. The time is the start of the bucket, and a
  measurement with no readings in a bucket shows a dash, not the last value. There is no live
  tail: the table reads again when each bucket ends, and the newest row is a bucket that is still
  filling. **Columns** chooses which measurements to list, in order, with a heading, unit and
  precision for each; with none it lists the data source's measurements, or every measurement the
  device reported in the range. **Oldest first** reverses the order and **Rows per page** sets the
  page length (5 to 100, default 10). **Stale after** marks the table stale once its history has
  not been read for that many seconds, which happens only when reading it keeps failing; the
  table keeps showing what it last read. Bound to a group it says so, since a table of one
  device's history would mix the group's readings. A viewer who is not allowed to read
  the history sees a note that they do not have access to this data. Its download is
  described under [Downloading a widget's data](#downloading-a-widgets-data).

Problems with a widget's options, such as an option it does not read, a required one left empty or
a value out of range, are listed in **Version history**. **Publish version** stays disabled until
they are fixed.

Placement problems also keep **Publish version** disabled: a widget outside the sizes it supports,
running past the right edge, or placed relative to another so that it falls off the dashboard. The
editor does not produce these by itself; they come with an imported dashboard, an older widget
release or a dashboard written through the API. **Fit to limits**, in the editor header whenever the
dashboard has any and in **Version history**, clamps every widget into the sizes it supports and
brings any widget that falls off the dashboard back onto it. A widget that a larger size now covers
moves down; the rest stay where they are. Review the result, then save.

### Placing a widget relative to another

A widget normally sits on the grid. A widget can instead be placed **Relative to…** another, for a
badge on a map or a caption under a chart. Select the widget, choose **Relative to…** and click the
widget it should hang from, or move the focus to it and press **Enter**. A picker with nine anchor points appears; choose the corner, edge or
center of the host that it attaches to.

A relative widget keeps its size, moves whenever its host moves, may overlap it, and is drawn above
the grid. A dashed line joins it to its host. Drag it to shift it away from the anchor in whole
cells, or hold **Shift** to move in quarter cells. Choose **Grid** to put it back on the grid, in the
first free space. A relative widget cannot itself be a host.

### Undo, duplicate and paste {#undo-duplicate-and-paste}

**Undo** and **Redo**, first among the editor's buttons, step back and forward through your edits:
moving, resizing, adding and deleting widgets, their settings and data sources, the layout settings
and **Fit to limits**. **Ctrl+Z** (**Cmd+Z** on a Mac) undoes, and **Ctrl+Shift+Z** or **Ctrl+Y**
(**Cmd+Shift+Z**) redoes. A drag or a resize is one step however far the pointer travels, and typing
into one field is one step until you leave the field. The editor keeps the last 100 steps. While you
are typing in a field, these keys undo and redo the typing in that field instead. A screen reader is
told what each step undid, for example "Undid move of Tank level".

Undo only ever goes back to what the dashboard really was: it can bring back a placement problem
that **Fit to limits** fixed, but never one the dashboard did not have. The steps last until you
leave the dashboard or restore a version. Saving and publishing keep them, so you can undo an edit
you have just saved; the dashboard then has unsaved changes again.

**Duplicate**, on the selected widget, or **Ctrl+D** (**Cmd+D**), adds a copy with the same size,
settings and data source in the first free space it fits.

**Copy**, on the selected widget, or **Ctrl+C** (**Cmd+C**), copies it. **Paste**, in the editor
header, adds the widget last copied in this browser tab to the dashboard you are editing, in the
first free space, so you can copy on one dashboard and paste on another. **Ctrl+V** (**Cmd+V**)
pastes from the clipboard, which also reaches a dashboard open in another tab. A widget type this
console does not have is not pasted, and the console names it. Nor is a widget copied in a newer
version of DeviceChain: the console says so; upgrade it to paste
the widget.

On the same dashboard a copy keeps its data source. On another dashboard it keeps it only where that
dashboard has a slot of the same name bound to the same device or entity: slots are numbered per
dashboard, so the same name on two dashboards usually means two different devices. Otherwise the
widget is pasted without a data source, and the editor says so, naming the widget and the slot it
was bound to, until you choose a data source in its settings. A widget copied in another tenant
never keeps its data source, whatever the dashboard: devices belong to their tenant, so the paste
leaves it without one and says why. A widget placed relative to another is copied onto the grid at
its own size; choose **Relative to…** to attach it again.

## Depth and broadcast {#depth-and-broadcast}

Editing and publishing the board requires tenant-wide `dashboard:write`. Finish the v2.0 rollout and reload open editor tabs before saving either setting. A v1.18 editor drops both settings on save.

- For layered shadows, choose **Depth** or **Depth with glass** under **Board look**. Select a widget and use **Resting elevation** to adjust its base height. Automatic lifts apply to supported panels when an alarm or threshold reading reaches major or critical severity.
- For a timed wall display, open **Broadcast show**, turn on **Enable broadcast in kiosk mode**, and add scenes. A show holds 1–24 scenes, each lasting 3–300 seconds, with the whole board or up to four chosen widgets per scene. **Cut to new alarms on bound devices** adds an optional interruption of 3–60 seconds for alarms at or above the chosen severity. The viewer needs `alarm:read` to read those alarms.
- Use **Preview with demo data** to try the show. Choose **Apply show**, save the draft, and [publish a version](#versions). Open it in the [signed-in kiosk viewer](./viewing-dashboards-in-dash.md#broadcast-kiosk).

## Interactive floor plans {#interactive-floor-plans}

Add an **Image** widget with a floor plan, then add rows under **Hotspots**. Positions use image
fractions from 0 at the upper left to 1 at the lower right. Enter the equipment name, device ID
and measurement key for a live reading. **Label beside marker** can show the name, the reading,
or both. Add a **Unit** for numeric readings. The default keeps the reading in the tooltip.
A marker starts with the device's last stored reading and changes when a newer one arrives; its tooltip says how old the reading is.

Under **Thresholds**, enter the measurement key, the value where the band starts, and its severity.
You can give each band a name, such as *Too hot*. The active band's name is available in the tooltip
and to screen readers. For numeric measurements with bands, those bands set the marker color.
Measurements without bands still use **Warn at or above**, and text readings can still use
**Warning state text**.

- To change which equipment or room linked widgets show, choose a **Target slot** on this board.
  Choose **Device** with a device ID for a device slot, or **Select anchor** with the relationship,
  anchor type and anchor ID for an anchor slot.
- To open a published room board, choose **Board** and enter its ID. To pass a hotspot's device
  to the destination, fill in **Device slot on destination board** on the image widget as well.

Select a hotspot with a click or focus it and press Enter or Space. Actions are available in live
board view and in `/dash`. Synthetic preview leaves them inactive, and public share links do not
include image widgets.

## Previewing with synthetic data {#previewing-with-synthetic-data}

**Preview** replaces live data with generated values, so you can check scales, thresholds and layout
before any device reports. A picker beside the button chooses the shape of the data: **Sine wave**,
**Ramp** or **Random walk**. Preview works in both view and edit mode. Choose **Preview** again to go
back to live data.

<GuideShot id="dashboard-preview" alt="The Widget Lab dashboard in preview mode, with the generator picker set to Sine wave and the Preview button highlighted. The chart shows smooth sine curves, the alarm count shows 1 alarm, worst Major, the cards and gauge show generated values, and the table lists a single generated value." />

Generated data stays in your browser and is never saved. A **Building** widget has no generated data: it says
that it is shown on the live dashboard only.

## Exporting {#exporting}

**Export** offers four choices.

<GuideShot id="dashboard-export" alt="The Export menu open on the Widget Lab dashboard, offering Download JSON, Copy JSON, Copy as template (unbound) and Clone as new dashboard…." />

- **Download JSON** saves the dashboard as a file.
- **Copy JSON** copies it to the clipboard.
- **Copy as template (unbound)** copies it without its device and entity bindings, so whoever
  imports it picks their own.
- **Clone as new dashboard…** opens the import review with this dashboard, to create a copy under a
  new ID.

## Versions {#versions}

**History** opens the version history. A dashboard's draft is what you edit; a **version** is a
frozen copy of the draft that viewers are shown.

<GuideShot id="dashboard-history" alt="The Version history panel. A Publish current draft section has an optional Label field, a Description field, the note that publishing makes the new version the one viewers are shown, and a Publish version button. Below, Published versions lists version 2, marked Live, and version 1, both published by sam.rivera@widgetlab.example. Version 1 has a Make live button, and each version has a Roll back button." />

- **Publish current draft.** Add an optional label, such as a release name, and a description, then
  choose **Publish version**. The new version goes live straight away. Save your changes first: the
  console publishes the saved draft.
- **Published versions** lists each version with when and by whom it was published. The live one is
  marked **Live**.
- **Make live** serves an earlier version to viewers without touching your draft.
- **Roll back** replaces the draft with an earlier version. Anything in the draft that you had not
  published is lost, and the console asks you to confirm.

History only grows. Publishing, making a version live and rolling back each leave the earlier
versions in place.

## Sharing with customers and groups {#sharing-with-customers}

A member whose access is limited to some of your customers, or to groups of devices, sees a
dashboard only once it is shared with one of those customers or groups and published. In the
dashboard list, choose **Share** on a dashboard, pick the **Customers** and the **Groups of
devices**, and choose **Save sharing**. The lists you save replace the ones before, and empty lists
share the dashboard with nobody. You can share a dashboard before it is published; the members it is
shared with see it once it is.

Only groups used as an access scope are offered. If a group is missing, enable it as an access scope
on the group's page, as described in
[Limiting a member to a group of devices](/user-guide/members-roles-and-customer-users#group-scopes).
A group that stops being an access scope keeps its existing shares, but cannot be saved again until
it is one: saving it is refused with a message that a chosen group is no longer an access scope.

{/* TODO(screenshot): dashboard-share, the Share drawer with customers and groups picked. */}

Bind the widgets of a dashboard you share to devices, to an area or an asset, or to the customers
you share it with. A widget bound to a customer, with **Relationship** set to `assigned` (the
relationship a device's **Assignment** tab creates), shows each customer user that customer's
devices, provided the customer is one of theirs; bound to any other customer, it tells them **You do
not have access to this data**. A widget bound to an area or an asset shows each customer user only
their own devices in it: an alarm count or a chart on a floor that two customers share shows each of
them their own numbers. The names of the areas and assets a customer user's devices are in are
visible to them, shared ones included, so keep confidential detail out of those names. A widget
bound to a group finds its devices through relationships, which a member with limited access cannot
read, so it shows them **Not available for customer users** instead of its data. For a dashboard
shared with a group, bind its widgets to the group's devices, or to an area or asset they are in.

For the pickers of a dashboard you share, set **Picker area type** (or **Picker asset type**) on a
root area or asset slot to the ID of a type, such as a floor type, so the picker lists only areas
of that type. Left blank, it lists every one the viewer can see, which for a customer user is the
areas their devices are in. If a customer user opens the dashboard on an area that is not one they
can see, it falls back to the first one they can.

A program does the same with the `shareDashboard` mutation, which needs `dashboard:write`:

```graphql
mutation {
  shareDashboard(
    token: "plant-overview"
    anchors: [{ kind: CUSTOMER, token: "acme" }, { kind: GROUP, token: "north-wing" }]
  ) {
    token
    sharedWith { kind token }
  }
}
```

- The list you send replaces the one before it. An empty list shares the dashboard with nobody.
- Every customer must exist, and every group must exist and be an access scope. If one is not, the
  request fails with `NOT_FOUND` and nothing changes. A group that exists but is not an access scope
  is answered exactly as one that does not exist.
- Such a member lists only the **published** dashboards shared with its customers or groups, and
  opens their published version. It never sees a draft or the version history. Any other dashboard is answered
  as if it did not exist.
- Sharing a dashboard does not share data. Each widget still shows only what the member may see.
- A member whose access is limited cannot share a dashboard, and cannot see who a dashboard is
  shared with.
- Deleting the dashboard removes its shares. Deleting a customer or a group removes the shares that
  name it.

## Public dashboard share links {#public-dashboard-share-links}

Public dashboard share links are off by default (`tenants: []`). Before enabling them for named tenants:

- **Tenant allowlist.** Set `functionalAreas.dashboard-management.shareLinks.tenants` to a YAML list
  of tenant tokens. Keep all overrides you need, including existing allowlist entries. Apply the
  file with `dcctl upgrade <provider> <instance> --values <file>`.
- **Trusted proxies.** Include the CIDR ranges of the Gateway or ingress controller and any upstream
  proxy that forwards the client address. Dashboard-management requires these ranges at startup
  when sharing is enabled so per-source limits can use the viewer's address. Use
  `--trusted-proxies` with `dcctl bootstrap` or `dcctl upgrade`.
- **Private TCP 8082.** Allow dashboard-management to reach the `internal-share` port on both
  device-management and event-management. With `networkPolicy.enabled`, the chart admits traffic on
  this port from the instance namespace. Keep it private and omit TCP 8082 from `extraPorts`.
- **Root-key mount.** Dashboard-management mounts the dedicated `dci-<id>-root-key` Secret and the
  full `instance` configuration document even with sharing disabled. Keep both mounts and retain
  the `instance` entry if you manage `dci-<id>-config` yourself. The service derives its share-link
  signing key from the instance root key.
- **After a restore.** Before reopening share links, set
  `functionalAreas.dashboard-management.shareLinks.epoch` to a new value to invalidate links from
  the restored backup. The first value is `"1"`, so use `"2"` if you never set it. Quote the value,
  keep your existing overrides in the file, and apply it with `dcctl upgrade <provider> <instance> --values <file>`.

An unscoped tenant member with `dashboard:write` and `member:write` can issue a read-only link for
a customer the dashboard is already shared with. Anyone with the link can open
`/dash/share.html#<credential>` and view the dashboard and its eligible device readings without
signing in. See [Opening a public share link](./viewing-dashboards-in-dash.md#opening-a-public-share-link).

### In the Console {#public-links-console}

1. On the **Dashboards** list or in the dashboard editor, open **Share** for a published dashboard.
   If it’s not already shared with the customer, add the customer and select **Save sharing**, then reopen **Share**.
2. Select **Public link**, choose the customer and an expiry (one day by default), and select **Create public link**.
3. Select **Copy link** before closing the drawer. The Console shows the complete link once.
4. To end access immediately, reopen **Public link**, select **Revoke** on the link’s row, and confirm.

If a widget prevents creation, the drawer shows the server’s refusal. Change the named widget,
publish the updated dashboard, and try again.

### Through the API {#public-links-api}

Call `createDashboardShareLink` with the dashboard ID, customer ID, current published
version, and optional expiry in seconds (300–604800, default 86400). Copy the credential from the
response into the fragment of `/dash/share.html#<credential>` on your instance. Use
`dashboardShareLinks` to list link metadata and `revokeDashboardShareLink` to revoke a link by ID.

Publishing a new dashboard version leaves existing links active. Each link continues to show
the version it was issued for. To remove a widget from what viewers can see, revoke the old link,
publish a version without the widget, and issue a new link.

When a device changes owners, DeviceChain decides how far back the new owner can see by adding
the current `maxEventFutureSkewSeconds` setting to the time ownership began. Lowering this
setting moves that cutoff earlier. A reading from the previous owner can then show up for the
new owner if the device's clock was ahead and the reading falls between the new and old cutoffs.
Clock-ahead readings can also show up for the new owner in signed-in customer views.

## Related

- [Dashboards](/concepts/dashboards): widgets, data sources, versioning and embedding
- [Basemaps](/concepts/basemaps), for the map widget's tiles

---
title: Devices
sidebar_position: 3
---

import GuideShot from '@site/src/components/GuideShot';

# Devices

A device is one physical thing that connects to DeviceChain and reports data: a thermostat, a
meter, a tracker. This chapter covers the device list, the ways to add devices (one at a time,
in bulk, or from a CSV file), exporting the list, disabling a device, and every part of a
device's page.

It is for tenant users and administrators who register and look after devices. Every device
belongs to a device type, so you need at least one device type before you can add a device.
Device types are covered in the [next chapter](/user-guide/device-types-and-profiles).

## The device list

Open **Devices** in the sidebar, then **Devices** under it.

<GuideShot id="devices-list" alt="The Devices page. Buttons along the top right read Export CSV, Import, Bulk create and New device. Below are a search field, Status and Device type filters and a More filters button, then a table with the columns Status, Name, Type, Description, Provisioning and Created. The first row, Boiler room thermostat, shows a dash for its status; the rows below show Online. Every row's type is Building Pulse Thermostat." />

The list shows 20 devices per page. Select a row to open that device's page. The columns are:

- **Status**: whether the device is connected right now. **Online** means it is connected or
  has reported recently. **Disconnected** means its connection reported that it went away.
  **Offline** means it has simply not been heard from for a while. A dash means nothing is
  known yet: the device has never reported, or you are not allowed to see its state.
- **Name**: a readable name, with the device's **ID** under it. The ID is unique in this tenant
  and cannot change. The API and `dcctl` call it the `token`; it is the same value. A disabled
  device has a **Disabled** badge next to its name.
- **Type**: the device type, in the colors and icon the type was given.
- **Provisioning**: the profile the device registered itself through, if it did.
- **Description** and **Created**.

How DeviceChain decides whether a device is online is explained in
[Device presence](/concepts/device-presence).

## eSIM inventory {#esim-inventory}

On a device page, open **eSIM** to see the connectivity provider, active profile, EID, ICCID, source, and observation time. The inventory appears after the device sends an MQTT eSIM report or an operator records it. EID and ICCID show only the last four digits unless you have `device:esim:identifiers:read`.

If you have tenant-wide `device:write` and `device:esim:identifiers:read`, choose **Record eSIM** and enter at least one identifier. Blank fields clear values from an earlier operator entry. A device report takes priority, including one received while the dialog is open.

In the device list, open **More filters** and set **Has eSIM** or enter a connectivity provider and choose **Apply eSIM filters**. The provider matches the recorded label exactly. With identifier access, you can also search by a full EID or ICCID. **More filters** shows how many of its filters are in use. Exact identifiers stay out of the page URL and browser history. **Export CSV** uses the applied filters.

After every user-management replica has upgraded, grant `device:esim:identifiers:read` to roles that need exact identifiers. GraphQL clients can read `Device.esim` with normal device access. With the same permissions as **Record eSIM**, call `seedDeviceEsim` for one device. It returns false when no inventory was written, including when the device has already reported. The MCP device tools read eSIM inventory with the same identifier restrictions as the signed-in caller. Replacing the hardware clears the previous unit's inventory. For refused writes or exact filters, see [database checks](../deployment/troubleshooting.md#database-checks-v20).

## Adding one device

Choose **New device**.

<GuideShot id="devices-new" alt="The New device panel open over the device list. It has a Name field, a Device type picker reading 'Select a device type…', an ID field with a regenerate button, a Description field, an Expected provisioning profile picker set to None, an Aliases section with an Add alias button, and a Create device button." />

1. Choose the **Device type**.
2. Enter a **Name** and, if you like, a **Description**.
3. The **ID** is filled in from the name, following your installation's pattern. You can type
   your own, or use the button next to the field to get another one.
4. If the device reports through a LoRaWAN network server or another sender instead of connecting
   itself, add its [aliases](#aliases).
5. Choose **Create device**.

A new device that connects itself cannot report anything until it has a credential. Add one from
its [Credentials](#credentials) section. A device that reports through an
[inbound integration](/guides/inbound-integrations) needs an alias instead.

### Aliases {#aliases}

An **alias** is the name another system knows the device by, such as its LoRaWAN DevEUI. The
**Aliases** field of the device form holds up to 8, one value per scheme:

1. Choose **Add alias**.
2. Pick the scheme: **LoRaWAN DevEUI** (16 hexadecimal digits), **Network server device id**
   (the device id in The Things Stack), or **Custom scheme** (a name of your own and a value).
3. Type the value. A DevEUI is stored in upper case whichever way you write it.

An alias belongs to one device in the tenant. An inbound integration finds the device a message is
about by its alias. See [Inbound integrations](/guides/inbound-integrations#aliases).

## Creating many devices at once

**Bulk create** makes a batch of devices of the same type, numbered in sequence.

<GuideShot id="devices-bulk" alt="The Bulk create devices panel. It has a Device type picker, Count set to 10 (1–1000) and Start index set to 1, an ID template of device-{n:04d}, a Name template of 'Device {n}', and an empty External ID template with the placeholder VIN-{random}. A Preview box lists device-0001 Device 1 to device-0003 Device 3, an ellipsis, and device-0010 Device 10. The Create 10 devices button is disabled, with the note 'Choose a device type.'" />

- **Device type**: every device in the batch gets this type.
- **Count**: how many devices to create, from 1 to 1000.
- **Start index**: the first number to use.
- **ID template**: must include `{n}`, or `{n:0Wd}` to pad the number with zeros to
  width W. `device-{n:04d}` gives `device-0001`, `device-0002`, and so on.
- **Name template** (optional): may use `{n}` or `{n:0Wd}`.
- **External ID template** (optional): your own business id for each device. It may also use
  `{random}` for a random id per device. When you create more than one device, it must include
  `{n}`, `{n:0Wd}` or `{random}`, so that each device gets a different id.

The **Preview** box shows the first and last IDs and names the batch will get. Check it, then
choose **Create N devices**.

## Importing devices from a CSV file

**Import** creates devices from a CSV file. Use it to load a fleet you already list in a
spreadsheet, or a file your manufacturer supplied.

<GuideShot id="devices-import" alt="The Import devices from CSV panel. A Credentials control offers None (selected) and Factory credentials, with the hint 'Create the devices only. Add credentials afterwards.' Below are the limits 'A CSV file up to 5 MiB and 10000 rows, with a header row. UTF-8; comma, semicolon or tab separated.', a Choose a CSV file button, an 'Or paste the rows' text box with an example header and row, and a Use pasted rows button." />

1. Under **Credentials**, choose **None** to create the devices only, or
   **Factory credentials** to create each device together with the credential your factory
   supplied for it.
2. Choose a CSV file with **Choose a CSV file**, or paste the rows and choose
   **Use pasted rows**. The file needs a header row, and can hold up to 10,000 rows and 5 MiB.
3. Under **Map the columns**, check which column of your file feeds each field. The ID column
   must be mapped, and every row needs a device type: map a type column, or choose a
   **Device type for the whole file**. With **Factory credentials**, the credential type and
   credential id columns must be mapped too. A preview shows the first rows as they will be sent.
4. Choose **Check the file**. This is a dry run: the server decides every row exactly as the
   real import would, and creates nothing.
5. Read **What an import would do**. Each row has an outcome: **Created**,
   **Already exists**, **Conflict**, **Invalid** or **Refused**, with details for anything
   that is not created. You can filter the rows by outcome.
6. Choose **Import N devices**, where N is the number of rows the check found would be
   created. A progress bar shows how far it has got.
   **Stop after this batch** stops cleanly between batches. Importing the same file again
   carries on where it stopped.
7. When it finishes, the summary says how many devices were created, how many already
   existed and how many need attention. **Download results** saves every row's outcome, and
   **Download failed rows** saves just the rows to fix. Fix them and import that file. Devices
   that were already created are reported as existing and left alone.

With **Factory credentials**, the file carries secrets. The console sends them when you check
the file and again when you import it. It never displays them or includes them in the results.
It clears them from the page when the import ends. The file itself is your responsibility.

The columns, the credential modes and every outcome are described in full in
[Importing devices from CSV](/guides/importing-devices).

## Exporting the list

**Export CSV** downloads every device in the list as a CSV file. The file has the ID, name,
type, type ID, description and creation time of each device, with times in ISO-8601 format.
It does not include the live status. The headers match what **Import** expects, so an exported
file can be imported again as it is.

While the export runs, the button shows how many rows it has collected, with a
**Cancel export** button. A message confirms how many rows were exported. An export stops at
10,000 rows. If it reaches that limit, the console tells you that the file holds only the first
10,000.

## Disabling and enabling a device

Disabling a device cuts it off without deleting it. Use it to quarantine a device that is
misbehaving or may be compromised, and enable it again when it is fixed.

Open the device and choose **Disable** at the top right. The console asks you to confirm. While
the device is disabled:

- its events are discarded instead of stored, and they do not come back when you enable it;
- it cannot open a new connection, and a connection it already has is ended (if the platform
  cannot confirm that, the disable is saved and you are told to repeat it). When that connection
  ends, the device shows as disconnected;
- new commands to it are refused;
- commands that were already queued for it are **held**: they are neither sent nor cancelled.

Its data, credentials and configuration are kept. A disabled device has a **Disabled** badge on
its page and in the device list.

When commands are being held, the device's **Commands** tab shows how many, for example
"2 queued commands held while this device is disabled". They can go out after you
enable the device, or lapse at their own expiry time. If they should never be sent, choose
**Cancel all**. A command that was already sent cannot be recalled.

To bring the device back, choose **Enable**. Its events are stored again, and it can connect and
receive commands.

The full list of what disabling does, including configuration and alarms, is in
[Disabling a device](/guides/device-credentials#disabling-a-device).

## What deleting a device does {#deleting-a-device}

Deleting a device cannot be undone. The device, its credentials, aliases, attributes, group
memberships and relationships are removed at once. Its ID stays reserved for a while; see
[when the device ID can be used again](#reusing-a-deleted-device-token). A new device with the same ID starts with none of the old device's records:

- **Live state, latest readings and position** are removed. Members of the new device's owner do
  not see the old device's last position or readings.
- **Commands** the platform still held for the old device (queued, held or parked) are cancelled.
  A command created for the old device is never sent to the new one, including one already handed
  to a transport and not yet confirmed. Commands you send to the new device go out as usual.
- **Update assignments** that were pending for the old device are ended, and their rollout targets
  show as cancelled. The new device is not offered them and cannot download their artifacts.
- **Alarms** raised on the old device are deleted, and its detection rules forget their state, so
  the new device's first matching reading raises a new alarm. Each alarm that was still active
  ends with a clear that says the device was deleted, so its notifications stop escalating.
- **Event history** is kept. Events the platform received from the old device stay stored, but they
  are no longer listed under the customer, area or asset the device belonged to. Events the new
  device sends are listed as usual, even if the device reports them with a time before the delete.

The services learn of a delete through the message broker. If the broker is unavailable, the
delete still succeeds and the other services catch up when it is back. Until then, the old
device's records can still be visible.

Records left behind by deletes made before this version are handled too. A periodic check removes
the live state of devices that no longer exist, and an update assignment made for an earlier
device at the same ID is not offered to the device that holds it now. Commands are cancelled
for deletes the message broker still retains when the upgraded service first starts, which covers
the last few days. A command waiting from an older delete is cancelled instead of sent when it is
older than the device that now holds its ID.

### When the device ID can be used again {#reusing-a-deleted-device-token}

After a device is deleted, ordinary reuse in the same tenant opens when a cleanup pass removes
the deletion record. Creates, imports, bulk creates, and automatic registrations return
`TOKEN_QUARANTINED` while the record exists. Cleanup waits for session shutdown and verifies the
deadline against the ingest streams' live retention settings. The retention window can last up to
about 21 days by default. With strict MQTT delivery, the window starts after the broker confirms
that the MQTT queue has drained. Any retry time shown is an estimate based on cached retention.
The refusal may omit that estimate.

Use a different ID for an immediate create. If you intend to reuse this exact ID early,
an operator with `device:write` can read `deletionGeneration` from `deviceTokenQuarantine`
and pass it with `overrideQuarantine: true` to `createDevice`. With dcctl, run
`dcctl device recover-token <token> --device-type <type-token> --deletion-generation <id>` with the instance and tenant sign-in
flags. The override is audited and still waits for session shutdown and any required strict MQTT drain.
For a deleted certificate device, see [certificate recovery](../concepts/device-certificates.md#certificate-reset-and-recovery).

### Limits {#deleting-a-device-limits}

- **Known limitation.** After explicit token recovery, an inventory report the deleted device sent
  before deletion can still update the new device's OTA inventory. Recover the token only after
  the old device has stopped reporting.
- A reading the platform accepted before the delete, but processed after it, can briefly bring
  back the old device's live state. If no device holds the ID, the periodic check removes it.
  If a new device was created at the ID, its first reading replaces it, and a reading of the
  old device is never applied to the new one.
- Before re-sending a notification for an alarm, the platform checks that the alarm still exists.
  If that check fails, the notification is sent anyway, so an outage cannot silence a real alarm.
  See [Alarms of a deleted device](../guides/notification-channels.md#deleted-originator).
- During an upgrade, while old and new service versions run side by side, a delete handled by an
  old version follows the old behaviour until that version is replaced. See
  [Releases and upgrades](../deployment/releases-and-upgrades.md#v170-upgrade).

## The device page

Select a device in the list to open its page. The header shows the device's name, its ID
(with a copy button), its type and, when it is disabled, a **Disabled** badge. It also shows whether the device is online and
since when, its last report, and its customer and area. The star adds the device to your favourites. On the
right are **Start maintenance**, **Disable** (or **Enable**) and **Delete**. Deleting a device cannot be undone.

The page has six tabs. A tab with several sections shows them one below the other: select a section's title to open or
close it. A section loads when you first open it, and keeps what you typed while it is closed.

| Tab | Sections |
| --- | --- |
| **Overview** | What needs attention now |
| **Readings and events** | The stored event history |
| **Alarms** | The alarms raised on the device |
| **Commands** | **Commands**, **Configuration**, **Updates** |
| **Connection** | **Connectivity**, **Credentials**, **Send data**, **Gateway**, **eSIM**, **Replacement** |
| **Details** | **Basic**, **Assignment**, **Facets** |

You may not see all of them: **Credentials**, **Send data** and
**Replacement** need permission to change devices, and **Updates** appears only when your installation runs the
update service and you are allowed to see updates. **Alarms** needs `alarm:read`. Members limited
to part of the tenant do not see **Assignment**, **Gateway**, **Facets** or **Configuration**.

### Overview {#device-overview}

Open a device with `device:read`. **Overview** shows its connection state, latest readings, active alarms, location, pending work and recent activity as your role permits. Readings need `state:read` and their history needs `event:read`. Commands need `command:read`, configuration needs tenant-wide `device:read`, and updates need `artifact:read` and the update area. Reported locations need `location:read`. Either `location:read` or `location:installed:read` permits the installed position.

The summary starts with four readings and shows up to six recent activity items. Each part links to its tab for more detail. With `alarm:read` you can see the active alarms. With `alarm:write` you can also choose **Acknowledge** on an unacknowledged alarm.

<GuideShot id="device-detail-overview" alt="The Overview tab of Lobby thermostat. Current readings shows cards for co2, humidity, setpoint and temperature, each with its value, its age and a trend line of the last 6 hours. Beside it, Active alarms reads No active alarms, and Pending work lists a configuration awaiting confirmation and a queued firmware update. Below are the Location, Building 1, and Recent activity with the latest measurements." />

#### Why is this device silent? {#device-silence}

While a device is offline or has never reported, **Overview** starts with **Why is this device silent?** It follows a reading from the device to the stored value and stops at the first problem, with a link to the place that solves it:

1. the device is enabled;
2. it has a valid credential;
3. it is connected;
4. none of its events was rejected since its last stored reading, in the last 7 days at most, or in the last 24 hours when no reading is stored;
5. none of its metric keys was discarded after its last stored reading.

A connected device shows the section only when no reading of it was stored for ten minutes and its events are rejected. A device that was active in the last ten minutes and has never had a stored reading, such as a tracker that sends only positions, does not show it. A missing or expired credential is only a possible reason, because an integration may send for the device, so the later checks still run. A check the console cannot make says **Not checked** and why. A device behind a gateway uses the gateway's credential, for example, and a connection that does not signal its end cannot be called lost. The checks of the credential and of rejected events need `device:write`. When it finds no problem in the checks it could make, it names the ones it could not, and offers **Retry** for those that failed. Then look on the device's side: its power, its network or the address it sends to.

<GuideShot id="device-silence" alt="The Overview tab of Boiler room thermostat, which has never reported. Why is this device silent? lists five checks: it is enabled, it has a valid credential, its connection could not be checked, no event of it was rejected in the last 24 hours, and its metric keys could not be checked. The conclusion suggests checking the device's power, network and the address it sends to, and links to How to send data." />

### Basic

**Basic** holds the device's type, ID, name and description.

<GuideShot id="device-detail-basic" alt="The device page for Lobby thermostat, ID bp-therm-001, of type Building Pulse Thermostat. The header shows that it is Online and since when, its last report, its customer and its area. A filled star, Start maintenance, Disable and Delete are at the top right. The tabs are Overview, Readings and events, Alarms, Commands, Connection and Details. In Details the Basic section is open, with Name, the Device type, a greyed-out ID field, Description, Aliases and a Save changes button." />

You can change the type, name and description, then choose **Save changes**. The ID cannot
change.

### Assignment

**Assignment** links the device to the customer, area or asset it serves. It organizes the
device's data. It does not decide whether the device may report: a device with no assignment
still reports.

<GuideShot id="device-detail-assignment" alt="The Assignment section. At the top are a Target type picker set to Customer, a Target picker reading 'Select a target…' and an Assign button. Below, a table lists three assignments with an Unassign button each: asset bp-hvac-01, customer bp-acme and area bp-bldg-01." />

Choose a **Target type** (**Customer**, **Area** or **Asset**), pick the **Target**, and choose
**Assign**. A device can hold several assignments at once. **Unassign** removes one. Events the
device already reported keep the assignments they were recorded with.

See [Managing device assignments](/guides/managing-assignments).

### Gateway

**Gateway** shows the gateway this device is behind and the devices behind this device.
With permission to change devices, enter a **Gateway device ID** and choose **Assign gateway**,
or **Move** to change an existing gateway. **Clear gateway** removes the relationship; the old
gateway's next publish for this device is refused. A gateway cannot itself be behind another gateway.

### Facets {#facets}

**Facets** holds the values that describe this device, such as the zone or floor it is on.
**Browse** and dynamic groups find devices by these values.

<GuideShot id="device-detail-facets" alt="The Facets section. Under 'Facet values' are two facets, Zone (STRING) set to lobby and Floor (LONG) set to 1, each with Save and Clear buttons. Under Zone is the note 'Changing this value moves this entity in or out of: Rooftop units'. Below, 'Other attributes' lists schedule (SHARED, STRING, weekday-standard) and setpoint (SHARED, DOUBLE, 22.5), each with a Delete button, and an Add attribute button." />

- **Facet values** lists the facets your tenant has declared. Enter a value and choose
  **Save**, or **Clear** it. When a value decides membership of a dynamic group, the section tells
  you which groups a change would move the device in or out of.
- **Other attributes** lists everything else stored on the device. You can add a shared
  attribute with **Add attribute**, and delete one. Values the device reports (**CLIENT**) or the
  platform sets (**SERVER**) are shown for reference only. Shared attributes are also where a
  device's [configuration](#configuration) values live.

Facets and Browse have their own chapter.

### Connectivity

**Connectivity** shows whether the device is connected, and its most recent readings.

<GuideShot id="device-detail-connectivity" alt="The Connectivity section. It shows an Online badge, Presence source 'Inferred from activity', and the rows Last presence report, Last connect, Last activity and Last disconnect, whose times are hidden in this screenshot. The Presence timeline reads 'No connect or disconnect has been reported for this device.' Latest readings lists the measurements co2, humidity, setpoint and temperature, with their values and update times hidden." />

- The badge says **Online**, **Disconnected** or **Offline**.
- **Presence source** says how that is known. **Reported by the transport** means the
  connection itself told DeviceChain. **Inferred from activity** means DeviceChain judged it from
  how recently the device sent something.
- **Last connect**, **Last activity** and **Last disconnect** give the times.
- **Latest readings** lists the last value of each measurement, and when it arrived.

When an inferred device has gone quiet, the section adds a "No recent activity" note: it has not
sent anything for a while, which a healthy device on a slow schedule can also look like.

A device whose profile declares a position, or that has reported one, also gets a
**Last known position** section, with its latitude, longitude and, when reported, elevation,
accuracy, speed and heading. The thermostat in the screenshot does neither, so the section is not
shown.

### Readings and events {#events}

**Readings and events** is the device's stored event history, newest first, 25 to a page. Above the table you
can narrow it:

- **Time range**: the last hour, 24 hours, 7 days or 30 days, all time, or a custom range. A custom
  range includes both ends, and its **To** covers the whole minute it names. Times are in your time
  zone.
- **Event types**: select one or more types, such as **Alert** or **Location**. **All types**
  clears the selection.
- **Recorded against**: choose **Asset**, **Area**, **Customer** or **Group** and enter its ID to
  see only the events recorded while the device was assigned to that entity.

Pages are read up to the moment you chose the range, so new events do not shift the rows while you
page through them. Select **Refresh** to include events that arrived since. Changing any filter
returns to the first page.

<GuideShot id="device-detail-events" alt="The Readings and events tab. At the top are the time range, with All time selected, and a Refresh button, then the event types, with All types selected, and the Recorded against filter, set to Anything. Below, a table with the columns Occurred, Type and Source. Each row shows the type Measurement and the source http1, with the times hidden in this screenshot." />

Each row shows when the event occurred, its type (such as **Measurement**) and the source it
arrived through. **Monitor → Event history** searches the same way across every device you
can read, with a filter for one device.

### Alarms

**Alarms** lists alarms raised on this device, 10 per page, refreshing every 30 seconds.
With `alarm:write`, you can acknowledge an active, unacknowledged alarm here. The link above
the table opens the tenant alarm list for the other alarm actions.

### Commands {#commands}

**Commands** is where you send a command to this one device, and follow the commands already
sent to it.

<GuideShot id="device-detail-commands" alt="The Commands section of the Commands tab, with Configuration and Updates closed below it. A Command picker reads 'Select a command', with the hint 'The commands this device's published profile declares.', and an Issue command button that is disabled. Below, a table with the columns Queued, Name, Status and Result shows one command, set-setpoint, with status Sent and no result yet." />

The **Command** picker offers the commands the device's profile declares. Pick one, and the
console shows a form for its parameters.

<GuideShot id="device-commands-parameter-form" alt="The Commands section with 'Set temperature setpoint (set-setpoint)' chosen. Two parameter fields appear: setpoint, marked required, with the hint 'Target temperature · in Cel · 10–30', and mode, a picker reading 'Select a value' with the hint 'Operating mode'. The Issue command button is now enabled." />

Fill in the parameters and choose **Issue command**. The form checks each value against the
profile, for example the allowed range, before anything is sent. If the profile declares no
commands, you can type any command name and an optional payload instead.

The table below lists the device's commands with their status, such as **Queued**, **Sent**
or **Successful**, and the result the device reported. A command that has not reached the device
yet (**Queued**, **Held** or **Parked**) has a **Cancel** button. A command that has been sent
cannot be cancelled.

What each status means is explained in [Commands](/concepts/commands#command-lifecycle),
and [Sending a command](/guides/sending-commands) covers sending and following one. To send
a command to many devices at once, use a command batch.

### Configuration {#configuration}

**Configuration** shows the settings DeviceChain keeps for the device to apply, and whether
the device has applied them.

<GuideShot id="device-detail-configuration" alt="The Configuration section. A Pending badge and the text 'Revision #3 is waiting to be applied; the device has not reported a revision.' Below are Desired revision #3 with its sha256 digest, Reported revision 'Never reported', and dashes for Report status, Reported and Last synchronized. A Declared keys table lists setpoint (DOUBLE), schedule (STRING) and reportIntervalSeconds (LONG) with descriptions. 'Undeclared shared attributes' shows floor and zone. Then come the Desired document, a line of JSON with schedule and setpoint, the Copy from another device picker and the Revision history." />

A device's configuration is a small document built from its shared attributes. Only the keys
its profile declares are included. Each change makes a new numbered **revision**, which is sent
to the device.

- The badge at the top says whether the device is up to date. **In sync** means it has applied
  the latest revision. **Pending** means a revision is waiting to be applied. **Out of date**
  means the values have changed since the latest revision. A new revision is made when a
  declared key is next written or the device next synchronizes.
  **No revision yet** means nothing has been made.
- **Desired revision** is the latest one, and **Reported revision** is the one the device last
  said it holds. **Report status** is what the device did with it: **Received**, **Applied**
  or **Rejected**. When the device rejects a configuration, its reasons are listed.
- **Declared keys** lists the keys the profile declares, from its active published version.
  You change their values as shared attributes in the [Facets](#facets) section.
- **Undeclared shared attributes** are shared attributes the profile does not name. They are
  never sent to the device.
- **Desired document** is the exact document the device is sent.
- **Revision history** lists the device's revisions, newest first, with who made each one.

You can put a device back to an earlier configuration, or give it another device's. In both
cases the console shows a preview first, and nothing changes until you choose **Apply**.

To restore an earlier revision, choose **Restore** on its row in **Revision history**.

<GuideShot id="device-configuration-restore" alt="The Configuration section scrolled down. A 'Restore revision #2' preview reads 'Applying changes 1 key. It creates a new revision and sends it to the device; earlier revisions are kept unchanged.' Its table has the columns Key, Current, After and Change: schedule stays weekday-standard, and setpoint goes from 22.5 to 21, marked Changed. Apply and Cancel buttons follow. Below is the Revision history table with revisions #3 and #2, their digests, creation times and the user who changed them, and a Restore button on #2." />

To copy another device's configuration, pick the device under **Copy from another device** and
choose **Preview changes**. The copy takes that device's latest revision.

<GuideShot id="device-configuration-copy" alt="The Copy from another device section with Rooftop AHU 1 return air chosen. A preview titled 'Copy the configuration of “bp-therm-002”' reads 'Applying changes 3 keys.' Its table shows reportIntervalSeconds added with 300, schedule removed, and setpoint changed from 22.5 to 19.5. Apply and Cancel buttons follow." />

The preview lists every key with its **Current** value, the value it will have **After**, and
whether it is **Added**, **Changed** or **Removed**. Applying makes a new revision and sends it to
the device. Earlier revisions are kept unchanged. The change is refused if this device's profile
does not declare every key the configuration carries.

How a device receives and reports its configuration is described in
[Restoring or copying a configuration](/guides/connecting-a-device#restore-copy-configuration).

### Updates

**Updates** shows the over-the-air update assigned to the device, and its update history. It is
covered in the over-the-air updates chapter.

### Credentials {#credentials}

**Credentials** holds what the device uses to prove who it is when it connects.

<GuideShot id="device-detail-credentials" alt="The Credentials section for Rooftop AHU 2 return air. At the top, a form with a Type picker set to Access token, an Access token field with a Generate button, and an Add credential button. Below, a table lists two credentials, both enabled: MQTT password with the id rooftop-ahu-2 and the note 'Password is set. It cannot be shown.', with Set new password and Delete buttons; and Access token with the note 'Access token is set. It cannot be shown.', with Set new token and Delete buttons." />

There are three types:

- **Access token** (`ACCESS_TOKEN` in the API): the device presents a token. Paste your own or choose
  **Generate**. **Set new token** replaces it later.
- **MQTT password** (`MQTT_BASIC`): the device connects with a username and password.
- **X.509 certificate** (`X509_CERTIFICATE`): the device presents a client certificate. You register the certificate and name the trust anchor it must chain to (see [Provisioning and trust anchors](./provisioning-and-trust-anchors.md)).

Choose the **Type**, fill in the fields and choose **Add credential**. A device can hold more
than one credential. **Delete** removes one, after which the device can no longer authenticate
with it.

An MQTT password is shown only once: right after you add the credential, or after you choose
**Set new password** to change it. The platform keeps only a one-way digest, so it can never
show the password again.

<GuideShot id="device-credentials-shown-once" alt="The Credentials section with a highlighted box titled 'New password set'. It reads 'Copy it now. You won't see this password again; the old one no longer works.', then shows the username rooftop-ahu-2 and the new password, hidden in this screenshot, with a copy button, and a Done button." />

Copy the password and give it to the device, then choose **Done**. When you set a new password,
the old one stops working as soon as you save.

See [Device credentials](/guides/device-credentials).

### Send data {#send-data}

**Send data** builds a ready-to-run command that sends the device its first measurement: a
`mosquitto_pub` for MQTT, or a `curl` for HTTP. Choose the transport, and the credential if the
device has more than one, then copy the command with the copy button.

The command uses the device's token and credential (for an access token it shows `<access-token>` in place of the token, which the console cannot read back: paste the one you issued, or replace the token if it is lost), and the metrics in the **published** version
of its profile, with example values the profile accepts. A metric that exists only in the draft is
not used, because the platform checks readings against the published version. When the published
version has no metric the example can use, the command sends an undeclared reading instead, which
is stored as long as its value is a number. At most eight metrics are included.

The commands are written for a POSIX shell such as bash or zsh. On Windows, run them in WSL or
Git Bash: PowerShell and `cmd.exe` read the quoting and the line breaks differently, so the
command would not send what it shows.

The console cannot know some values, so the command leaves a placeholder for each:

| Placeholder | Replace it with |
| --- | --- |
| `<instance-id>` | The instance id chosen when the instance was installed. It is the instance's Kubernetes namespace without the `dci-` prefix. |
| `<mqtt-host>` | The host the MQTT listener is exposed on. The listener uses TLS, so save the instance CA certificate as `instance-ca.crt`. |
| `<ingest-host>` | The host of the HTTP ingest listener, port 8081. A default install does not expose it outside the cluster, apart from the inbound-integration webhook at `/api/integrations/{tenant}/{integration}` on the instance's HTTPS address; see [Your First Device](/quickstart/first-device#5-open-a-path-to-the-ingest-endpoint). |
| `<password>` | The password of an `MQTT_BASIC` credential. It is shown only once, when it is set. If it is lost, set a new one in the **Credentials** section. |

The section offers no command when the command could not work, and says what to fix instead:

- The device is **disabled**. A disabled device's events are discarded when they arrive.
- The device has no enabled, unexpired **Access token** or **MQTT password**. Add one under
  **Credentials**. The sample commands cannot use an X.509 certificate.

A device that is not assigned to anything can send data; its events are stored.

Like **Credentials**, the section needs permission to change devices.

A `202` from HTTP, or an MQTT acknowledgement, means the event was received, not that it was
stored. Look for it on the **Readings and events** tab.

See [Connecting a Device](/guides/connecting-a-device).

### Replacement

**Replacement** is for swapping the hardware: a unit has failed and a new one takes its place.
The device keeps its identity, history, alarms, assignments and group membership. Two things
change: every credential the old unit could use is disabled and a new one is issued for the new
unit, and the old unit's [eSIM inventory](#esim-inventory) is cleared until the new unit reports
its own or an operator records it.

Enter a reason and, if you have it, the new unit's serial number, then select **Replace unit**. The
new credential is shown once, so copy it before you leave the page. Before the new unit takes over,
the platform closes the commands and firmware updates meant for the old unit and ends its connection.
This can take a few minutes.

- **If the page asks you to accept something**, read the message. In a tenant that does not enforce
  claims, the platform cannot rule out everything meant for the old unit, such as a command it fetched
  over HTTP before the replacement. Enter a reason, tick the box and select **Replace unit** again.
  The history records that you confirmed it. If the message lists firmware messages that have not
  ended, wait and try again. If you cannot wait, first stop the node of each pod the message names and
  delete the pod: otherwise firmware meant for the old unit may still reach the new one. Then confirm
  every listed ticket through the API. A ticket is not accepted while its pod still exists.
- **If a replacement stops part way**, the device receives no commands or updates until it is
  finished. Open the section and select **Replace unit** again. Anyone who may change devices can do this.
  For about two minutes after device-management restarts, the platform can refuse; then try again.
- **Remove the old unit from its LwM2M or Sparkplug adapter first**, if it uses one. Otherwise its
  readings keep arriving as this device.
- **A device that was replaced before v2.0 cannot be replaced again.** Register the new hardware as a
  new device.
- **Replacement needs update-management**, which the default installation includes, and the platform's
  own MQTT broker with device authentication.
- **Replacement also needs the writer census**, which is off by default. Without it, the platform
  refuses every replacement, also a confirmed one, and changes nothing. A platform operator
  [turns the census on](../guides/enforcing-control-holds.md#census). It needs Kubernetes 1.30 or
  newer and the release images that `dcctl` installs.

Do not put new hardware behind an existing device by issuing it new credentials yourself. That
skips the closure a replacement performs: commands and updates meant for the old unit can still
reach the new one, and the old unit's eSIM inventory stays on the device. To contain a failed or
lost unit, choose **Disable** on its device page and confirm. The platform blocks new connections and discards
incoming events. It holds queued commands, which can still go out when you enable the device again.

After a replacement, a reading that the old device sent with QoS 2, or that your own broker held back,
can still start a rule for the new device.

<GuideShot id="device-detail-replacement" alt="The Replacement section for Boiler room thermostat. A form asks for a reason and the new unit's identifier above a Replace unit button. Below it, the history reads 'This device has never been replaced.'" />

The table lists earlier replacements: when, by whom, why, the new unit and how many credentials
were retired.

## Related

- [Device types and profiles](/user-guide/device-types-and-profiles)
- [Domain model](/concepts/domain-model)
- [Device presence](/concepts/device-presence)
- [Commands](/concepts/commands)
- [Importing devices from CSV](/guides/importing-devices)
- [Device credentials](/guides/device-credentials)
- [Managing device assignments](/guides/managing-assignments)
- [Connecting a device](/guides/connecting-a-device)
- [Inbound integrations](/guides/inbound-integrations)

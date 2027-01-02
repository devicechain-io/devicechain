---
title: Board reports
sidebar_position: 18.5
---

import GuideShot from '@site/src/components/GuideShot';

# Board reports {#board-reports}

A **board report** is a published dashboard sent by email on a schedule: every Monday morning, on the first of the month, every day at the end of a shift. This chapter shows how to set one up, how to stop one you no longer want, and how to find out why somebody did not get it. Board reports are a preview and may change in a minor release.

The mail covers the dashboard's latest-value cards, gauges and time-series charts that show one device. It lists each of their measurements, with its lowest, average and highest value over the period and the change against the period before. A PDF is attached that draws the course of each one over the period, for printing or filing. Other widgets with data, such as maps, tables and heat maps, are left out, and the mail names them. A report covers at most 50 measurements, and at most 20 in one widget; a widget beyond either limit is left out and named too.

The PDF draws Latin, Greek, Cyrillic and Chinese text. If a name in the report uses other characters, such as Arabic or Korean, the report is sent without the PDF and says so. The same happens in the rare case that one report mixes Chinese with letters that the Chinese font lacks, such as the Polish *Ł*.

## Before you start {#before}

- **Your platform operator enables board reports for the tenant.** Until then the page says so, and no report can be created.
- **The tenant needs an SMTP channel** with an encrypted connection. See [Configuring notification channels](../guides/notification-channels.md#create-an-smtp-channel).
- **Your role needs `report:write`** to create a report. To pick a channel from a list it also needs `notification:read`, and to send the report to anybody but yourself it needs `member:read`.

A member whose access is limited to some customers or groups cannot create or receive board reports.

## The list {#list}

Choose **Monitor → Board reports**. You see the reports you set up and the ones you receive. A member with both `member:write` and `report:write` sees all of them.

| Column | Meaning |
| --- | --- |
| **Owner** | The person whose rights the report is read with. |
| **Schedule** | When it is sent, in the report's own time zone. |
| **Next sending** | The next time it is sent, in your own time zone. A dash means that nothing is planned. |
| **Status** | **Active**, **Paused**, **Paused by an administrator**, or **Must be saved again** (see [below](#renew)). **Stopped for you** means that you do not receive it. |

<GuideShot id="board-reports-list" alt="The Board reports page with one report, Lobby climate, weekly, for the dashboard lobby-climate. It shows the owner's address, the schedule Monday at 07:00 (America/Chicago), the next sending and an Active badge, with a menu button at the end of the row. A New report button is at the top right." />

## Create a report {#create}

1. Choose **New report** and give it a name and an ID.
2. Pick the dashboard. Only published dashboards are offered, and each sending uses the version published at that time.
3. Choose how often it repeats: **Daily**, **Weekly**, **Monthly**, or **Custom** for a cron expression. A report is sent at most once a day.
4. Set the time and the time zone. A monthly report set to the 29th, 30th or 31st is not sent in a month without that day.
5. Check the period covered: 1 day, 7 days or 31 days. Choosing **Daily**, **Weekly** or **Monthly** sets the matching one, and you can pick another.
6. Pick the mail channel and the recipients, at most 20. Tick **Attach CSV files (Preview)** if they should also get [CSV files](#csv-files).
7. Choose **Create report**, then **Send me a test** in the report's menu to see it as it will look. A test goes to you alone, at most five times an hour.

<GuideShot id="board-report-new" alt="The New report drawer, filled in: Name Lobby climate, monthly, the ID made from it, the dashboard Lobby climate, Repeat set to Weekly, Time 7:00 AM, Weekdays Monday, a time zone, Period covered 7 days and the mail channel Facilities mail. Below are the recipient's address, a note that everybody on the list gets the same report, and a Create report button." />

:::warning The recipients see what you may see
The report is read with **your** rights at the time it is sent, and everybody on the list gets the same mail. Do not add somebody who should not see those readings.
:::

A recipient gets the report only while they are an enabled member who can see the whole tenant. The test tells you who on the list would get nothing.

## CSV files {#csv-files}

Tick **Attach CSV files (Preview)** on a report to have each sending, and each test, carry the numbers as files you can open in a spreadsheet. The box is not ticked unless you tick it. The list shows **CSV files** beside the schedule of a report that has it on.

A CSV file holds **one value per time interval, not every single reading**: for each interval the lowest (`min`), average (`mean`) and highest (`max`) value, and how many readings it had (`count`). The interval is 15 minutes for a period of 1 day, 2 hours for 7 days and 6 hours for 31 days. The first and last interval are cut to the period covered.

**All recipients get the same files**, read with the owner's rights, like the rest of the mail.

There is one file for each widget that has numbers, named like `widget-003-2027-01-01.csv`: the widget's position on the dashboard and the last day of the period in the report's time zone. A file is UTF-8, comma separated, and times carry their offset. Text that a spreadsheet could run as a formula starts with an apostrophe. The first rows look like this:

```text
widget,device,measurement,unit,start,end,min,mean,max,count
Lobby temperature,lobby-1,temperature,°C,2027-01-01T00:00:00-06:00,2027-01-01T02:00:00-06:00,20.5,21.25,22,24
Lobby temperature,lobby-1,temperature,°C,2027-01-01T02:00:00-06:00,2027-01-01T04:00:00-06:00,20,20.75,21.5,24
```

What the files leave out:

- the single readings, and measurements that hold text;
- the widgets the mail leaves out, and the dashboard's detail views;
- widgets with no numbers in the period.

The files are attached all together or not at all. None are attached, and the mail says why, when there are no numbers in the period, or when the files would go over one of these limits: 20 files, 10,000 rows in all, 1 MiB for one file, 2 MiB for all files, or 10 MiB for the whole email. The mail and the PDF are still sent.

Each save keeps the box as you see it, so a change of recipients does not turn the files off. Ticking it applies to the sendings after that save. During an upgrade the option may be missing for a short while, and saving a report then turns the files off.

## Change, pause or delete a report {#change}

Choose the report's name to change it. Saving makes you its owner, so if you save a colleague's report it then shows what *you* may see.

**Pause for everybody** stops the report until it is saved again, and **Delete** removes it with its history. You can do both to your own reports even after you lost `report:write`. For somebody else's report you need `member:write` and `report:write`.

## Stop receiving a report {#stop}

Choose **Stop sending it to me** in the report's menu. The others still get it. Only you can undo this, with **Send it to me again**: the owner cannot, not even by taking you off the list and adding you again.

## Save it again when asked {#renew}

A report runs on its owner's permission, which lasts 180 days from the last save. In the last 14 days the list shows **Save again by** with the date. Open the report and save it to renew the permission. If it has ended, nothing is sent until you do.

## Why somebody did not get it {#history}

If you own the report or have both `member:write` and `report:write`, you can choose **History** in the report's menu. It shows the sendings of the last 90 days, what became of each, and one line for each recipient. After an outage, the sendings that were missed are added, for at most the last 31 days, and only the newest of them has lines for the recipients.

| Status | What happened |
| --- | --- |
| **Sent** | The mail server accepted the mail. If it bounces later, the bounce goes to the channel's From address. |
| **Partly sent** | Some people did not get it because of a fault. The lines say who and why. |
| **Failed** | Four attempts in about an hour failed. |
| **Not confirmed** | The connection to the mail server ended before it answered. The mail may have arrived, so it is not sent again. |
| **Not sent** | It was not to be sent to this person, or to anybody. The reason is given where your role may see it. |
| **Missed** | The report could not be sent within 12 hours of its time, for example during an outage. |

## Related {#related}

- [Dashboards](./dashboards.md): building a dashboard and publishing it.
- [Members, roles and customer users](./members-roles-and-customer-users.md): giving a role `report:write`.
- [Configuring notification channels](../guides/notification-channels.md): the SMTP channel a report is sent through.

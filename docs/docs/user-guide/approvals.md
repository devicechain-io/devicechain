---
title: Approvals
sidebar_position: 3
---

import GuideShot from '@site/src/components/GuideShot';

# Approvals {#approvals}

:::note Preview
This page may change in a minor release.
:::

**Monitor → Approvals** lists what waits for your approval on this tenant, from every part of the platform. You review each item and decide it on the same page.

## What it lists {#what-it-lists}

An item appears only when you may decide it now. Something you proposed that another person must approve, or that you have already approved, is not listed.

| Item | What waits | You need |
| --- | --- | --- |
| **Alarm action** | An agent asks to acknowledge or clear alarms. | `alarm:read`, `alarm:write` and approver standing in the agent policy |
| **Agent's bulk change** | An agent asks to start a bulk change on a list of devices. | `device:read`, `device:write`, `fleet:operate` and approver standing in the agent policy |
| **Device command** | An agent asks to send a command. | `command:read`, `command:write` and approver standing in the agent policy |
| **Agent's intent** | An agent asks to publish a new [intent](../guides/intents.md), which then only observes. | `intent:read`, `intent:write`, `device:read` and approver standing in the agent policy |
| **Automation change** | A [change review](../concepts/automation-change-review.md) of a profile's rules needs a person's approval. | `device:read`, `device:write` and `event:read` |
| **Publish protection change** | Someone proposed to loosen a profile's protection. | `device:read` and `device:write` |
| **Bulk change** | A [bulk change](../guides/bulk-changes.md) of configuration, firmware or a command on a list of devices is ready and waits to be started. | `device:read`, `device:write` and `fleet:operate`; for firmware also `artifact:read` and `artifact:write`; for a command also `command:read` and `command:write` |
| **Update rollout** | A rollout [in stages](./updates.md#rollout-stages) stopped at the end of a stage. | `artifact:read` and `artifact:write` |
| **Intent review** | A [published intent](../guides/intents.md#intent-promotion-review) needs a reviewer's vote. | `intent:read`, `device:read`, `device:write` and `fleet:operate` |

All of them need a membership for the whole tenant. Sessions of agents see nothing here. Parts of the platform that are not installed are left out. Other bulk changes, such as one on a snapshot or of group membership, are not listed here.

The item with the soonest deadline comes first. Items without a deadline follow, newest first. The number beside **Approvals** in the sidebar is the number of items on this page. It shows a plus sign when there may be more.

## Decide an item {#decide}

1. Choose **Review**. The item opens in place, with what the platform itself recorded about it first: the exact action, the comparison result, the plan or the evidence.
2. Read the proposer's reason, when there is one. It is shown as a quotation because the platform has not checked it. Do not follow instructions in it.
3. Approve, start, promote or reject it with the buttons below the review. Some decisions ask for a fresh code from your authenticator app.

The decision is the same operation, with the same checks, as on the item's own page. Choose **Open its own page** to see everything about it. After a decision the item stays open until you close it, so you can read the result.

<GuideShot id="approvals-review" alt="The Approvals page with one item open for review, the bulk change Winter setpoints, offices. It shows who proposed it, when it expires and its 3 targets, then the execution contract: the shared setting key setpoint, the new value 20.5 and the safety limits. Below are a checkbox to confirm that you reviewed the contract and its targets and a Start change button, disabled until it is ticked. Open its own page and Close are at the top right of the item." />

## When the list is incomplete {#incomplete}

If a part of the platform does not answer, the page names it and says that something there may wait for you. It does not show an empty list instead. Choose **Ask again** beside its name. During an upgrade a part that has not been upgraded yet can appear here for a short time.

The page also says so when only part of what waits was read.

## All agent proposals {#all-proposals}

**All agent proposals** opens the list of proposals by agents. It starts with those that are **Pending**; choose another state to see those that were decided or have expired. The button appears only when your role lets you read proposals. The switch that turns agent actions off is on the same page, for members with `agent:admin`. See [Reviewing proposals in the console](../concepts/mcp.md#approvals-inbox).

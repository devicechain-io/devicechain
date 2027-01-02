## DeviceChain 2.2: see what a rule would do before it goes live

DeviceChain 2.2 lets you try alarm rules on another device profile and test formulas on past readings. You can also see what the platform would do to keep a reading in range, then ask someone else to review the trial. And you can draw your buildings and see your devices in their rooms.

**[See what is new and how to upgrade from v2.1]({{upgrade-notes}})** · **[Install](https://docs.devicechain.io/deployment/bootstrap)**

### Five things to try first

1. **Reuse alarm rules (Preview, off by default).** Export rules from a published device profile. Match the readings on another profile, compare the rules side by side and add one at a time to the draft. The draft still needs approval before you publish it.
2. **Try a moving average (Preview).** In the formula editor, average a temperature over the last 15 minutes and try it on stored readings. Publishing these averages is off by default.
3. **Try an outcome intent (Preview, off by default).** Under **Operate → Outcome intents**, choose a device and a target range. See which adjustments the trial would make and why. After 24 hours of sufficient evidence, ask for an independent review. **In v2.2, outcome intents run trials and reviews only. They do not control equipment.**
4. **Draw a building (Preview, off by default).** Upload a picture of a floor, set its scale and trace the rooms. Publish the plan, place devices in their rooms and select one to see its readings and alarms. You can also view it in 3D and put it on a dashboard. Further switches add more floors, equipment and alarms for a room.
5. **See where devices spend time (Preview, off by default).** Draw a 3D corridor for alarms. On the geofence page, choose a height range and use the heat map to see where devices spent the most time.

### Upgrading from v2.1

- **No planned pause.** The upgrade is rolling. Back up both databases, the root key escrow and your values file first. With v2.2's `dcctl`, run `dcctl install` once per cluster with its original settings, then `dcctl upgrade` for each instance.
- **Older than v2.1?** Upgrade to v2.1.0 first.
- **Pause approvals of alarm proposals from agents.** After the upgrade, ask agents to preview and resubmit pending proposals. Approval now applies to the exact alarm occurrence you reviewed.
- **Retry affected requests during the rollout.** While v2.1 and v2.2 run together, some requests about device configuration, profiles or last locations can fail once.
- **Wait until every pod runs v2.2** before you turn on a new Preview. Check broker space first for gateway configuration and live averages. Turn on each Preview in its own upgrade.
- **Provider console (Preview).** Sign-in pauses during its separate upgrade. From v2.1.0, use v2.2.0's `dcctl fleet-manager provider upgrade`.

Read the **[upgrade notes]({{upgrade-notes}})** before you start.

### Also in this release

- **Edge gateways (Preview, off by default).** Devices behind a gateway can receive configuration and report back through it.
- **Dashboards.** Links open after single sign-on. On a phone, value cards show the whole number. Try the campus demo to follow water from the main to each building.
- **Console.** Device pages and alarm lists show familiar units such as °C. If a change review can't run, the Console tells you why. Signing out in one browser tab ends your session in the others.
- **Edge agents.** When you free disk space, the agent resumes forwarding saved events; local devices must reconnect. With `uplink.retireOn: accept`, one device over the ingest limit no longer holds up the others.

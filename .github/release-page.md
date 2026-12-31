## DeviceChain 2.1: plan changes across your fleet, and approve them in one place

DeviceChain 2.1 makes work on many devices easier to plan and safer to approve. Firmware can wait for the right moment, a new kind of device takes minutes to set up, and dashboards answer more questions.

**[See what is new and how to upgrade from v2.0]({{upgrade-notes}})** · **[Install](https://docs.devicechain.io/deployment/bootstrap)**

### Five things to try first

1. **Roll out firmware in stages.** Update a canary group first, then growing shares of the devices, with an approval in between. Add a maintenance window, in each device's own time zone if you like.
2. **Set up a new kind of device in one go (Preview).** Choose a template under Devices, change what does not fit, and approve the drafts it creates: a device profile, alarms and a dashboard.
3. **Open Monitor → Approvals (Preview).** Rollouts, bulk changes, automation reviews and proposals from AI agents wait on one page, the most urgent first.
4. **Try the new dashboard widgets.** See where water or energy goes with a flow diagram, compare up to 50 devices on a heat map, or play back a trip on a map.
5. **Let an AI assistant do the preparation (Preview).** Connected over MCP, it can show charts and device status, and propose a command or a bulk change. A person always decides in the Console.

### Upgrading from v2.0

- **No planned pause.** The upgrade is rolling. Run `dcctl install`, then `dcctl upgrade` for each instance, with v2.1's own `dcctl`.
- **Coming from v1.18?** Upgrade to v2.0.0 first.
- **Back up both databases first**, along with your root key escrow and values file.
- **Check your scripts.** CSV exports of devices, alarms and command batches have new column names.
- **Wait until every pod runs v2.1** before you use the new features, and upgrade the platform before your edge agents.

Follow the **[upgrade notes]({{upgrade-notes}})** from the top before you start.

### Also in this release

- **Console:** six clear sections on a device's page, a new Operate section, favourites (Preview), and an explanation of why a device is silent.
- **Edge sites:** see your edge agents, send commands to the devices behind them, and upgrade the agents from the platform (Preview).
- **Certificates:** renew with a new key, fetch revocation lists, and connect over HTTPS or LwM2M with a client certificate (Preview).
- **Operations:** calculated metrics are on by default, failed events can be replayed (Preview), and three more settings can be changed with `dcctl upgrade --values`.
- **Still in Preview and off until an operator turns them on:** intents that act on devices, dashboards by email, areas in three dimensions, and usage reports for a provider.

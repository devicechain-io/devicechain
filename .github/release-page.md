## DeviceChain 2.0: run your whole fleet from the Console

DeviceChain 2.0 is about the daily work of looking after devices. You can see what needs attention, find any device, change settings across many devices safely, and put it all on a screen other people can read.

**[See what is new, with pictures](https://devicechain.io/v2/)** · **[Install](https://docs.devicechain.io/deployment/bootstrap)** · **[Upgrade from v1.18]({{upgrade-notes}})**

### Five things to try first

1. **Start your day on Console Home.** Active alarms, recent disconnects, running changes and items waiting for your approval are on one page. Press Ctrl+K (⌘K on a Mac) to find any device, dashboard or page.
2. **Change many devices at once, with a way back.** Pick the devices, review the change, then follow, pause or abort it. You can also create a reversal for approval.
3. **Roll out firmware in steps.** Send it to one device first if you like, then continue at the rate you set.
4. **Build a dashboard from a template.** Choose one of eight starting layouts, run it as a timed show on a wall display, and let a new alarm interrupt the show.
5. **Share a dashboard with a link.** Once an operator turns sharing on, anyone with the link can view it, read-only, without signing in.

No devices yet? In an empty tenant, start the **live demo** on Console Home: 12 simulated cold storage sensors, a dashboard and an alarm, all in your browser tab.

### Upgrading from v1.18

This upgrade needs a planned pause. Four things to know:

- **The whole instance stops** while the databases move to v2.0. Telemetry sent during the pause may not be stored.
- **Back up both databases first**, along with your root key escrow and values file. Without them there is no way back to v1.18.
- **Use `dcctl upgrade`.** Every instance must already run v1.18.0. An instance installed directly with Helm has no supported in-place upgrade.
- **Some API clients and custom widgets need changes**, mainly OAuth scopes and widget imports.

Follow the **[upgrade notes]({{upgrade-notes}})** from the top before you start.

### Also in this release

- **Devices:** an overview page for each device, eSIM inventory, safer hardware replacement (off until an operator turns it on), and a Python SDK (Preview).
- **Dashboards:** fleet totals, fleet maps, detail views, period comparison, and layered or glass looks.
- **Console:** works on phones and with the keyboard alone, and now covers German under the compatibility policy.
- **Operations:** a guided terminal installer, and `dcctl doctor` to check an installation.
- **Still in Preview:** control enforcement, intent promotion review and activation, and the optional Fleet provider.

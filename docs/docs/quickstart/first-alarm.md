---
title: Your First Alarm
---

# From nothing to your first alarm {#first-alarm-quickstart}

You start with an empty machine and end with a device whose reading shows on a dashboard and raises
an alarm. You do the work in the web console, with a few commands in a terminal. You need no
hardware: a `curl` command plays the device.

[Your first device](./first-device.md) covers the same ground through the API. Take that page if you
want to script the steps.

## What you need {#what-you-need}

- `dcctl`. See [Get dcctl](./first-device.md#get-dcctl).
- `docker`, `kubectl`, [`kind`](https://kind.sigs.k8s.io/) and
  [OpenTofu](https://opentofu.org/) 1.10 or later on your `PATH`.
- Docker with 8 GiB of memory and 40 GiB of free disk, and free ports 80, 443, 1883, 1884 and 1885.
  The [prerequisites](./first-device.md#prerequisites) list the rest, including a setting that Linux
  needs.
- A bash shell for the commands. On Windows use Git Bash or WSL.

## 1. Install DeviceChain {#1-install}

Prepare a local cluster, then create an instance on it:

```bash
dcctl install local --compact
dcctl bootstrap local devicechain --host localhost --no-tls
```

`--compact` makes the instance small enough for a laptop.

The first command opens the [install terminal UI](../deployment/install-terminal-ui.md). Use `Tab`
to move between its buttons and `Enter` to choose one. Choose **Continue** on each screen, then
**Approve and install**, and press `y`. When it says the install succeeded, press `Enter` to leave.

The second command prints its progress as text. It asks twice for a passphrase that protects the
instance's root key. Keep it. At the end it prints the console address, `http://localhost/`, the superuser `superuser@devicechain.local` and a
password that it shows only here.

If you prefer to be guided through the instance too, run `dcctl setup local --compact` in place of
both commands. On its instance screen, set **Name** to `devicechain` and **Host** to `localhost`.

**If a command stops early,** run `dcctl preflight local`. It names what is missing or which port is
taken. To read the password again:

```bash
kubectl -n dci-devicechain get secret dci-devicechain-superuser -o jsonpath='{.data.password}' | base64 -d
```

## 2. Create a tenant and your own sign-in {#2-create-a-tenant}

Every device belongs to a tenant. The superuser administers the instance and has no devices of its
own, so you create a tenant and a person to work in it.

1. Open `http://localhost/`. Enter `superuser@devicechain.local`, choose **Continue**, enter the
   password and choose **Sign in**. You see the **Admin Console**.
2. Open **Tenants → List** and choose **New tenant**. Enter a **Name**, such as `My site`, pick the
   **Silver** tier, and choose **Create tenant**.
3. Open **Identities → List** and choose **New identity**. Enter an **Email** and a **Password** of
   your own, leave **System roles** empty, and choose **Create identity**.
4. On the identity's page, under **Memberships**, set **Add to tenant** to your tenant and **Roles**
   to **Tenant Administrator**. Choose **Add membership**.
5. Open your account menu at the bottom of the sidebar, choose **Sign out**, and sign in with the new
   email and password.

You now see the tenant's **Home** page, with a **Get started** checklist.

**If you land in the Admin Console again,** you signed in as the superuser. **If the page says the
account has no tenant access,** step 4 did not run: sign in as the superuser and add the membership.

:::tip See it move first
While the tenant has no devices, Home offers a
[live demo](../user-guide/console-at-a-glance.md#live-demo) with twelve simulated sensors and an
alarm. Choose **Remove demo data** when you have seen enough, confirm, then carry on here.
:::

## 3. Set up a solution {#3-set-up-a-solution}

**Set up a solution** creates a device profile, a device type, alarms and a dashboard together. It
is a Preview.

1. In the sidebar, open **Devices**, then **Set up a solution**.
2. Choose the **Cold room** card. The form is filled in with two readings, `temperature` and
   `battery`, and two alarms.
3. In the first alarm, **Too warm**, set **For how long (seconds)** to `0`. The template waits ten
   minutes before it raises the alarm. With `0` it raises at once, which suits a first try.
4. Write down the **ID**. The dashboard's address uses it.
5. Choose **Test and review**. The page lists what will be created and how each alarm behaved when
   it was tested.
6. Choose **Approve and create**.

You see **Cold room is ready as a draft**, with three steps to make it live.

**If you see Fix these first,** correct the field it names. **If the ID is in use,** choose another
one. See [Setting up a solution](../user-guide/setting-up-a-solution.md).

## 4. Publish the device profile {#4-publish-the-profile}

An alarm rule runs only after you publish its profile.

1. Choose **Publish the device profile, so its alarms start working**.
2. Open the **Versions** tab and choose **Publish**. In the **Publish profile** panel, choose
   **Publish** again.

You see **Published version 1**, and the tab shows **Active version: 1**.

## 5. Add a device {#5-add-a-device}

1. Open **Devices → Devices** and choose **New device**.
2. Set **Device type** to **Cold room** and **Name** to `Fridge 1`. Note the **ID** that is filled
   in. Choose **Create device**.
3. Open the device, then its **Connection** tab, and open the **Credentials** section. Keep the type
   **Access token**, choose **Generate**, then **Add credential**.
4. Copy the token. The console shows it only once.

**If you lose the token,** set a new one in the same place.

## 6. Send a reading {#6-send-a-reading}

The port that receives device data over HTTP is not published outside the cluster. Forward it, and
leave this running in its own terminal:

```bash
kubectl -n dci-devicechain port-forward svc/event-sources 8081:8081
```

On the device's **Connection** tab, open the **Send data** section, choose **HTTP** and copy the
command. In it:

- replace `<ingest-host>` with `localhost`;
- replace `<instance-id>` with `devicechain`;
- replace `<access-token>` with the token from step 5;
- change the `temperature` value to `4` and the `battery` value to `90`.

The result looks like this, with your tenant's ID and your device's ID:

```bash
curl -i -X POST 'http://localhost:8081/devicechain/<tenant-id>/events' \
  -H 'Content-Type: application/json' \
  -d '{"device":"<device-id>","eventType":"Measurement","credentialType":"ACCESS_TOKEN","credentialId":"<access-token>","payload":{"entries":[{"measurements":{"battery":"90","temperature":"4"}}]}}'
```

Run it in another terminal. You see `202 Accepted`. Reload the device's page. The device is
**Online**, its **Overview** tab shows the two values under **Current readings**, and its **Readings
and events** tab lists a measurement.

| What you see | What to do |
| --- | --- |
| `curl: (7)`: could not connect to port 8081 | Start the port-forward above. |
| `404` | The instance ID in the address is wrong. It is `devicechain`. |
| `401` | The token, the tenant ID or the device ID is wrong. Copy the command again and set a new token if needed. |
| `202` but no reading | Open **Monitor → Ingest failures**. A refused reading, such as a value that is not a number, can take a couple of minutes to appear there. See also [Why isn't my device's data showing up](../guides/why-isnt-my-data-showing-up.md). |

## 7. See the reading on a dashboard {#7-see-the-dashboard}

Open the dashboard with your device selected, using the IDs you noted:

```text
http://localhost/dashboards/<dashboard-id>?bind.device=<device-id>
```

The board shows **Temperature** and **Battery** cards with your values, a chart and an alarm table.
It is a draft that you can open as its author. To share it with others, open **History** and choose
**Publish version**.

**If the cards are empty,** check that the address names your device's ID, and send the reading
again.

## 8. Raise the alarm {#8-raise-the-alarm}

Run the command from step 6 again with `temperature` set to `12`.

The dashboard's alarm table now shows **Too warm** as critical, and **Monitor →
Alarms** lists it. Send `4` once more, and the alarm clears by itself.

**If no alarm appears,** check that you published the profile (step 4) and set the alarm's time to
`0` (step 3). The profile's **Rule health** tab shows whether the rule is evaluating. Readings that
arrived before you published are not checked again.

## Where to go next {#where-to-go-next}

- [Notification policies](../user-guide/notification-policies.md): tell a person when an alarm is
  raised.
- [Feature tour](./feature-tour.md): send a command to the device and give a customer user their own
  view.
- [Connecting a device](../guides/connecting-a-device.md): connect real hardware over MQTT.
- [What it costs to run](../deployment/running-costs.md): the machines and disks behind a real
  installation.

## Clean up {#clean-up}

```bash
dcctl destroy local devicechain
kind delete cluster --name devicechain
```

The first command asks you to confirm with `y`, then removes the instance and all its data. The
second removes the local cluster.
Before you bootstrap again under the same name, move aside the root-key escrow file that `destroy`
names.

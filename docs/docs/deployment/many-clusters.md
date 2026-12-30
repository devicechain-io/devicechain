---
title: Tenants across several clusters (Preview)
---

# Tenants across several clusters (Preview) {#many-clusters}

You can run DeviceChain instances on several clusters and keep one list of where each tenant lives. The list is in the fleet provider. You use it to choose an instance for a new tenant, reserve the tenant's place, confirm it after the tenant exists, and give the customer a link to their instance.

This is a **Preview** in v3.0. It can change in a minor release. See the [versioning policy](./versioning-policy.md#preview-interfaces).

The list is a directory, not a shared system. Each instance keeps its own tenants, accounts, data and devices. Customers and devices connect to their instance directly and never through the fleet provider.

Put instances that must not fail together on **separate clusters**. Two instances on one cluster go down together.

## Before you start {#before}

- A management cluster with the [fleet manager](./fleet-manager.md) and the [provider console](./fleet-manager.md#provider-console). Note your project ID.
- Each instance has TLS on, a host name, and [MQTT exposed](./connecting-from-outside.md) with its own host name (`--mqtt-exposure gateway` or `loadbalancer`). Fleet accepts only `https://<host>` and `mqtts://<mqtt host>:8883`.
- Each instance runs a release that the provider can [plan adoption for](./kubernetes-operator.md#provider-inventory).
- Choose those host names before you place any tenant. See [Limits](#limits).

## Connect the clusters {#set-up}

Do these steps once for each cluster.

1. Enroll the cluster. See [executor enrollment](./kubernetes-operator.md#in-cluster-executor) for what `EXECUTOR_IMAGE` is and what enrollment needs.

   ```bash
   dcctl executor enroll --kube-context <cluster-context> --owner <name> --image "$EXECUTOR_IMAGE"
   kubectl --context <cluster-context> get executorenrollments.core.devicechain.io cluster -o jsonpath='{.metadata.uid}'
   ```

2. Make a read-only kubeconfig for Fleet. Its identity needs `get` on the `ExecutorEnrollment` named `cluster` and `list` on `Instance`, and nothing more.

3. Register the cluster in the fleet database. There is no command for this. Run it as the database owner, with the UID from step 1. You choose the cluster ID.

   ```sql
   INSERT INTO fleet.provider_clusters (id, project_id, registered_enrollment_uid)
       VALUES ('west', '<project-id>', '<enrollment-uid>');
   ```

4. Run a process that reads the clusters. **The installed provider console does not read them by itself**, and there is no command or chart setting that does it. You run another `fleet-provider` process with `DC_PROVIDER_CLUSTER_READERS` set to a file like this:

   ```json
   [
     {"project": "<project-id>", "clusterId": "west", "kubeconfig": "/etc/fleet/west.kubeconfig"},
     {"project": "<project-id>", "clusterId": "east", "kubeconfig": "/etc/fleet/east.kubeconfig"}
   ]
   ```

   The [provider setup notes](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider) list its other settings. Give it a database login that can write the inventory. The notes do not list every privilege that login needs. The file is read at startup, so restart the process after you change it.

5. In the console, open the instance, choose **Review adoption plan**, then **Accept for observation only**. Fleet places tenants only on adopted instances that are ready.

## Give a person access {#access}

Reading the list needs `inventory:read`. Changing it needs `placements:write`. The first provider administrator has `inventory:read` but **not** `placements:write`. Set `PGSSLROOTCERT` to a local file that is byte for byte the `db-ca.crt` in the operator Secret, or the commands below refuse to run.

For an account of the provider's own sign-in, first read its identity value, then grant with it. Each grant gives one permission and needs its own request ID. Without `inventory:read` the console cannot open the list or the reservation page. Skip that grant for someone who already has it:

```bash
export PGSSLROOTCERT=<database-ca-file>

dcctl fleet-manager provider resolve --kube-context <management-context> \
  --plan provider.json --request resolve-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --subject <account>

dcctl fleet-manager provider grant --kube-context <management-context> \
  --plan provider.json --request read-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --issuer <issuer> --subject <account> \
  --incarnation <value-from-resolve> --permission inventory:read

dcctl fleet-manager provider grant --kube-context <management-context> \
  --plan provider.json --request place-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --issuer <issuer> --subject <account> \
  --incarnation <value-from-resolve> --permission placements:write
```

For a user of an external identity provider, skip `resolve`, which finds only the provider's own accounts. Run only the two `grant` commands, with the external issuer and the exact subject, and leave out `--incarnation`.

The console shows the buttons to everyone who can read the list. Without `placements:write`, using one answers that you don't have permission.

## Place a new tenant {#place}

1. In the console, open your project, choose **View tenants**, then **Reserve a place for a tenant**.
2. Enter the **Tenant name**, the **Tier**, and the **Tenant ID on the instance** (a new one is filled in). Choose the instance and select **Reserve this place**.
3. Ask an operator of that instance to run the command the page shows. It has this form, quoted for a POSIX shell:

   ```bash
   dcctl tenant create --server <host> --tls --id <tenant-id> --name '<name>' --tier <tier> \
     --email "$OPERATOR_EMAIL" --password "$OPERATOR_PASSWORD"
   ```

   If the account uses a second factor, the command asks for the code, or takes it with `--otp <code>`. If the answer is lost, run this from the same machine:

   ```bash
   dcctl tenant create --server <host> --tls --resume \
     --email "$OPERATOR_EMAIL" --password "$OPERATOR_PASSWORD"
   ```

4. Open the tenant on the instance. Check that it is enabled and that its ID, name and tier match.
5. Back in the console, enter the **Tier shown on the instance** and select **Confirm this tenant**.
6. Copy the **Customer link** and give it to the customer. Add the customer's users on the instance as usual.

Fleet does not create the tenant, and it does not read the instance to check it. **Your confirmation is the only check.** Fleet also does not check the tier or the tenant ID when you reserve. If the instance has no such tier, the command fails and you have to abandon the reservation.

If the console loses the answer while reserving, it shows **Outcome unknown**. Select **Look again**, or **Send the same request again**. Do not reserve the same tenant on another instance. The page remembers the request only in that browser tab.

### Record a tenant that already exists {#existing}

The console has no form for this. Use `POST /provider/v1/projects/{project}/placements`, described in [the provider API](./kubernetes-operator.md#provider-inventory). These entries have no name or tier, so the console shows the tenant ID and **Unknown**.

## Undo {#undo}

| You want to | Do this | What happens |
| --- | --- | --- |
| Drop a reservation that is not confirmed | On the tenant's page, **Abandon this reservation**, then **Abandon permanently** | The entry stays in the list as **Abandoned** |
| Remove a confirmed tenant | **Retire this tenant**, then **Retire permanently** | The customer link is removed. The entry stays as **Retired** |

Retirement and abandonment are permanent. Either one releases the tenant ID in Fleet's list only. If the tenant still exists on the instance, you can [register it again](#existing). If you abandoned the reservation before the tenant was created, you can reserve the same ID again. **The ID of a deleted tenant can never be created again on that instance**, not even with other capitalization, although Fleet accepts the reservation. Choose a new ID. Use a new directory ID for each entry and a new request ID for each reservation. Retrying the original request returns the historical entry.

Neither one deletes the tenant or stops its service. If the tenant was already created, [delete it on the instance](./tenant-deletion.md). Deleting a tenant on an instance does not retire its entry. Retire it yourself.

## What you see in the console {#console}

**Tenants** lists each entry with its name, status, instance, cluster, instance health, whether its customer link is available, tier and tenant ID. The status is **Active**, **Waiting for confirmation**, **Retired** or **Abandoned**. The list shows 25 entries a page and has no search.

A tenant's page shows the details and, for an active tenant, the customer link. The link is the address of the instance's console, so all tenants on one instance have the same link. The saved MQTT address is only in the API.

**Instance health** is **Ready**, **Not ready**, **Unknown**, **Stale observation** or **Disconnected**. It is about the exact instance the tenant was placed on, not another one with the same name.

**The link is shown only while Fleet can confirm that instance.** It must be adopted and ready, its cluster must be connected with a recent report, and it must still report both saved addresses. Otherwise the page shows no link and says why. The provider API gives the same answer in `home.link`. The API still returns the saved addresses, so use them only when `home.link` is `available`.

## When something fails {#failures}

### A cluster is paused or unreachable {#unreachable}

Fleet reads each cluster every 15 seconds, one independently of the others. Within about a minute the instance shows **Disconnected** or **Stale observation**.

- You cannot reserve on that instance, or confirm a reservation there. You can abandon one.
- Active entries do not change. They stay **Active**, but the link is not shown until Fleet sees the instance as ready again.
- Customers and devices of that cluster cannot use it. Other clusters work as before. Nothing moves to another cluster.
- When the cluster is back, Fleet sees it again. Confirm the waiting reservations then.

### Fleet is down {#fleet-down}

Customers sign in and devices send data as usual. You cannot read or change the list until Fleet is back.

### A cluster or an instance is removed {#removed}

Fleet does not clean up.

- A destroyed instance stays in the inventory as a stale observation. Its active entries stay **Active**, and their page says that the instance was removed and shows no link. Retire them one at a time.
- To remove a cluster, retire its entries, take it out of the readers file and restart the reading process. No command removes it from the database.
- An instance rebuilt under the same name is a different instance. Fleet does not move entries to it. The old entries show no link, and their page says that the instance was rebuilt. **A link you gave to a customer before still opens the new instance** if it has the same host name. The tenant is not there. Retire the old entries.

## Limits {#limits}

- No tenant moves between instances, and no automatic failover.
- No single sign-in across clusters. A customer signs in on their own instance.
- No routing and no shared address. Customers and devices use their instance's addresses.
- Fleet does not choose an instance for you, create tenants or check that they exist.
- **Changing an instance's host name or MQTT host name breaks its entries.** A waiting reservation can no longer be confirmed. An active entry shows no link if either one changed. Abandon a waiting reservation or retire the active entry. After verifying the tenant on the instance, register it through the API with the same tenant ID, a new directory ID and the current addresses.
- If you enroll a cluster again, its active entries show no link. Abandon its waiting reservations. Retire old active entries. Verify each tenant on the newly enrolled instance and register it through the API with the current binding and a new directory ID.
- There is no command to register a cluster, or to start the process that reads clusters.

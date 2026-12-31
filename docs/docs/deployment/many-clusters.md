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
- The provider console runs v3.0 or later. Its database has the [login for reading clusters](./fleet-provider-databases.md#cluster-reader).

## Connect the clusters {#set-up}

Do these steps once for each cluster.

1. Enroll the cluster. See [executor enrollment](./kubernetes-operator.md#in-cluster-executor) for what `EXECUTOR_IMAGE` is and what enrollment needs.

   ```bash
   dcctl executor enroll --kube-context <cluster-context> --owner <name> --image "$EXECUTOR_IMAGE"
   ```

2. Add the cluster. You choose the cluster ID. `PGSSLROOTCERT` is a local file that is byte for byte the `db-ca.crt` in the operator Secret.

   ```bash
   export PGSSLROOTCERT=<database-ca-file>

   dcctl fleet-manager provider cluster add --kube-context <management-context> \
     --plan provider.json --request add-west-1 --escrow <escrow-file> \
     --passphrase-file <passphrase-file> --remote-context <cluster-context> --cluster-id west
   ```

   The command prints a **generation** and the date on which Fleet stops using its token. Keep the generation. You need it to renew or remove the cluster. If the command stops, run it again with the same `--request`.

   The address of the cluster in your kubeconfig must start with `https://`, have its CA in the kubeconfig, and be reachable from the management cluster. On the added cluster, the command creates an account that can read the enrollment and list the instances, and nothing else.

3. Wait about two minutes. The instances of the cluster then appear in the console.

4. In the console, open the instance, choose **Review adoption plan**, then **Accept for observation only**. Fleet places tenants only on adopted instances that are ready.

If you registered a cluster in the database by hand before, stop the process that reads it. Then run the same command with `--claim`.

### Renew the access {#renew}

Fleet stops using the token of a cluster after **90 days**. The cluster itself accepts the token until its account is deleted there, which renewing and removing do. After the 90 days its instances show **Disconnected**, and customers and devices are not affected. Renew it before that date with a new request ID:

```bash
dcctl fleet-manager provider cluster add --kube-context <management-context> \
  --plan provider.json --request renew-west-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --remote-context <cluster-context> --cluster-id west \
  --renew --generation <generation>
```

The command prints a new generation and deletes the old account on the cluster. If it says that the old account is outstanding, run it again with the same `--request`. After you restore the provider on a new management cluster, renew every cluster.

If you no longer have the generation, run `cluster remove` without `--generation`. It changes nothing and prints the current one.

### Remove a cluster {#remove-cluster}

Retire its entries first. Then:

```bash
dcctl fleet-manager provider cluster remove --kube-context <management-context> \
  --plan provider.json --request remove-west-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --remote-context <cluster-context> --cluster-id west \
  --generation <generation>
```

The inventory of the cluster stops changing at once. The reader stops asking the cluster when the changed Secret reaches its pod, which takes up to about two minutes. The account on the cluster can read until it is deleted. The inventory, the adoptions and the placement history stay. To read it again, add it with the same cluster ID. The add first finishes a removal that is still open, and tells you if an old account is left.

**If the cluster cannot be reached**, it is still removed from Fleet, and the command ends with an error. The read-only token then stays valid on that cluster until its account is deleted there. Run the same command again when the cluster is back, or check that the context names that cluster and run the command that it prints:

```bash
kubectl --context <cluster-context> -n dc-executor-system \
  delete clusterrolebinding,clusterrole,serviceaccount --ignore-not-found <names>
```

If the cluster answers but its enrollment or the account does not match, the command prints no such command. It says what did not match, and you check that first. If the error names an open step on the management cluster, run the same command again with the `--request` and `--generation` that it shows.

### The process that reads clusters {#reader}

It runs as the container `reader` in the pod of the provider console. It reads up to 8 clusters at the same time and may use 256 MiB of memory. If it uses more, Kubernetes restarts it. The console is then not reachable for a moment, because both containers are in one pod. Customers and devices are not affected.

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
- To remove a cluster, retire its entries and [remove it](#remove-cluster).
- An instance rebuilt under the same name is a different instance. Fleet does not move entries to it. The old entries show no link, and their page says that the instance was rebuilt. **A link you gave to a customer before still opens the new instance** if it has the same host name. The tenant is not there. Retire the old entries.

## Limits {#limits}

- No tenant moves between instances, and no automatic failover.
- No single sign-in across clusters. A customer signs in on their own instance.
- No routing and no shared address. Customers and devices use their instance's addresses.
- Fleet does not choose an instance for you, create tenants or check that they exist.
- **Changing an instance's host name or MQTT host name breaks its entries.** A waiting reservation can no longer be confirmed. An active entry shows no link if either one changed. Abandon a waiting reservation or retire the active entry. After verifying the tenant on the instance, register it through the API with the same tenant ID, a new directory ID and the current addresses.
- If you enroll a cluster again, Fleet refuses to read it under its old ID. Remove it, then add it with a new cluster ID. Its active entries show no link. Abandon its waiting reservations. Retire old active entries. Verify each tenant on the newly enrolled instance and register it through the API with the current binding and a new directory ID.
- Fleet does not renew the access to a cluster by itself.

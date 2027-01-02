---
title: What It Costs to Run
---

# What it costs to run {#running-costs}

DeviceChain is licensed under Apache 2.0, so there is no license fee. You pay for the machines,
disks and services it runs on. This page gives the CPU, memory and disk an installation claims, and
what makes them grow. It gives no prices, because yours depend on your provider and region.

## Work out your own figure {#your-own-figure}

Take the sizes below and multiply them by your provider's prices:

```text
monthly cost = (nodes × price per node-hour × hours in a month)
             + (GiB of volumes × price per GiB-month)
             + load balancer, network traffic, cluster fee and object storage
             + any paid service you connect, such as an AI model provider
```

CPU and memory requests decide how many nodes you need. A node also runs Kubernetes itself, so leave
room above the totals below.

## A trial on one machine {#trial}

A [compact](./bootstrap.md#--compact) local install is the smallest shape. The figures are for the
`default` profile without `--ha`.

| What | Figure |
| --- | --- |
| Memory given to Docker | 8 GiB or more |
| CPUs | At least 2 |
| Free disk | 40 GiB, for images and volumes |
| CPU requested by the parts listed below | About 0.7 |
| Memory requested by the parts listed below | About 1.5 GiB |

A request is what the scheduler reserves, not what a process uses. Compact lowers the requests of
the platform's services and of the message broker to 25m of CPU and 64Mi of memory each, and leaves
their limits as they are. It installs no monitoring and no database backups.

On a running compact local instance of version 2.2.0, `kubectl describe node` showed these same
requests. The whole node, with Kubernetes itself, requested about 1.6 CPUs and 1.75 GiB.

## A standard instance {#standard}

This is one instance with the `default` profile, without `--compact` or `--ha`. `dcctl` asks for
about 6.4 CPUs for it and warns below 8 GiB of memory.

| Part | CPU request | Memory request |
| --- | --- | --- |
| Ten platform services and the console | 4.2 | 1.3 GiB |
| Message broker | 0.5 | 768 MiB |
| Event store database and its backup sidecar | 0.15 | 384 MiB |
| **Each instance** | **4.9** | **2.4 GiB** |
| Relational database and its backup sidecar | 0.15 | 384 MiB |
| Database operator | 0.1 | 128 MiB |
| Backup object store | 0.05 | 512 MiB |
| Ingress controller | 0.05 | 64 MiB |
| DeviceChain operator | 0.02 | 64 MiB |
| Monitoring: Prometheus, Grafana and Alertmanager | 0.35 | 1,000 MiB |
| **Shared by the cluster** | **0.7** | **2.1 GiB** |
| **Total with one instance** | **5.6** | **4.5 GiB** |

The totals leave out certificate management, the database backup plugin, the other monitoring
components and Kubernetes itself, whose requests DeviceChain does not set. On a local cluster the
monitoring stack asks for less.

### How these totals are derived {#derivation}

The figures are the requests in the chart and in the OpenTofu configuration, added up.

- Each platform service requests 100m of CPU and 128Mi of memory, except these CPU requests:
  `device-management` 450m, `event-management` 900m, `device-state` 950m, `event-sources` 1,
  `event-processing` 400m. The console requests 25m and 32Mi. See
  [Service sizing](./bootstrap.md#service-sizing).
- The broker requests 500m and 768Mi. Each database instance requests 100m and 256Mi, and its
  backup sidecar 50m and 128Mi.
- The shared parts request: database operator 100m and 128Mi, object store 50m and 512Mi, ingress
  50m and 64Mi, DeviceChain operator 20m and 64Mi, Prometheus 250m and 750Mi, Grafana 50m and 150Mi,
  Alertmanager 50m and 100Mi.

Limits are higher than requests. The platform services and console may together use 3.3 GiB of
memory before they hit their limits, and the broker up to 4 GiB.

## Disk {#disk}

Volume claims for one instance on a cluster that is not local:

| Shape | Cluster | Each instance | Total with one instance |
| --- | --- | --- | --- |
| Compact without TLS (no backups) | 2 GiB | 7 GiB | 9 GiB |
| Standard | 188 GiB | 48 GiB | 236 GiB |
| `--ha` | 204 GiB | 144 GiB | 348 GiB |

Of the standard cluster's 188 GiB, 160 GiB is the backup store. It is not claimed if you send backups
to object storage of your own with `--backup-credentials-file`; you pay for that storage instead.
On a local kind cluster, the volumes use your machine's disk and are not limited to these sizes. A local instance also claims a
5 GiB volume for uploaded files, so a compact one claims 14 GiB in total.

## High availability {#high-availability}

`--ha` needs at least three nodes. It runs three broker servers, three instances of each database,
two `event-management` pods and two replicas of the ingress and database operator. Counted the same
way as above, one instance requests about 8.2 CPUs and 7.8 GiB, and claims 348 GiB of disk.

## What makes it grow {#what-grows}

### Messages per second {#message-rate}

More events need more CPU, mostly for the services that receive, resolve and store them, and for the
broker. These are the published measurements on Google Kubernetes Engine. They are measurements of
one setup each, not guarantees.

| Events per second | Machines | Notes |
| --- | --- | --- |
| About 6,000 | 3 × `t2d-standard-4` for services and 3 × `n2d-standard-4` for databases (24 vCPU) | `--ha`, mixed HTTP and MQTT traffic with detection rules, v1.0.0 release candidate |
| 12,000 | 2 × `t2d-standard-8` for services, 2 × `n2d-standard-8` for databases and 1 × `t2d-standard-8` for the broker (40 vCPU) | [`perf-12k`](./sizing.md#perf-12k), no `--ha`, event envelopes on |
| 16,000 | The same machines | Held with an acknowledgement time above its target. The [`perf-16k`](./sizing.md#perf-16k) settings have not been run as written |

See [Measured throughput](./bootstrap.md#measured-throughput) and
[Choosing a size](./sizing.md) for the conditions of each run.

### Retention {#retention}

The event store grows with the events you keep. Plan 756 bytes for each stored event with its
measurement row, before compression. By default `lifecycle.retentionDays` is `0`, which keeps data
forever.

| Events per second | Per day | Per 30 days |
| --- | --- | --- |
| 1 | 65 MB | 2.0 GB |
| 10 | 650 MB | 20 GB |
| 100 | 6.5 GB | 196 GB |
| 1,000 | 65 GB | 1.96 TB |
| 10,000 | 653 GB | 19.6 TB |

Events per second is the number of devices divided by the seconds between their messages. Data is
compressed after seven days, by an amount that depends on your data, so the later days take less.
The default 32 GiB volume, with a quarter left free, holds about four days at 100 events per second,
so it fills before anything is compressed. [Size the volume](./tuning-an-instance.md#event-store-sizing)
or set a retention window.

The backup store grows too. In a release benchmark, the event store's log archive took about
0.47 KB per stored event; the relational database's share was not measured. Add about 160 GiB of
backup store for each further instance that ingests continuously. See
[Backup store size](./bootstrap.md#backup-store-size).

### Number of devices {#devices}

`device-management` keeps the fleet in memory. Its default limit of 768Mi holds about 20,000
devices. For 60,000 devices on access tokens, the
[memory guidance](./bootstrap.md#service-sizing) sets the limit to 1.7Gi.

### Optional parts {#optional-parts}

- The `full` profile adds AI inference, outbound connectors, MCP, Sparkplug B ingest, LwM2M ingest and
  `automation`. Each requests 100m of CPU and 128Mi of memory, about 0.6 CPU and 768 MiB together.
  Compact clusters refuse the `full` profile.
- The `telemetry` and `ingest-only` profiles run fewer services.
- `--no-monitoring` removes the monitoring stack and its 20 GiB Prometheus volume.
- AI drafting calls a model provider that you register. That provider bills you.

## What is not known {#not-known}

- How much CPU and memory an idle installation actually uses. The tables give requests.
- The cost of `--ha` with the `perf` sizes, which has not been measured.
- Sizes for clouds other than Google Kubernetes Engine.
- How far your data compresses.

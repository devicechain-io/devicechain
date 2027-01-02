---
sidebar_position: 4
title: Referencia de comandos de dcctl
---

# Referencia de comandos de dcctl {#dcctl-reference}

Todos los comandos de `dcctl`, con sus opciones y valores predeterminados. Esta página se genera a partir de las definiciones de comandos del binario, así que no puede quedarse atrás; ejecuta `dcctl <comando> --help` para ver el mismo texto en un terminal.

:::note
Algunas descripciones y la ayuda de las opciones se muestran en inglés.
:::

## dcctl {#dcctl}

DeviceChain CLI.

En tus scripts, comprueba el estado HTTP o los códigos de error de GraphQL. `dcctl` sustituye el texto de error del servidor por descripciones fijas. Si GraphQL rechaza una solicitud con un código desconocido o sin código, usa una descripción genérica.

```
dcctl [command]
```

### Commands

* [dcctl attr](#dcctl-attr)	 - Set, read and remove an entity's attributes (facet values)
* [dcctl backup](#dcctl-backup)	 - Export instance streams and blobs, or inspect a local backup set
* [dcctl bootstrap](#dcctl-bootstrap)	 - Bootstrap a DeviceChain instance
* [dcctl broker](#dcctl-broker)	 - Message broker operations
* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes
* [dcctl config-schema](#dcctl-config-schema)	 - Print this release's instance configuration JSON Schema
* [dcctl dead-letters](#dcctl-dead-letters)	 - Inspect dead letters for failed, refused or unconfirmed work
* [dcctl destroy](#dcctl-destroy)	 - Destroy a DeviceChain instance
* [dcctl device](#dcctl-device)	 - Act as a device
* [dcctl disable-area](#dcctl-disable-area)	 - Turn off an area-bound functional area on a running instance, keeping its data
* [dcctl doctor](#dcctl-doctor)	 - Check the automation area's boundary on an instance
* [dcctl enable-area](#dcctl-enable-area)	 - Turn on a functional area on a running instance
* [dcctl events](#dcctl-events)	 - Inspect a tenant's events
* [dcctl executor](#dcctl-executor)	 - Manage the in-cluster executor (Preview)
* [dcctl fleet-manager](#dcctl-fleet-manager)	 - Manage the fleet observer and prepare provider identities
* [dcctl ha](#dcctl-ha)	 - Inspect an instance's high-availability posture
* [dcctl import](#dcctl-import)	 - Vista previa. Evalúa una exportación de la plataforma de origen
* [dcctl install](#dcctl-install)	 - Prepare a cluster for DeviceChain instances
* [dcctl instances](#dcctl-instances)	 - Inspect the DeviceChain instances on this machine
* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents
* [dcctl preflight](#dcctl-preflight)	 - Check local prerequisites for installing a cluster
* [dcctl presence](#dcctl-presence)	 - Inspect and repair device presence
* [dcctl product](#dcctl-product)	 - Export, plan and apply a tenant's product as files
* [dcctl relationship](#dcctl-relationship)	 - Add, list and remove typed entity relationships
* [dcctl resgen](#dcctl-resgen)	 - Generate configuration resources
* [dcctl restore](#dcctl-restore)	 - Verify a backup and print a restore plan, or restore its object store
* [dcctl rollout-fence](#dcctl-rollout-fence)	 - Inspect an instance's protocol floors
* [dcctl secrets](#dcctl-secrets)	 - Inspect and verify instance secret material
* [dcctl setup](#dcctl-setup)	 - Guided set-up: a cluster, then an instance on it
* [dcctl sim](#dcctl-sim)	 - Create and drive DeviceChain simulations
* [dcctl tenant](#dcctl-tenant)	 - Manage tenants on an instance
* [dcctl tenant-deletion](#dcctl-tenant-deletion)	 - Check whether a deleted tenant's data is established as erased
* [dcctl test](#dcctl-test)	 - Run rule unit tests against a tenant's detection rules
* [dcctl upgrade](#dcctl-upgrade)	 - Move a live instance onto a released version
* [dcctl usage](#dcctl-usage)	 - Work with tenant event usage
* [dcctl version](#dcctl-version)	 - Get version info

## dcctl attr {#dcctl-attr}

Set, read and remove an entity's attributes (facet values)

### Synopsis

Set, read and remove the current-state attributes of a device, asset, area or customer.

A facet's values ARE attributes: the facet declaration says which keys classify an entity,
and the value lives on the entity as an attribute in the SHARED scope. This command is the
scriptable way to write them, the same rows the console's Facets tab edits.

The entity is addressed by kind and token: dcctl attr set device meter-0042 climate arid.

Writes default to the SHARED scope because it is the only one facet selectors read. A value
written at CLIENT or SERVER scope is valid, reads back, and matches nothing in Browse or in
a dynamic group; pass --scope only for an attribute that is not a facet value.

SHARED is also the scope a device reads its configuration from. Writing or removing a SHARED
attribute on a device whose profile declares that key as configuration can create a new
configuration revision for the device, whether or not you meant it as a facet value.

The server authorizes every call as the identity you sign in with. This command checks no
permission itself.

### Options

```
      --email string        identity to authenticate as; it must be a member of the tenant (required)
  -h, --help[=true|false]   help for attr
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant that owns the entity (required)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl attr get](#dcctl-attr-get)	 - Show an entity's attributes
* [dcctl attr set](#dcctl-attr-set)	 - Set one attribute (a facet value) on an entity
* [dcctl attr unset](#dcctl-attr-unset)	 - Remove one attribute (a facet value) from an entity

## dcctl attr get {#dcctl-attr-get}

Show an entity's attributes

### Synopsis

Show an entity's attributes in every scope, or one key when [key] is given.

Attributes outside the SHARED scope are listed too, which explains a facet that reads set
but matches nothing: the device reported its own value at CLIENT scope. Narrow with --scope.

A token that names no entity answers exactly like an entity with no attributes, so an empty
result is not proof the entity exists.

```
dcctl attr get <kind> <token> [key] [flags]
```

### Examples

```
  dcctl attr get device meter-0042 -t acme --email you@example.com --password <password>
  dcctl attr get device meter-0042 floor -t acme --email you@example.com --password <password>
  dcctl attr get asset pump-7 --scope SHARED -o json -t acme --email you@example.com --password <password>
```

### Options

```
  -h, --help[=true|false]   help for get
  -o, --output string       output format: table or json (default "table")
      --scope string        attribute scope: CLIENT, SERVER, SHARED (default: every scope)
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant that owns the entity (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl attr](#dcctl-attr)	 - Set, read and remove an entity's attributes (facet values)

## dcctl attr set {#dcctl-attr-set}

Set one attribute (a facet value) on an entity

### Synopsis

Set one attribute on an entity, creating it or replacing its value.

\<kind> is device, asset, area or customer, and \<token> is the entity's token.

For a SHARED-scope write the value type is taken from the facet's declaration, so
"dcctl attr set device meter-0042 floor 3" is written as the LONG the facet declares. A
--type that contradicts the declaration is refused, because the write would save and never
match. A key that is not declared as a facet has no type to take, so --type is required.

A facet value must match the declared vocabulary's spelling and case exactly: "Arid" does
not match a facet value "arid".

A negative number looks like a flag, so put it after "--" (flags first):

```
  dcctl attr set device m1 offset --tenant acme --email you@example.com --password <password> -- -5
```

Writing one key never touches another: this is an upsert on (entity, scope, key).

```
dcctl attr set <kind> <token> <key> <value> [flags]
```

### Examples

```
  dcctl attr set device meter-0042 floor 3 -t acme --email you@example.com --password <password>
  dcctl attr set device meter-0042 region arid --scope SHARED -t acme --email you@example.com --password <password>
  dcctl attr set device meter-0042 note "east wall" --type STRING -t acme --email you@example.com --password <password>
```

### Options

```
  -h, --help[=true|false]   help for set
      --scope string        attribute scope: CLIENT, SERVER, SHARED; SHARED is the only scope facets read (default "SHARED")
      --type string         value type: STRING, LONG, DOUBLE, BOOLEAN, JSON (default: the facet's declared type)
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant that owns the entity (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl attr](#dcctl-attr)	 - Set, read and remove an entity's attributes (facet values)

## dcctl attr unset {#dcctl-attr-unset}

Remove one attribute (a facet value) from an entity

### Synopsis

Remove one attribute from an entity.

This deletes the row; it does not write an empty value, which would stay on the entity and
still count as a value. Removing a key that is not set succeeds and says so.

```
dcctl attr unset <kind> <token> <key> [flags]
```

### Examples

```
  dcctl attr unset device meter-0042 floor -t acme --email you@example.com --password <password>
  dcctl attr unset customer acme-hq region --scope SHARED -t acme --email you@example.com --password <password>
```

### Options

```
  -h, --help[=true|false]   help for unset
      --scope string        attribute scope: CLIENT, SERVER, SHARED (default "SHARED")
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant that owns the entity (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl attr](#dcctl-attr)	 - Set, read and remove an entity's attributes (facet values)

## dcctl backup {#dcctl-backup}

Export instance streams and blobs, or inspect a local backup set

### Synopsis

Export checkpoint-preserved JetStream streams with consumers and instance blobs.
Freeze writers before export. This does not coordinate database recovery cutoffs or maintenance mode.

```
dcctl backup <instance> --destination <dir> [flags]
```

### Examples

```
  dcctl backup acme --destination ./acme-backup
  dcctl backup acme --destination ./acme-backup --kube-context prod
  dcctl backup acme --destination ./acme-backup --blob-directory /mnt/acme-blobs
```

### Options

```
      --blob-directory string   Read-only mounted/exported filesystem blob PVC root
      --destination string      New local backup directory (must not exist)
  -h, --help[=true|false]       help for backup
      --kube-context string     Kubernetes context of the installed instance
      --nats-url string         Reachable broker URL (default: port-forward)
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl backup inspect](#dcctl-backup-inspect)	 - Verify a local backup manifest and all listed snapshot files

## dcctl backup inspect {#dcctl-backup-inspect}

Verify a local backup manifest and all listed snapshot files

### Synopsis

Read manifest.json and verify each listed snapshot's size and SHA-256.
Requires --verify. Uses no cluster access. Verification covers listed files only;
it does not establish inventory completeness or checkpoint consistency.

```
dcctl backup inspect <backup-set-dir> [flags]
```

### Examples

```
  dcctl backup inspect ./acme-backup --verify
```

### Options

```
  -h, --help[=true|false]     help for inspect
      --verify[=true|false]   Verify every listed snapshot's size and SHA-256 (required)
```

### SEE ALSO

* [dcctl backup](#dcctl-backup)	 - Export instance streams and blobs, or inspect a local backup set

## dcctl bootstrap {#dcctl-bootstrap}

Bootstrap a DeviceChain instance

### Synopsis

Provisions a usable DeviceChain instance on the given provider (e.g. "local")

```
dcctl bootstrap <provider> <instance> [flags]
```

### Examples

```
  # a local kind cluster prepared with "dcctl install local"
  dcctl bootstrap local my-instance
  # an existing cluster (any cloud) prepared with "dcctl install local --kube-context prod"
  dcctl bootstrap local prod --kube-context prod --host iot.example.com
  # see what would happen first
  dcctl bootstrap local my-instance --dry-run
  # deploy a functional area on top of the profile
  dcctl bootstrap local my-instance --enable-area outbound-connectors
  # the local-developer preset
  dcctl bootstrap local scratch --dev
```

### Options

```
      --allow-legacy-db-removal[=true|false]        proceed even though this cluster still runs the pre-CloudNativePG event-store StatefulSet (dc-timescaledb-single). 🔴 This ASSERTS THAT YOU HAVE HANDLED THE DATA — it is not a migration, nothing verifies it, and applying with it set destroys that StatefulSet and brings up an empty database on the same hostname. Dump first, or use it deliberately to discard a local instance
      --broker-max-connections int                  cap the platform broker's simultaneous client connections (nats-server max_connections), devices and platform clients alike. It bounds a connection flood against the MQTT port when that is exposed (--mqtt-exposure): every connection costs a TLS handshake and, for a device, an authentication round trip. Size it above your fleet with headroom for a reconnect storm; devices past it are refused. 0 returns to the server's own limit, which is also what an instance that never set it has. Recorded on the instance and kept by 'dcctl upgrade' when the flag is omitted
      --build[=true|false]                          build images from source into a local registry (developer path; requires source + ko)
      --cluster string                              local provider: the kind cluster 'dcctl install local' prepared (default "devicechain")
      --dev[=true|false]                            local-developer preset: --build --host localhost --no-tls --yes, and implies --no-escrow (a zero-config http://localhost/ bring-up); rejects contradictory flags
      --dev-allow-egress strings                    DEVELOPMENT ONLY, local clusters only (kind, minikube, k3d, docker-desktop, rancher-desktop): let tenant webhooks and connectors reach these private destinations (IP addresses or CIDRs, repeatable or comma-separated), for example a service on your own machine or LAN. Recorded on the instance so every upgrade keeps it, shown by 'dcctl instances', and logged as a warning by every service that uses it. The cloud metadata addresses, loopback, link-local and multicast stay blocked whatever you list. 'none' removes it. Refused on any other cluster
      --dry-run[=true|false]                        print what would happen without applying changes
      --enable-area strings                         additionally deploy a functional area on TOP of the profile (repeatable, e.g. --enable-area lwm2m-ingest --enable-area sparkplug-ingest). Composes with the cluster's --compact setting; validated against the area catalog (unknown area or unmet hard dependency fails before any cluster spin-up)
      --escrow-file string                          where to write the encrypted root-key escrow artifact (default ~/.devicechain/escrow/<instance>-rootkey.escrow). Refuses a path inside ~/.devicechain/instances/<instance>, which 'dcctl destroy' deletes
      --escrow-passphrase-file string               read the escrow passphrase from this file instead of $DCCTL_ESCROW_PASSPHRASE or an interactive prompt (trailing newline stripped)
  -h, --help[=true|false]                           help for bootstrap
      --host string                                 ingress host to expose the instance on (default devicechain.local; use 'localhost' for a local cluster to skip the /etc/hosts edit)
      --kube-context string                         build the instance on the cluster this context reaches, prepared with 'dcctl install --kube-context'
      --lwm2m-identities string                     path to a JSON file of LwM2M DTLS credentials to provision: [{identity, psk(base64) or certificateSha256(hex), tenant, externalId, deviceTypeToken, autoRegister}]. The identities bind each credential to lwm2m-ingest; the pre-shared keys are written by dcctl into a Secret of its own, dci-<instance>-lwm2m-identities, OUTSIDE the Helm release: the release records only the Secret's name and a version stamp, never a key. The identities are kept by every later upgrade, and a run given the file again replaces them and rewrites the Secret (a rotation). Implies --enable-area lwm2m-ingest on a bootstrap (on an upgrade the area must already run). Validated up front (short PSK / missing tenancy fails before any cluster). A bootstrap over an instance that has identities, given none, is refused unless --withdraw-lwm2m-identities is given
      --mqtt-device-uplinks[=true|false]            let a device publish its own payload to its raw-payload MQTT topic for the decoder on its device type's profile (infrastructure.nats.mqttDeviceUplinks). Off by default; turn it on only after every event-sources and device-management replica runs a release that knows the topic, in an upgrade of its own. =false turns it off; a connected device keeps its grant until it reconnects or its session token expires. Recorded on the instance and kept by upgrade when omitted
      --mqtt-exposure string                        how devices OUTSIDE the cluster reach the MQTT broker: gateway (a TLSRoute in Passthrough mode on the instance's Gateway, TCP 8883, routed by SNI; needs 'dcctl install local --mqtt-gateway' once for the cluster), loadbalancer (a LoadBalancer Service for 8883 straight to the broker, for a cluster without Gateway API) or none (turns it off). Off by default. An upgrade keeps the recorded mode if you omit this flag. The broker terminates TLS itself and plaintext MQTT is never exposed. For gateway or loadbalancer, set --mqtt-host unless 'dcctl upgrade' can reuse the recorded host. Omit --mqtt-host with none
      --mqtt-fail-closed[=true|false]               make a QoS 1 PUBACK from the MQTT gateway mean the platform holds the message (infrastructure.nats.mqttFailClosed). The trade: a QoS 1 publish is REFUSED (no PUBACK, connection closed, the device resends) while the broker's MQTT message store has no leader, instead of being acknowledged and possibly lost, and the ingest ceiling is lower, so size the instance below it. It covers QoS 1 only, and its guarantee is stated for a replicated broker (a cluster installed with --ha). --mqtt-fail-closed=false turns it off again. Fixed configuration, recorded on the instance and kept by 'dcctl upgrade' when the flag is omitted; not giving the flag leaves the platform default
      --mqtt-host string                            the DNS name devices dial for --mqtt-exposure (for example mqtt.example.com): the Gateway routes by it and it is added to the broker's certificate. One per instance. Point its DNS at the ingress controller's address (gateway) or the <broker>-mqtt-lb Service's (loadbalancer)
      --mqtt-websocket[=true|false]                 ofrece MQTT por WebSocket en wss://HOST/mqtt (vista previa). Requiere una puerta de enlace HTTPS y un nombre DNS completo. Desactivado de forma predeterminada. Omite la opción para conservar la elección guardada o usa =false para desactivarla. Los cambios requieren actualizar la infraestructura
      --no-escrow[=true|false]                      do NOT escrow the secret-store root key. The key then exists only inside the cluster: losing the cluster makes every stored secret permanently unreadable, even from a database backup, because no DeviceChain backup contains etcd. For throwaway instances only; implied by --dev
      --no-tls[=true|false]                         serve plain HTTP instead of a self-signed cert (with --host localhost, a zero-config http://localhost/). On by default on a cluster installed without cert-manager, where --no-tls=false is refused
      --object-store string                         where the instance keeps tenant logos and update artifacts: none, filesystem (a volume the chart creates) or s3. Default: a small filesystem store on a cluster dcctl created, none on one it was pointed at with --kube-context. Fixed configuration, recorded on the instance and kept by 'dcctl upgrade'
      --object-store-access-mode string             filesystem store: ReadWriteOnce (default) or ReadWriteMany, which needs a storage class that supports it and is required when more than one pod shares the store
      --object-store-s3-bucket string               s3 store: the bucket (required with --object-store s3)
      --object-store-s3-credentials-secret string   s3 store: <namespace>/<name> of an EXISTING Secret with keys AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY, which dcctl copies into the instance's namespace. Never the key itself: no credential is accepted on the command line or written into the instance configuration. Omit to use the pods' own AWS identity, which exists only on a cloud cluster (refused on a cluster dcctl created)
      --object-store-s3-endpoint string             s3 store: the endpoint of an S3-compatible service such as MinIO (an http:// or https:// URL without credentials)
      --object-store-s3-path-style[=true|false]     s3 store: address the bucket in the URL path, which MinIO and most S3-compatible services need
      --object-store-s3-region string               s3 store: the AWS region (required unless --object-store-s3-endpoint is set)
      --object-store-size string                    filesystem store: size of the volume, a Kubernetes quantity (default 5Gi, the chart default)
      --object-store-storage-class string           filesystem store: StorageClass of the volume (default: the cluster's default class)
      --profile string                              configuration profile to apply
      --registry string                             image registry to deploy from (default: published ghcr.io/devicechain-io, or localhost:5000 with --build)
      --restore-root-key string                     disaster recovery: seed the instance's secret-store root key FROM this escrow artifact instead of minting a fresh one, so a rebuilt cluster can read secrets restored from a database backup. Needs the artifact's passphrase
      --restore-tsdb-at string                      stop the event store's recovery at this RFC3339 timestamp instead of replaying the whole archive. For the disaster where the data was destroyed correctly — a mistaken delete — so pick a moment strictly before the damage. Needs --restore-tsdb-from
      --restore-tsdb-from string                    disaster recovery: recover the EVENT store from this archive path (the serverName inside the backup bucket, e.g. dc-tsdb) instead of initialising an empty database. 🔴 Only takes effect when the cluster is CREATED — recover by destroying the instance and rebuilding it with this set, not by re-running against a live one. When the backups are in the cluster's in-cluster object store, destroy with --keep-backups: a destroy without it deletes the archive this reads
      --sharding string                             sharding level for this instance: off, scale. off (the default) is one unsharded event path. scale splits inbound and resolved events into three groups, one per broker server, and is not yet available: it requires the r34 qualification. Chosen once, at install, recorded on the instance and never changed. Leave it out to install a raw shardGroups block from --values (a custom configuration)
      --size string                                 size preset for this instance: base, compact, perf-12k, perf-16k, perf-20k. base (the default) is the standard sizing; perf-12k and perf-16k are the measured high-throughput shapes (one cluster without --ha, 12,000 and 16,000 events a second with event envelopes on) and need a multi-node cluster; perf-20k targets 20,000 events a second on the same shape with more broker CPU (throughput sizing, latency unvalidated); compact is the cluster's own setting (dcctl install --size compact), accepted here only on a compact cluster. Recorded on the instance and re-applied by every upgrade. A --values overlay, and an OpenTofu variable you state yourself, win over the preset
      --skip-preflight[=true|false]                 skip the local-system preflight checks
      --sparkplug-source string                     path to a YAML or JSON file of Sparkplug sources to connect: a list of {tenant, hostId, broker{url, username, password | passwordFile | passwordSecretRef{name, key}}, groups, deviceTypeToken, autoRegister, commands{enabled, hostRole, writableMetrics, ...}}. Each source is one Host Application connection out to a customer broker, bound to one tenant. The broker password is written by dcctl into a Secret of its own, dci-<instance>-sparkplug-broker, OUTSIDE the Helm release: the release records only the Secret's name and a salted digest, never the password (or name a Secret you manage yourself with passwordSecretRef, which dcctl neither reads nor writes). The sources are kept by every later upgrade. Implies --enable-area sparkplug-ingest on a bootstrap (on an upgrade the area must already run). Validated up front. A bootstrap over an instance that has sources, given none, is refused unless --withdraw-sparkplug-sources is given
      --trusted-proxies strings                     CIDR ranges of the proxies whose X-Forwarded-For the services believe (infrastructure.http.trustedProxies); repeat or comma-separate. Default: the cluster's pod range, read from its nodes, which is where the ingress controller runs; add a fronting load balancer's ranges when there is one. It is recorded on the instance and kept by every upgrade; "auto" returns to deriving it from the cluster
      --ui string                                   how the bootstrap presents itself: plain (the text output dcctl has always printed), tui (a full-screen terminal UI, when stdin, stdout and stderr are all an interactive terminal; otherwise plain, unchanged), or auto (the terminal UI on an interactive terminal, and plain everywhere else, including with --yes or --dev). --dry-run is always plain (default "plain")
      --values stringArray                          a YAML file of operator tuning (replica counts, resources, an area's own configuration), merged over the values dcctl computes (repeatable; later files win). The overlay is recorded on the instance, so 'dcctl upgrade' keeps applying it; on upgrade, --values REPLACES the recorded overlay. Only tunable values are accepted: a key dcctl owns (images, credentials, endpoints, ingress host and TLS, the area set) is refused, naming it, before anything changes
      --version string                              image version/tag to deploy (default: the published release version, or 'dev' with --build)
      --withdraw-lwm2m-identities[=true|false]      remove the instance's LwM2M identities and the Secret holding their pre-shared keys. Not combinable with --lwm2m-identities
      --withdraw-sparkplug-sources[=true|false]     remove the instance's Sparkplug sources and the Secret holding their broker passwords. Not combinable with --sparkplug-source
  -y, --yes[=true|false]                            assume yes for prompts
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl broker {#dcctl-broker}

Message broker operations

### Synopsis

Operate on the message broker an instance runs on.

### Options

```
  -h, --help[=true|false]   help for broker
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl broker facts](#dcctl-broker-facts)	 - List the deletion facts the platform announced
* [dcctl broker permissions](#dcctl-broker-permissions)	 - Print broker permissions for service, administrator and system logins
* [dcctl broker rebalance](#dcctl-broker-rebalance)	 - Even out which message broker server leads which streams and consumers
* [dcctl broker reconcile](#dcctl-broker-reconcile)	 - Create and reconcile the instance's message broker streams and buckets

## dcctl broker facts {#dcctl-broker-facts}

List the deletion facts the platform announced

### Synopsis

List the deletion facts on an instance's message broker: what was announced, and when.

When an entity (a device, an asset, a group, ...) is deleted, device-management announces it on the
broker so that every service holding a reference to it can remove that reference. This answers "was
the deletion of X announced, and when?" from the broker itself. For each fact it prints the stream
sequence, the time the broker stored it, the tenant, the entity's type, id and token, the time it
was deleted, and the message id the announcement was published under (entdel/\<tenant>/\<type>/\<id>
deduplicates a re-announcement).

It connects through a port-forward to a broker pod as the broker administrator, and only reads: the
grant it needs is read-only (it adds no right to delete, purge or publish a message, or to open a
consumer), and nothing is created on the broker. A fact
is listed while the stream still holds it, so an old deletion may no longer be there. An instance
installed or last upgraded by a release without this command has to be upgraded before its broker
lets the administrator read the facts.

```
dcctl broker facts <instance> [flags]
```

### Examples

```
  dcctl broker facts devicechain
  dcctl broker facts devicechain --tenant acme --token sensor-17
  dcctl broker facts devicechain --since 24h
```

### Options

```
  -h, --help[=true|false]     help for facts
      --kube-context string   kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)
      --since duration        list only the facts stored within this long before now, for example 24h (default: every fact the stream holds)
      --tenant string         list only this tenant's facts (default: every tenant)
      --token string          list only the facts about the entity with this token
```

### SEE ALSO

* [dcctl broker](#dcctl-broker)	 - Message broker operations

## dcctl broker permissions {#dcctl-broker-permissions}

Print broker permissions for service, administrator and system logins

### Synopsis

Print broker permissions for service, administrator and system logins as JSON.

dcctl gives the broker its permissions at install and upgrade time. Those permissions can
include extra logins such as dc_observer, which this command omits. Use this command if you run
the chart WITHOUT dcctl and bring your own broker. Give each service the same grants.

The document is generated from the same declarations the services are held to (which streams and
buckets each area writes, reads and administers, and under which consumer names), so it cannot
drift from what a service does. Its shape is:

```
  {"APP": {"<username>": <permissions>, ...}, "SYS": {"dc_sys": <permissions>}}
```

where each \<permissions> is a nats-server permissions block (publish and subscribe allow and deny
lists, and allow_responses). Merge each block into the user of the same name in the broker's APP
account (and dc_sys's into the system account). Usernames are dc-\<area>-g\<generation> for an area's
own login and dc-broker-admin-g\<generation> for the broker administrator. Only areas that
need a broker login get a permissions block. If you upgraded from a release with a shared login,
pass --with-shared-login to keep the transitional dc_service block until the upgrade that retires it.

--profile (or --enable-area) limits the output to the areas that installation deploys. A login with
no block must not be created: nats-server reads a user with no permissions as unrestricted.

Pass --device-state-affinity for a chart with projection.deviceAffinity=on. The required broker
max_payload is printed to stderr. If the resolved-event source is sharded, pass its group count
with --resolved-event-shard-groups.

```
dcctl broker permissions [flags]
```

### Examples

```
  dcctl broker permissions --instance-id acme > permissions.json
  dcctl broker permissions --instance-id acme --profile telemetry
```

### Options

```
      --device-state-affinity[=true|false]   include the broker grants for device-state affinity
      --enable-area stringArray              add this area to --profile. Only areas with broker logins get permissions blocks. Repeat for more
      --failed-event-replay[=true|false]     include the dedicated broker grants for failed-event replay (they do not switch replay on: that is dcctl upgrade --failed-event-replay)
  -h, --help[=true|false]                    help for permissions
      --instance-id string                   the instance id the services run under (their DC_INSTANCE_ID); it is part of instance-specific subject and stream names (required)
      --profile string                       limit the output to the areas of this deployment profile (default: every area)
      --resolved-event-shard-groups int      include grants for this many resolved-event shard groups (default: unsharded)
      --with-shared-login[=true|false]       also include the transitional dc_service block, for an installation upgraded from a release that had a shared login and not yet retired it
```

### SEE ALSO

* [dcctl broker](#dcctl-broker)	 - Message broker operations

## dcctl broker rebalance {#dcctl-broker-rebalance}

Even out which message broker server leads which streams and consumers

### Synopsis

Spread the message broker's stream and consumer leaders evenly across its servers.

A rolling restart of the broker leaves the server restarted last leading nothing, and the other
servers lead everything: at the load this was measured under, publish acknowledgement latency
roughly doubled. `dcctl upgrade` does this after it rolls the broker; this runs the same step on
demand, for a broker restarted some other way (a node drain, a pod loss).

It asks the leader of each over-loaded group to hand over to a replica that is current, one
group at a time, each waiting for the new leader to be current, and moves nothing else: no data,
no configuration. A broker that is already even is left alone, apart from the separation described
below. Each move is a brief leader election for one stream or consumer.

First it keeps the streams every device event passes through on different servers: when the stream
that carries resolved events is led by the same server as the device capture stream, the inbound
stream or the broker's MQTT message store, it is handed to a replica on a server that leads none of
them, and the balancing that follows leaves it there. Then each consumer of the resolved stream is
moved off a server that leads more of those streams than one of its replicas does, and is never
balanced back onto a busier one. The summary ends with where those streams are led, and
`dcctl ha leaders` reports the same placement without moving anything. The resolved stream reads "separated", or
"SHARED" when no current replica sits on a free server: fewer servers than such streams, a free
server that holds no replica of it (five servers at three replicas), or replicas that are behind.
It reads "NOT CONFIRMED" when the move failed or was skipped. The capture and inbound streams and the
MQTT message store are never moved, so when one server leads two of them the line says so as
information; it clears at the next broker roll.

Streams that hold device data already acknowledged to the device are never moved, and there is no
option to include them: the broker's MQTT streams, the device capture stream and every stream an
ingest service writes. A leader change on them has lost messages devices had been told were safe,
so their imbalance clears at the next broker roll, or on its own.

```
dcctl broker rebalance <instance> [flags]
```

### Examples

```
  dcctl broker rebalance devicechain
  dcctl broker rebalance devicechain --kube-context kind-devicechain
```

### Options

```
  -h, --help[=true|false]     help for rebalance
      --kube-context string   kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)
```

### SEE ALSO

* [dcctl broker](#dcctl-broker)	 - Message broker operations

## dcctl broker reconcile {#dcctl-broker-reconcile}

Create and reconcile the instance's message broker streams and buckets

### Synopsis

Run the broker administrator again for an installed instance and wait for it.

The platform's services do not create or change the broker's streams and buckets. They verify what
they open and stop, naming what differs, when it is missing or does not match what the release
declares. One login, the broker administrator, creates and reconciles them, as a Job the chart runs
before every install and upgrade. This runs that same Job on demand, for recovery:

```
  - a pod that stops with "does not match what this build declares" or "does not exist";
  - a stream or bucket lost at runtime or deleted by hand;
  - a ceiling or replica count changed in the instance configuration and applied without a release.
```

The Job is the one the instance's last install or upgrade ran, read back from its Helm release, so
it uses the same image, the same areas and the same broker login. It is idempotent: on a broker that
already matches it changes nothing. If dcctl can read the newest pod's log, it prints the last
400 lines or the whole log if shorter. On failure the Job stays in the instance's namespace
for you to inspect and the command exits non-zero.

A new ceiling is applied here too, on inbound-events, resolved-events and the device capture stream
included, so a runway set with --values takes effect on a running instance through this. Lowering one of
those three below what the stream holds is refused, naming the stream and the shortfall, because the broker
would discard its oldest messages at once, unread ones included; --allow-ceiling-shrink accepts that loss.

A stream that an older release created with a different retention is drained by its reader before
it is recreated as declared, which can take a few minutes.

```
dcctl broker reconcile <instance> [flags]
```

### Examples

```
  dcctl broker reconcile devicechain
  dcctl broker reconcile devicechain --kube-context kind-devicechain
```

### Options

```
      --allow-ceiling-shrink[=true|false]   allow lowering the ceiling of inbound-events, resolved-events or the device capture stream below what it holds, which discards its oldest messages (unread ones included) at once
  -h, --help[=true|false]                   help for reconcile
      --kube-context string                 kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)
```

### SEE ALSO

* [dcctl broker](#dcctl-broker)	 - Message broker operations

## dcctl bulk-change {#dcctl-bulk-change}

Plan, run and inspect device bulk changes

### Synopsis

Plan, run and inspect device bulk changes. Commands that sign in as a tenant member require --tenant, --email and --password. See each evidence command for offline verification and the instance operator's sign-in.

The commands probe this instance for support. The deprecated dcctl fleet-op readiness alias keeps working and prints a one-line deprecation notice to stderr.

### Options

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl bulk-change abort](#dcctl-bulk-change-abort)	 - Abort a bulk change
* [dcctl bulk-change create](#dcctl-bulk-change-create)	 - Crea un cambio masivo en dispositivos
* [dcctl bulk-change evidence](#dcctl-bulk-change-evidence)	 - Export, verify and publish trust for signed bulk-change evidence
* [dcctl bulk-change lines](#dcctl-bulk-change-lines)	 - List every page of a bulk change's lines
* [dcctl bulk-change pause](#dcctl-bulk-change-pause)	 - Pause a bulk change
* [dcctl bulk-change plan](#dcctl-bulk-change-plan)	 - Planifica un cambio masivo en dispositivos
* [dcctl bulk-change readiness](#dcctl-bulk-change-readiness)	 - Report whether this instance can run bulk changes
* [dcctl bulk-change resolve](#dcctl-bulk-change-resolve)	 - Resolve ambiguous lines of a bulk change as confirmed or failed
* [dcctl bulk-change resume](#dcctl-bulk-change-resume)	 - Resume a paused bulk change within its approved contract
* [dcctl bulk-change reverse](#dcctl-bulk-change-reverse)	 - Preview or create the reversal of a DISPATCHED or ABORTED config.set bulk change
* [dcctl bulk-change start](#dcctl-bulk-change-start)	 - Start a reviewed READY bulk change
* [dcctl bulk-change state](#dcctl-bulk-change-state)	 - Count the devices of a snapshot or a group by their state
* [dcctl bulk-change status](#dcctl-bulk-change-status)	 - Inspect dispatch and evidence for a bulk change

## dcctl bulk-change abort {#dcctl-bulk-change-abort}

Abort a bulk change

### Synopsis

Abort a bulk change.

Pause stops new reservations until resume. Abort cancels planned lines permanently. Reserved OTA assignments can still post after a pause or abort. Posted lines keep settling. A fence timeout is reported as an error.

```
dcctl bulk-change abort TOKEN [flags]
```

### Options

```
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change create {#dcctl-bulk-change-create}

Crea un cambio masivo en dispositivos

### Synopsis

Crea un cambio masivo en dispositivos.

Para `--kind config.set`, indica `--key` junto con `--value` y `--type`, o con `--unset`. Para `--kind facets.set`, indica la clave de una faceta declarada del dispositivo, su tipo y un valor que no esté vacío ni contenga solo espacios.
Targets are repeated --device tokens or a UTF-8 --devices-file with one token per nonempty line.
The default token is SHA-256 of tenant, exact file bytes (or the ordered JSON array of --device values), kind and canonical intent, concatenated in that order. When you create a bulk change, the server refuses a reused token if the kind, intent, set of devices or safety limits differ. Changing only --name returns the original bulk change.
Planning writes nothing and does not check for token reuse. Creating freezes a READY bulk change; review its contract and present the server's contractDigest to start it.

```
dcctl bulk-change create [flags]
```

### Options

```
      --ambiguity-threshold int    Positive ambiguous line count that pauses dispatch; omitted on create: no limit
      --device stringArray         Device token; repeat for each device, preserving order
      --devices-file string        UTF-8 file containing one device token per nonempty line
      --failure-threshold int      Positive failed/refused line count that pauses dispatch; omitted on create: no limit
      --key string                 Clave SHARED declarada (obligatoria).
      --kind string                Tipo de cambio: config.set, o facets.set (vista previa) (obligatorio).
      --max-posts-per-second int   Maximum posts per second, from 1 to 50; omitted on resume: unchanged (default 10)
      --name string                Display name; defaults to the bulk change token
  -o, --output string              Output format: table or json (default "table")
      --settle-deadline string     Evidence deadline: duration such as 24h or integer seconds, from 60s to 168h (default "24h")
      --token string               Idempotency token; defaults to the input-derived SHA-256
      --type string                Value type: STRING, LONG, DOUBLE, BOOLEAN or JSON
      --unset[=true|false]         Remove the key instead of setting a value
      --value string               Value as text; use with --type, including for an empty value
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change evidence {#dcctl-bulk-change-evidence}

Export, verify and publish trust for signed bulk-change evidence

### Synopsis

A bulk change's evidence is one signed file: what the instance recorded about the change, captured from one consistent view and signed with the instance's evidence key.

An auditor verifies it offline with verify, against the instance's public trust document and issuer ID, which the instance operator hands over through a channel of their own (trust).

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes
* [dcctl bulk-change evidence export](#dcctl-bulk-change-evidence-export)	 - Download one bulk change's signed evidence file
* [dcctl bulk-change evidence initialize](#dcctl-bulk-change-evidence-initialize)	 - Instance operator: create the instance's evidence issuer
* [dcctl bulk-change evidence trust](#dcctl-bulk-change-evidence-trust)	 - Instance operator: write the instance's public evidence trust document
* [dcctl bulk-change evidence verify](#dcctl-bulk-change-evidence-verify)	 - Verify an evidence file offline against trusted public keys

## dcctl bulk-change evidence export {#dcctl-bulk-change-evidence-export}

Download one bulk change's signed evidence file

### Synopsis

Download one bulk change's signed evidence file to --out.

Requires --tenant, --email and --password for a whole-tenant member with device:read and fleet:export-evidence, and an instance reached over HTTPS (--tls). The file is written to --out only once it has arrived complete and names this tenant and change; a failed download leaves --out as it was. Verify it with dcctl bulk-change evidence verify.

```
dcctl bulk-change evidence export TOKEN [flags]
```

### Options

```
      --out string   File to write the evidence to (required)
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change evidence](#dcctl-bulk-change-evidence)	 - Export, verify and publish trust for signed bulk-change evidence

## dcctl bulk-change evidence initialize {#dcctl-bulk-change-evidence-initialize}

Instance operator: create the instance's evidence issuer

### Synopsis

Create the instance's evidence issuer and its first signing key, and print the issuer ID. Until this has run, every evidence download is refused. Running it again changes nothing and prints the same ID. Requires --email and --password for an instance operator identity holding settings:write, and HTTPS (--tls). It selects no tenant.

```
dcctl bulk-change evidence initialize [flags]
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change evidence](#dcctl-bulk-change-evidence)	 - Export, verify and publish trust for signed bulk-change evidence

## dcctl bulk-change evidence trust {#dcctl-bulk-change-evidence-trust}

Instance operator: write the instance's public evidence trust document

### Synopsis

Write the instance's public evidence trust document to --out and print its issuer ID. Requires --email and --password for an instance operator identity holding settings:read, and HTTPS (--tls). It selects no tenant.

Hand the document and the issuer ID to auditors through a channel of your own. Write it again, and hand it over again, after any evidence key is activated, retired or revoked, and after a restore.

```
dcctl bulk-change evidence trust [flags]
```

### Options

```
      --out string   File to write the trust document to (required)
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change evidence](#dcctl-bulk-change-evidence)	 - Export, verify and publish trust for signed bulk-change evidence

## dcctl bulk-change evidence verify {#dcctl-bulk-change-evidence-verify}

Verify an evidence file offline against trusted public keys

### Synopsis

Verify an evidence file offline. Reads only local files and never contacts an instance.

Requires --trust (the instance's public trust document), --issuer (its evidence issuer ID) and --tenant (the tenant the file must belong to): take all three from the instance operator, not from the file. --change, when given, must be the file's bulk change token.

Exits non-zero on any failure, and prints the verified issuer, tenant, change, capture time, evidence state and trust document ID only after every check passed.

```
dcctl bulk-change evidence verify FILE [flags]
```

### Options

```
      --change string   Expected bulk change token, if known
      --issuer string   Expected evidence issuer ID, from the instance operator (required)
      --trust string    Trusted public key document from the instance operator (required)
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change evidence](#dcctl-bulk-change-evidence)	 - Export, verify and publish trust for signed bulk-change evidence

## dcctl bulk-change lines {#dcctl-bulk-change-lines}

List every page of a bulk change's lines

### Synopsis

List every page of a bulk change's lines.

Filter by posting or settlement. JSON includes the full line evidence; CSV quotes embedded commas, quotes and newlines.

```
dcctl bulk-change lines TOKEN [flags]
```

### Options

```
      --devices-file string   Original UTF-8 device input file to join by ordinal; erased identifiers stay erased
  -o, --output string         Output format: table, json or csv (default "table")
      --posting string        Filter by posting state, for example POSTED
      --settlement string     Filter by settlement state, for example AMBIGUOUS
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change pause {#dcctl-bulk-change-pause}

Pause a bulk change

### Synopsis

Pause a bulk change.

Pause stops new reservations until resume. Abort cancels planned lines permanently. Reserved OTA assignments can still post after a pause or abort. Posted lines keep settling. A fence timeout is reported as an error.

```
dcctl bulk-change pause TOKEN [flags]
```

### Options

```
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change plan {#dcctl-bulk-change-plan}

Planifica un cambio masivo en dispositivos

### Synopsis

Planifica un cambio masivo en dispositivos.

Para `--kind config.set`, indica `--key` junto con `--value` y `--type`, o con `--unset`. Para `--kind facets.set`, indica la clave de una faceta declarada del dispositivo, su tipo y un valor que no esté vacío ni contenga solo espacios.
Targets are repeated --device tokens or a UTF-8 --devices-file with one token per nonempty line.
The default token is SHA-256 of tenant, exact file bytes (or the ordered JSON array of --device values), kind and canonical intent, concatenated in that order. When you create a bulk change, the server refuses a reused token if the kind, intent, set of devices or safety limits differ. Changing only --name returns the original bulk change.
Planning writes nothing and does not check for token reuse. Creating freezes a READY bulk change; review its contract and present the server's contractDigest to start it.

```
dcctl bulk-change plan [flags]
```

### Options

```
      --ambiguity-threshold int    Positive ambiguous line count that pauses dispatch; omitted on create: no limit
      --device stringArray         Device token; repeat for each device, preserving order
      --devices-file string        UTF-8 file containing one device token per nonempty line
      --failure-threshold int      Positive failed/refused line count that pauses dispatch; omitted on create: no limit
      --key string                 Clave SHARED declarada (obligatoria).
      --kind string                Tipo de cambio: config.set, o facets.set (vista previa) (obligatorio).
      --max-posts-per-second int   Maximum posts per second, from 1 to 50; omitted on resume: unchanged (default 10)
      --name string                Display name; defaults to the bulk change token
  -o, --output string              Output format: table or json (default "table")
      --settle-deadline string     Evidence deadline: duration such as 24h or integer seconds, from 60s to 168h (default "24h")
      --token string               Idempotency token; defaults to the input-derived SHA-256
      --type string                Value type: STRING, LONG, DOUBLE, BOOLEAN or JSON
      --unset[=true|false]         Remove the key instead of setting a value
      --value string               Value as text; use with --type, including for an empty value
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change readiness {#dcctl-bulk-change-readiness}

Report whether this instance can run bulk changes

### Synopsis

Report the writer protocol version, fresh database enforcement state,
executable operation kinds and orphaned device attribute and generation rows in your tenant.
Requires fleet:operate; scoped members are refused.

Exit status is zero only when enforcement is ENFORCED and orphanedAttributeRows is zero; that
says the database enforces the writer protocol.
From v1.10, an upgraded instance with enforcement ENFORCED and zero orphaned rows lists
config.set as executable. In v1.9 enforcement is not installed and no kind is executable, so
the command exits non-zero.
If the orphan count cannot be read the command reports the error and exits non-zero. The query
is an expensive diagnostic (it counts rows); run it when you need the answer, do not poll it.
Use -o json for JSON output. The bulk-change command includes driverProtocol and
kindAvailability when the server provides them. The deprecated dcctl fleet-op readiness
alias uses the original readiness query and reports only protocolVersion, enforcement,
executableKinds and orphanedAttributeRows.

```
dcctl bulk-change readiness [flags]
```

### Options

```
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change resolve {#dcctl-bulk-change-resolve}

Resolve ambiguous lines of a bulk change as confirmed or failed

### Synopsis

Resolve ambiguous lines of a bulk change as confirmed or failed.

Select lines with --ordinals or every ambiguous line with --all-ambiguous. Lines that are not ambiguous are left unchanged.
A note of 1 to 1000 characters records why. The verdict is a person's, not device evidence: a later report that contradicts it sets the line's evidence flag.
Resolving needs a person's own sign-in with a second factor verified within the last five minutes. When the server asks for a fresher one, the command signs in again and asks for a new authenticator code (a recovery code does not count).

```
dcctl bulk-change resolve TOKEN [flags]
```

### Options

```
      --all-ambiguous[=true|false]   Resolve every ambiguous line instead of selecting ordinals
      --note string                  Why, from 1 to 1000 characters (required)
      --ordinals ints                Positions of the lines to resolve, starting at 1
  -o, --output string                Output format: table or json (default "table")
      --verdict string               Verdict: confirmed or failed (required)
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change resume {#dcctl-bulk-change-resume}

Resume a paused bulk change within its approved contract

### Synopsis

Resume a paused bulk change within its approved contract.

Omitted limits remain unchanged. Without --contract-digest, the client asks the server for a resume preview and uses its digest. A wider contract is refused in this release.

```
dcctl bulk-change resume TOKEN [flags]
```

### Options

```
      --ambiguity-threshold int    Positive ambiguous line count that pauses dispatch; omitted on create: no limit
      --contract-digest string     Reviewed server contract digest; default: request a server resume preview
      --failure-threshold int      Positive failed/refused line count that pauses dispatch; omitted on create: no limit
      --max-posts-per-second int   Maximum posts per second, from 1 to 50; omitted on resume: unchanged (default 10)
  -o, --output string              Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change reverse {#dcctl-bulk-change-reverse}

Preview or create the reversal of a DISPATCHED or ABORTED config.set bulk change

### Synopsis

Preview or create the reversal of a DISPATCHED or ABORTED config.set bulk change.

The server must still have the original lines. You cannot reverse a reversal or a snapshot bulk change.
A reversal is a new bulk change that puts back, line by line, the value each device held before the original.
Without --create nothing is written: the server reports how many lines are eligible for reversal, how many of those show later changes to the key, how many were erased, already reversed or never applied, and the digests.
With --create the reversal is created in READY; review its contract and start it like any bulk change.
The server checks again before posting. It refuses a line with CHANGED_SINCE after any later write to that key, even with the same value. It also refuses the line if a configuration revision added or removed the key or changed its type or value. Use --override-changed for every selected line or --override-ordinals for specific lines to bypass this check. Creating with an override needs a second factor verified within the last five minutes: when the server asks for a fresher one, the command signs in again and asks for a new authenticator code (a recovery code does not count).
Repeating --create with the same --token and the same request returns the first reversal.

```
dcctl bulk-change reverse TOKEN [flags]
```

### Options

```
      --ambiguity-threshold int         Positive ambiguous line count that pauses dispatch; omitted on create: no limit
      --create[=true|false]             Create the reversal in READY; without it nothing is written
      --failure-threshold int           Positive failed/refused line count that pauses dispatch; omitted on create: no limit
      --max-posts-per-second int        Maximum posts per second, from 1 to 50; omitted on resume: unchanged (default 10)
      --name string                     Display name; defaults to the reversal token
      --ordinals ints                   Positions of the original's lines to reverse, starting at 1; default: every applied line
  -o, --output string                   Output format: table or json (default "table")
      --override-changed[=true|false]   Override CHANGED_SINCE for every selected line. Needs a recent second factor
      --override-ordinals ints          Override CHANGED_SINCE for these lines. Needs a recent second factor
      --settle-deadline string          Evidence deadline: duration such as 24h or integer seconds, from 60s to 168h (default "24h")
      --token string                    Token of the reversal, unique within the tenant (required)
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change start {#dcctl-bulk-change-start}

Start a reviewed READY bulk change

### Synopsis

Start a reviewed READY bulk change.

Present --contract-digest exactly as returned by the server after reviewing its contract. The client never computes an approval digest.

```
dcctl bulk-change start TOKEN [flags]
```

### Options

```
      --contract-digest string   Exact server contract digest you reviewed (required)
  -o, --output string            Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change state {#dcctl-bulk-change-state}

Count the devices of a snapshot or a group by their state

### Synopsis

Count the devices of a snapshot or a group by their state.

Name the devices with --snapshot (a fleet target snapshot's token) or --group (a device group's
token, read as it is now; --group-version pins a published version of a dynamic group).
--by chooses what to count by:
```
  config-sync  how each device's reported configuration compares with the configuration
               currently desired of it: IN_SYNC, PENDING, REJECTED, NEVER_REPORTED or
               NOT_CONFIGURED. A device that applied an older revision is PENDING.
  device-type  the token of each device's type.
```
At most --first values are listed, largest first; the devices of every further value are added
up in one "(other values)" row (otherCount in JSON), so the rows always sum to the device count.
A set with no devices prints a device count of 0 and exits 0.
Only devices you can read are counted. Requires device:read.
A refusal is reported with the server's code first, for example SNAPSHOT_NOT_FOUND,
SNAPSHOT_INCOMPLETE, GROUP_NOT_FOUND or TARGET_TOO_LARGE.
A large set reads every device; run it when you need the answer, do not poll it.

```
dcctl bulk-change state [flags]
```

### Options

```
      --by string           What to count by: config-sync or device-type (default "config-sync")
      --first int           Maximum number of values listed, from 1 to 200 (default 50)
      --group string        Token of the device group to count
      --group-version int   Published version of a dynamic --group; default: the active version
  -o, --output string       Output format: table or json (default "table")
      --snapshot string     Token of the fleet target snapshot to count
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl bulk-change status {#dcctl-bulk-change-status}

Inspect dispatch and evidence for a bulk change

### Synopsis

Inspect dispatch and evidence for a bulk change.

Exit 0 only for DISPATCHED with CLOSED evidence, 3 for PAUSED, 4 for ABORTED, and 1 for other states or errors. DISPATCHED with OPEN evidence is still awaiting verdicts.
--watch polls until completion, pause, abort or interruption. JSON watch output is one object per line.

```
dcctl bulk-change status TOKEN [flags]
```

### Options

```
  -o, --output string        Output format: table or json (default "table")
      --watch[=true|false]   Wait for DISPATCHED+CLOSED, pause or abort; interrupt to stop waiting
```

### Options inherited from parent commands

```
      --email string        identity email (required when signing in)
  -h, --help[=true|false]   help for bulk changes
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     identity password (required when signing in)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for offline verification, or for changes and export without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl bulk-change](#dcctl-bulk-change)	 - Plan, run and inspect device bulk changes

## dcctl config-schema {#dcctl-config-schema}

Print this release's instance configuration JSON Schema

### Synopsis

Print the embedded JSON Schema for the instance document mounted at
/etc/dci-config/instance. Output is JSON only and works offline. This describes
this binary's build; use the exact target release's dcctl or download
instance-config.schema.json from that GitHub Release. It is not a Helm values
or per-service config schema. Startup additionally checks semantic and
cross-field constraints.

```
dcctl config-schema [flags]
```

### Examples

```
  dcctl config-schema > instance-config.schema.json
```

### Options

```
  -h, --help[=true|false]   help for config-schema
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl dead-letters {#dcctl-dead-letters}

Inspect dead letters for failed, refused or unconfirmed work

### Synopsis

Inspect dead letters for failed, refused or unconfirmed work.

Dead letters cover detection actions, alarm notifications, device replies to commands,
connector dispatches, device events, commands and control-plane updates. The platform
can refuse work before the delivery cap. A no-outcome record means deliveries ran
out without confirmation. The work may have succeeded.

NOTHING REPLAYS THESE. The record helps you diagnose the problem. The consequences
of a failure still stand. An alarm that was not raised was not raised.

This reads the operator plane and authenticates as an identity, not as a tenant.

### Options

```
      --email string        identity to authenticate as (required)
  -h, --help[=true|false]   help for dead-letters
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl dead-letters list](#dcctl-dead-letters-list)	 - List dead letters, newest first

## dcctl dead-letters list {#dcctl-dead-letters-list}

List dead letters, newest first

### Synopsis

List dead letters, newest first.

Narrow with --tenant, --kind, --source and --since. -o json prints the same records
as one JSON object (letters, total, truncated) and nothing else on stdout. Reading is bounded by --pages:
when more records exist than were fetched, the output says so rather than letting a
truncated list read as a complete one.

```
dcctl dead-letters list [flags]
```

### Examples

```
  dcctl dead-letters list --email ops@example.com --password <password>
  dcctl dead-letters list --tenant acme --kind detection-action --email ops@example.com --password <password>
  dcctl dead-letters list --source event-processing --since 2026-11-01T00:00:00Z --email ops@example.com --password <password> -o json
```

### Options

```
  -h, --help[=true|false]   help for list
      --kind string         only this kind: detection-action, notification, command-response, connector-dispatch, event, command, control-fact
  -o, --output string       output format: table or json (default "table")
      --page int            records per server round-trip (default 50)
      --pages int           how many pages to fetch before stopping (default 4)
      --since string        only records from this RFC3339 time onward (e.g. 2026-09-04T00:00:00Z)
      --source string       only records written by this functional area
  -t, --tenant string       only this tenant's records (ID or visible name)
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl dead-letters](#dcctl-dead-letters)	 - Inspect dead letters for failed, refused or unconfirmed work

## dcctl destroy {#dcctl-destroy}

Destroy a DeviceChain instance

### Synopsis

Removes a DeviceChain instance — the inverse of bootstrap.

The instance argument must be a plain instance name, with no path separators;
"." and ".." are refused.

This deletes the instance and ALL ITS DATA, in this order: its Helm release; its
own infrastructure — the broker and event store — by "tofu destroy" over the
instance's infrastructure state; its database and login on the shared relational
store; its namespace, waiting until it is gone; and, last, its local state under
~/.devicechain/instances/\<instance>. The root-key escrow is kept. A destroy that
fails part-way keeps the local state, and running it again resumes.

Once the namespace is gone, destroy also removes the instance's event-store
backups (WAL archive and base backups) from the cluster's in-cluster object store:
everything under the exact path the event store was archiving to, read from it
before anything was changed, and it checks that the path is empty afterwards.
Backups in an object store you supplied (install --backup-credentials-file) are
never deleted; destroy prints where they are. --keep-backups keeps in-cluster
backups too — use it when you mean to rebuild the instance from them with
"dcctl bootstrap --restore-tsdb-from", because a destroy without it deletes the
archive that restore would read. If the object store cannot be reached, destroy
still finishes and names the archive it left.

If the instance's infrastructure state is missing or empty but its broker or event
store is running, or the state cannot be read, or it still holds the cluster's shared
prerequisites (an instance built by an older dcctl), destroy refuses before changing
anything. --without-state removes such an instance anyway: it skips "tofu destroy"
and removes the instance by its Helm release, database and login, and namespace,
saying that tofu destroy was skipped and what it left on the cluster.

The cluster, and the shared prerequisites "dcctl install" put there, are never
touched — other instances may be using them, and destroy leaves the cluster
running whether or not dcctl created it. To delete a local cluster, do it by
hand: kind delete cluster --name \<name>

Which cluster the instance is in comes from a record written at bootstrap, not
from the instance's name. --kube-context may name that same context; one naming
a different context is refused, and the refusal says how to remove a record that
is wrong. With no record, --kube-context says where the instance is. An instance
bootstrapped before dcctl recorded this has no record, and with no --kube-context
destroy guesses the cluster from the instance name and says so; a guess is never
used to declare the cluster gone. Run "dcctl instances list" to see these instances.
Local state for a missing cluster is cleared only when the instance has a record
of its cluster and that cluster's recorded context no longer answers. Otherwise
the normal uninstall runs and fails if the cluster cannot be reached. Pass
--kube-context to name the cluster, or remove the instance's directory by hand
if its cluster is really gone.

Use --all to destroy every instance on this machine.

```
dcctl destroy <provider> <instance> [flags]
```

### Examples

```
  dcctl destroy local my-instance
  # see what would be removed first
  dcctl destroy local my-instance --dry-run
  # keep the event-store backups, to rebuild the instance from them
  dcctl destroy local my-instance --keep-backups --yes
  dcctl destroy --all --yes
```

### Options

```
      --all[=true|false]             destroy EVERY instance on this machine (takes no arguments)
      --dry-run[=true|false]         print what would happen without destroying anything
  -h, --help[=true|false]            help for destroy
      --keep-backups[=true|false]    keep the instance's event-store backups in the cluster's in-cluster object store (they are removed by default; backups in an object store you supplied are never removed). Use it to rebuild the instance from them with --restore-tsdb-from
      --kube-context string          kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)
      --without-state[=true|false]   skip tofu destroy and remove the instance by its release, database, login and namespace (for an instance whose infrastructure state is lost)
  -y, --yes[=true|false]             assume yes for prompts
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl device {#dcctl-device}

Act as a device

### Synopsis

Enroll a device, inspect its credentials, or authorize recovery of a deleted token.

Registration uses the device's provisioning profile. Credential inspection and token recovery
use an operator's tenant credentials; recovery is recorded in the audit log.

### Options

```
  -h, --help[=true|false]   help for device
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl device credentials](#dcctl-device-credentials)	 - Show a device's credentials and certificate renewal history as JSON
* [dcctl device recover-token](#dcctl-device-recover-token)	 - Authorize early reuse of a deleted device token
* [dcctl device register](#dcctl-device-register)	 - Register a device through a provisioning profile, as the device would
* [dcctl device token-quarantine](#dcctl-device-token-quarantine)	 - Show a deleted device token's quarantine status as JSON

## dcctl device credentials {#dcctl-device-credentials}

Show a device's credentials and certificate renewal history as JSON

```
dcctl device credentials DEVICE_TOKEN [flags]
```

### Options

```
      --before-renewal string   show renewals older than this renewal ID
      --email string            tenant identity with device:write
  -h, --help[=true|false]       help for credentials
  -i, --instance string         instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string              one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --page int32              credentials page number (default 1)
      --page-size int32         maximum entries per list (default 100)
      --password string         password for the tenant identity
  -s, --server string           instance host for platform API calls (default "localhost")
  -t, --tenant string           tenant ID or visible name of the device owner
      --tls[=true|false]        use HTTPS for platform endpoints (default true)
```

### SEE ALSO

* [dcctl device](#dcctl-device)	 - Act as a device

## dcctl device recover-token {#dcctl-device-recover-token}

Authorize early reuse of a deleted device token

### Synopsis

Authorize early reuse of a quarantined token as an operator with device:write.

Run dcctl device token-quarantine \<token> to read the current deletion generation.

With --certificate-fingerprint and --deletion-generation, authorize one verified
registration for this deletion and SHA-256 leaf fingerprint. Connect the device
to claim it.
With --device-type and --deletion-generation, create the device using the
quarantine override.
Both operations are audited. Strict MQTT still requires the broker drain.

```
dcctl device recover-token <token> [flags]
```

### Options

```
      --certificate-fingerprint string   SHA-256 hex fingerprint of the exact certificate to register
      --deletion-generation string       deletion generation returned by deviceTokenQuarantine
      --device-type string               device type token for an immediate create
      --email string                     identity with device:write
  -h, --help[=true|false]                help for recover-token
  -i, --instance string                  instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string                       one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string                  operator password
  -s, --server string                    instance host for platform API calls (default "localhost")
  -t, --tenant string                    tenant that owns the token
      --tls[=true|false]                 use https for platform endpoints
```

### SEE ALSO

* [dcctl device](#dcctl-device)	 - Act as a device

## dcctl device register {#dcctl-device-register}

Register a device through a provisioning profile, as the device would

### Synopsis

Play a device registering itself: present a provisioning profile's key and secret
with a serial number, and receive the device's token and MQTT client id.

The device makes its own credential. This command generates it (32 random bytes, base64url) and
SAVES IT TO --material-file BEFORE SENDING anything, so a retry, a crash or a second run all
present the same credential and a registration whose answer was lost is recognised as a replay,
not refused as a second device. An existing file is reused, never overwritten. The platform keeps
only a digest of the credential, so the file is the only copy: keep it with the device.

The credential is the MQTT username "\<tenant>:\<credential>" with no password. The command
prints it only if this run created the material file and the outcome is not REPLAYED.
Otherwise it prints the device's details and points you to the file.

It follows the endpoint's client contract. On 429 and 503 it uses Retry-After if it gives a
positive whole number of seconds. It caps the base wait at 5 minutes, then adds up to 100%
random jitter. Otherwise it uses the same backoff as for a network error or a recoverable 5xx, from
1 second to 5 minutes with full jitter. Refusals that need a person (400, 401, 403, 404, 409,
413, 422, 501, a misconfigured profile) are not retried.

The provision secret is read from --secret, from --secret-file, or from the environment
variable DCCTL_PROVISION_SECRET. Give at most one of the two flags (both is an error); either
wins over the variable. Prefer the file or the variable, which keep it out of the process
listing.

The request carries the provision secret, so it always goes over https. --insecure-plaintext
sends it over plaintext http instead, which exposes the secret to anyone on the path; it exists
for a local test cluster without a certificate. A redirect from the server is never followed
(a plain-http ingress that answers 308 would otherwise make the secret travel twice), and is
reported as an error.

The endpoint needs the instance's API ingress, and --server is that ingress host exactly as for
the other commands.

```
dcctl device register [flags]
```

### Examples

```
  dcctl device register --server dc.example.com --tenant acme \
      --key acme-sensors-2026 --secret-file ./provision.secret \
      --external-id SN-000123 --material-file ./SN-000123.credential
```

### Options

```
      --external-id string                the device's serial number or other external id (required)
  -h, --help[=true|false]                 help for register
      --insecure-plaintext[=true|false]   send the request over plaintext http, secret included; for a local test cluster only
  -i, --instance string                   instance id: use the host declared on the cluster unless you give --server. Registration uses HTTPS unless you set --insecure-plaintext
      --key string                        the provisioning profile's provision key (required)
      --material-file string              file the device's credential is saved to before it is sent, and read back on a re-run (required)
      --max-attempts int                  give up after this many sends (0 keeps trying until --timeout) (default 10)
      --name string                       optional device name, used only when the registration creates the device
      --secret string                     the provisioning profile's provision secret; prefer --secret-file or $DCCTL_PROVISION_SECRET
      --secret-file string                file holding the provision secret
  -s, --server string                     instance host for platform API calls (default "localhost")
  -t, --tenant string                     tenant the device registers into (required)
      --timeout duration                  give up after this long overall (0 for no limit) (default 10m0s)
```

### SEE ALSO

* [dcctl device](#dcctl-device)	 - Act as a device

## dcctl device token-quarantine {#dcctl-device-token-quarantine}

Show a deleted device token's quarantine status as JSON

### Synopsis

Read a deleted device token's quarantine status as an operator with device:write.

The JSON result includes the deletionGeneration to pass to recover-token,
whether the token is quarantined, and availableAt in UTC when the server
can report when ordinary reuse is allowed. An availableAt of null means
there is no pending reuse time to report. The result is null when there
is no deletion record for the token.

```
dcctl device token-quarantine <token> [flags]
```

### Options

```
      --email string        tenant identity with device:write
  -h, --help[=true|false]   help for token-quarantine
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the tenant identity
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name of the token owner
      --tls[=true|false]    use HTTPS for platform endpoints (default true)
```

### SEE ALSO

* [dcctl device](#dcctl-device)	 - Act as a device

## dcctl disable-area {#dcctl-disable-area}

Turn off an area-bound functional area on a running instance, keeping its data

### Synopsis

Takes one functional area out of an instance that is already running, and keeps
its data. In this release it works only for an area that is bound to its own database
login and its own mint credential — automation — because such an area keeps
its rows in a schema of its own that nothing else serves, and that a tenant purge still
clears while the area is off. Any other area is refused, and the refusal says why: an
enabled area may hold data, and taking it out of the deployment would leave that data with
nothing serving it.

It takes the area out of the instance's declaration and applies the instance the way
'dcctl upgrade' does, at the version the instance is already on, which removes the area's
Deployment and migration Job and user-management's mount of the area's credential. It then
removes what the release never owned, in this order:

```
  1. the area's retained failed migration Jobs and their pods;
  2. the area's database login. dcctl checks that its provisioner created the login
     named <instance>_<area> and checks its roles and privileges. The login can have both
     permission to connect and grants from the migration Job. If it owns anything, dcctl
     refuses to drop it. The precheck reports object counts by database.
     dcctl then switches the login to NOLOGIN and ends its sessions (one that will not
     end stops the command). If the final check finds any objects it owns, dcctl names up
     to ten and drops nothing. It drops only a login that owns nothing, after revoking
     every privilege it was granted in the instance's database. No statement the command
     sends can drop a table;
  3. automation's five Secrets, if present: its mint credential, database login, runtime and
     migration configuration documents and intent-event cursor key. Only a Secret this
     instance's dcctl wrote is deleted; any other is refused.
```

The area's schema and rows are never touched. Enabling the area again ('dcctl enable-area')
restores login access and recreates missing credentials. The same data is there.

A refusal made before the first change (a Secret dcctl did not write, a login that owns
something) leaves the instance exactly as it was. If cleanup stops after the area leaves
the release, the area stays off and its data stays in place. Check the changes the run
reports. The login may still allow connections, be set to NOLOGIN or already be gone.
Fix the cause and run the command again to finish cleanup. Rerun an interrupted command
too. Asking for an area that is already off, with nothing left behind, changes nothing.
The command first checks that the cluster really no longer runs the area, and if it still
does, takes it out of the release as an ordinary run would. After a database restore,
'dcctl upgrade' recreates the area's login and Secrets if the area is still enabled.

It does not move the instance's version. It refuses when this dcctl belongs to a different
release than the instance's services; upgrade the instance first. An area that is part of the
profile the instance was bootstrapped with is refused, and so is a removal that would leave
the enabled areas in a set that cannot be deployed (another enabled area needs this one).
It needs 'tofu' on PATH and this machine's state for the instance.

```
dcctl disable-area <provider> <instance> <area> [flags]
```

### Examples

```
  # See what would happen first
  dcctl disable-area local devicechain automation --dry-run

  # Take automation out of an instance, keeping its data
  dcctl disable-area local devicechain automation

  # name the cluster explicitly; it must be the one recorded at bootstrap
  dcctl disable-area local prod automation --kube-context prod
```

### Options

```
      --dry-run[=true|false]   print what would happen without changing anything
      --escrow-file string     where this instance's root-key escrow artifact lives (default: recorded path, otherwise ~/.devicechain/escrow/<instance>-rootkey.escrow). dcctl checks the header against the running key. Set DCCTL_ESCROW_PASSPHRASE to verify the key inside or create a missing file
  -h, --help[=true|false]      help for disable-area
      --kube-context string    kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl doctor {#dcctl-doctor}

Check the automation area's boundary on an instance

### Synopsis

Read the automation area's boundary from the cluster and say, check by check, whether
it holds. The area signs in to the database as a login of its own, mounts a reduced configuration
document, and holds no broker credential; each of those is a fact about objects the install wrote.

This reads the cluster. It opens no database connection and presents no credential, and its one
network probe is an anonymous client against the broker, which must be refused.

Checks report pass, fail or unknown. The migration check can also report not-retained.

```
  db-secret         the area's database Secret exists and names a login of its own, not the instance owner's
  migration         the migration Job completed (pass) or failed (fail). A successful Job is removed once it
                    completes, so a missing Job is reported as not-retained and judges nothing
  privileges        always unknown, reported as "privileges not re-verified since pod start": a Ready
                    pod, a completed migration Job and the grant report taken at startup all describe
                    the moment the pod started, and seeing the grants now takes a database login
  serving-pods      the serving pods are Ready and take their database login from the area's Secret
  config-wiring     the pods mount the area's reduced document, never the instance document or the
                    migrate document
  config-document   the mounted document passes the area's allow-list and matches the pod template's digest
  runtime-load      every pod running now reads its configuration through the area's reduced loader:
                    the image its container runs is, by digest, the automation image of this dcctl's
                    own release; the container is started as the area by the image's own entrypoint,
                    with no volume mounted over the directory its binary is run from;
                    its mount at /etc/dci-config is the area's document, whole, with nothing mounted
                    over it; and the document passes the allow-list, carries the digest the pod was
                    stamped with and has not been written since the pod started. It passes or is
                    unknown, never fail: a pod of another release, a pod mid-rollout, an image
                    override, another registry or a locally built image is unknown
  broker-anonymous  the broker refuses a client presenting no credential. Only the broker's own refusal
                    passes; a probe that could not decide is unknown. Only the client listener is probed
```

If the instance does not declare the area, dcctl prints a heading and a note (a JSON report
with --json) and exits 0, or 1 with --expect-fail.
A missing instance or an instance whose existence cannot be established is an error.
serving-pods ignores terminating and completed pods and requires at least one Ready serving pod.
config-wiring and runtime-load check every live pod, including terminating pods. During a rolling
upgrade, config-wiring can pass while old pods still mount the right documents. runtime-load
reports unknown if any live pod runs another release's image.
It recognises the image only with the dcctl of the release the instance runs ('dcctl version' prints
the digest it recognises); a pass shows the loader and the document wired to it, not a record of the
bytes a process read.

By default, the command exits 1 if any check fails, 2 if none fails and some are unknown,
and 0 otherwise. A not-retained migration does not affect the exit status. With the area
declared, privileges is always unknown, so a healthy instance exits 2 by design. The report
lists the unknowns. Only a successful --expect-fail can give you 0 with the area declared.
Failure to establish that the instance exists is an error. Later read failures can leave
individual checks unknown. With --json, only the JSON report goes to stdout.

--expect-fail CHECK is the negative control: it exits 0 only when the run exits 1, CHECK is the check
that failed, and every other check holds its healthy baseline. Another fault elsewhere, or an exit of
2, does not satisfy it.

```
dcctl doctor [flags]
```

### Examples

```
  # exits 1 if any check fails, 2 if none fails and some are unknown, 0 otherwise
  dcctl doctor --instance default
  dcctl doctor --instance default --kube-context prod --json
  # the negative control: exits 0 only when broker-anonymous alone fails
  dcctl doctor --instance default --expect-fail broker-anonymous
```

### Options

```
      --expect-fail string    the negative control: succeed only when this check alone fails and every other check holds its healthy baseline
  -h, --help[=true|false]     help for doctor
      --instance string       instance id; its objects are read from namespace dci-<instance> (default "default")
      --json[=true|false]     print the report as JSON (the only thing written to stdout)
      --kube-context string   kubeconfig context (default: current context)
      --timeout duration      bound the whole check (default 2m0s)
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl enable-area {#dcctl-enable-area}

Turn on a functional area on a running instance

### Synopsis

Deploys one or more functional areas on a running instance. For example,
you can add outbound-connectors, ai-inference, mcp or automation to an instance
set up with the default profile. At bootstrap, use 'dcctl bootstrap --enable-area'.

The area names are checked against the area catalog before anything touches the
cluster, and the instance's resulting area set is checked for unmet dependencies
before anything is written. An unknown name or a missing dependency changes
nothing.

It records the areas in the instance's declaration, then applies the instance the
way 'dcctl upgrade' does — the instance's message broker and event store, the
configuration document its services read, and its Helm release — at the version
the instance is already on, and waits for every area to be ready. The next
'dcctl upgrade' reads the same declaration, so it keeps the areas.

It does not move the instance's version. It refuses when this dcctl belongs to a
different release than the instance's services, because it would apply this
release's chart and infrastructure configuration under the old images; upgrade
the instance first. It needs 'tofu' on PATH and this machine's state for
the instance. It can create a database login and store its password in a Secret
for each area that needs one. Automation also gets its own mint credential in a
separate Secret.

Asking for an area the instance already runs is not an error. When every area
named is already declared and the instance's last run ended Ready, nothing is
changed. When the last run did not end Ready, it applies the instance again,
which finishes an earlier enable-area that stopped part of the way.

Some areas need configuration after deployment. An administrator must register
a model provider for ai-inference. Reading intents requires intent:read, which
no built-in role grants. Intent management and observation are covered by the
versioning policy, which also covers opting in to the automation area and using
its automationInfo query. Intent promotion review and activation remain in
Preview. Intent activation is unavailable in v2.0.

To take an area out again, see 'dcctl disable-area'. Only automation can be
disabled today. It has its own database login and mint credential and keeps its
data in its own schema. Every other area stays, because it may hold data, and
removing it would leave that data with nothing serving it.

```
dcctl enable-area <provider> <instance> <area> [<area>...] [flags]
```

### Examples

```
  # Add the outbound connectors area to an instance
  dcctl enable-area local devicechain outbound-connectors

  # Add two areas at once, and see what would happen first
  dcctl enable-area local devicechain outbound-connectors mcp --dry-run

  # name the cluster explicitly; it must be the one recorded at bootstrap
  dcctl enable-area local prod update-management --kube-context prod
```

### Options

```
      --dry-run[=true|false]   print what would happen without changing anything
      --escrow-file string     where this instance's root-key escrow artifact lives (default: recorded path, otherwise ~/.devicechain/escrow/<instance>-rootkey.escrow). dcctl checks the header against the running key. Set DCCTL_ESCROW_PASSPHRASE to verify the key inside or create a missing file
  -h, --help[=true|false]      help for enable-area
      --kube-context string    kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl events {#dcctl-events}

Inspect a tenant's events

### Synopsis

Inspect events a tenant's devices sent to the platform.

These commands read the tenant plane as a member of the tenant, so they show what that
member's console shows, under the same grants.

### Options

```
      --email string        identity to authenticate as; it must be a member of the tenant (required)
  -h, --help[=true|false]   help for events
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant whose events are read (required)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl events failed](#dcctl-events-failed)	 - List the events the platform refused or could not store

## dcctl events failed {#dcctl-events-failed}

List the events the platform refused or could not store

### Synopsis

List the events the platform refused or could not store for a tenant, newest first:
the answer to "why isn't my device's data showing up".

Each record names the reason and the platform's error. When available, it also shows
the device token the SENDER claimed. The claim does not prove the device exists.
Narrow with --reason, --device, --since and --until. Reading is bounded by --limit:
when more records match than were fetched, the output says so rather than letting a
truncated list read as a complete one. The server reads at most 31 days back; an older
--since is treated as 31 days ago. Durations have no day unit, so 31 days is 744h.

With --provenance, show the recorded principal kind and target device. Records without
provenance show unknown.

With --summary, print the count of failures per reason since --since (default 24h), with
the devices that account for the most of each. Counts include records the platform folded
into a count rather than itemizing.

This is a report, not a queue: nothing is re-sent or replayed, and the original event is
not fetched. The PAYLOAD column says only whether the platform still holds it.

It needs device:write on the tenant, and is refused for a member whose access is limited
to some customers.

```
dcctl events failed [flags]
```

### Examples

```
  dcctl events failed -t acme --email ops@acme.example --password ... --reason device-not-found
  dcctl events failed -t acme --email ops@acme.example --password ... --device sensor-17 --since 6h
  dcctl events failed -t acme --email ops@acme.example --password ... --summary -o json
```

### Options

```
      --device string             only this device token, as the sender named it
  -h, --help[=true|false]         help for failed
      --limit int                 most records to fetch (default 100)
  -o, --output string             output format: table or json (default "table")
      --provenance[=true|false]   show the recorded principal kind and target device
      --reason string             only this reason: INVALID, API_CALL_FAILED, DEVICE_NOT_FOUND, UNAUTHENTICATED, DEVICE_DISABLED, NOT_GATEWAY_CHILD, INTEGRATION_ALIAS_MISMATCH, DECODE_FAILED, UNKNOWN (any case; '-' for '_')
      --since string              only records from this RFC3339 time onward, or this long ago (e.g. 2026-09-04T00:00:00Z or 6h); the server reads at most 31 days back
      --summary[=true|false]      count failures per reason instead of listing them (default window 24h)
      --until string              only records up to this RFC3339 time, or up to this long ago
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant whose events are read (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl events](#dcctl-events)	 - Inspect a tenant's events
* [dcctl events failed replay](#dcctl-events-failed-replay)	 - Replay failed events into a tenant's history (Preview)
* [dcctl events failed replays](#dcctl-events-failed-replays)	 - List a tenant's recent replay jobs, or show one (Preview)

## dcctl events failed replay {#dcctl-events-failed-replay}

Replay failed events into a tenant's history (Preview)

### Synopsis

Replay failed events into a tenant's history, after the cause of the failure is corrected.

Preview. Off until an operator runs "dcctl upgrade PROVIDER INSTANCE --failed-event-replay".
The command first asks the instance whether it accepts replays and stops before sending
anything when it does not, dry runs included. Only events that failed after replay was
switched on can be replayed.

At least one selector is required, and all selectors must match. Use --dry-run to see what
would happen to each event. A submitted job is followed until every event has a result; its
ID is printed first, so "dcctl events failed replays JOB" can show it again.

To recover a submission whose answer was lost, repeat it with the same --request-id and the
same selectors. --since and --until must be RFC3339 times in both runs: a duration such as
6h means another time on every run, and the repeat is refused.

It needs device:write on the tenant, and is refused for a member whose access is limited
to some customers.

```
dcctl events failed replay [flags]
```

### Options

```
      --device string          filter by the claimed device token
      --dry-run[=true|false]   report what would happen to each event without replaying it
  -h, --help[=true|false]      help for replay
      --id stringArray         opaque failure ID (repeatable)
      --limit int              maximum candidates (1–100) (default 100)
  -o, --output string          output format (table or json) (default "table")
      --reason string          filter by failure reason
      --request-id string      reuse this ID with the same selectors to recover an earlier submission; --since and --until must be RFC3339 times, not durations
      --since string           include failures since an RFC3339 time or relative duration
      --source-area string     filter by the service that recorded the failure
      --until string           include failures until an RFC3339 time or relative duration
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant whose events are read (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl events failed](#dcctl-events-failed)	 - List the events the platform refused or could not store

## dcctl events failed replays {#dcctl-events-failed-replays}

List a tenant's recent replay jobs, or show one (Preview)

### Synopsis

List a tenant's recent failed-event replay jobs, newest first. With a job ID, show what
happened to each event in that job.

Preview. Stored jobs stay readable while the instance does not accept new replays.

It needs device:write on the tenant, and is refused for a member whose access is limited
to some customers.

```
dcctl events failed replays [JOB] [flags]
```

### Options

```
  -h, --help[=true|false]   help for replays
      --limit int           most jobs to list (1–50) (default 10)
  -o, --output string       output format (table or json) (default "table")
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant whose events are read (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl events failed](#dcctl-events-failed)	 - List the events the platform refused or could not store

## dcctl executor {#dcctl-executor}

Manage the in-cluster executor (Preview)

### Synopsis

Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.

### Options

```
  -h, --help[=true|false]     help for executor
      --kube-context string   kube-context to target (default: current context)
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl executor enroll](#dcctl-executor-enroll)	 - Install and verify the executor (Preview)
* [dcctl executor manage](#dcctl-executor-manage)	 - Permitir que el proveedor inscrito solicite cambios en una instancia (Preview)
* [dcctl executor releases](#dcctl-executor-releases)	 - Manage the releases the executor may deploy (Preview)
* [dcctl executor run](#dcctl-executor-run)	 - Ejecutar en esta máquina las solicitudes que acepta el ejecutor (Preview)
* [dcctl executor status](#dcctl-executor-status)	 - Show enrollment, capability and pending operations
* [dcctl executor unenroll](#dcctl-executor-unenroll)	 - Remove the executor, leaving instances and resource definitions
* [dcctl executor unmanage](#dcctl-executor-unmanage)	 - Retirar la aprobación concedida con `executor manage` (Preview)

## dcctl executor enroll {#dcctl-executor-enroll}

Install and verify the executor (Preview)

### Synopsis

Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.

Enrollment requires an escrow artifact whose fingerprint matches the deployed root key for every instance (OwnerOffline).

```
dcctl executor enroll [flags]
```

### Options

```
      --dry-run[=true|false]   validate enrollment and run read-only checks, then print the objects that would be applied
      --escrow-dir string      directory containing existing instance root-key escrow artifacts (default: the dcctl escrow directory)
  -h, --help[=true|false]      help for enroll
      --image string           executor image pinned as ref@sha256:<64 lowercase hex digits>
      --owner string           executor owner (DNS label, at most 63 characters)
```

### Options inherited from parent commands

```
      --kube-context string   kube-context to target (default: current context)
```

### SEE ALSO

* [dcctl executor](#dcctl-executor)	 - Manage the in-cluster executor (Preview)

## dcctl executor manage {#dcctl-executor-manage}

Permitir que el proveedor inscrito solicite cambios en una instancia (Preview)

### Synopsis

Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.

Records your approval, as the owner of this cluster, that the enrolled provider may
request upgrades and area changes of this one instance. The provider console shows the
plan digest to approve. You are asked to type the instance's name; there is no flag
that skips it.

It approves no change by itself. Each request still needs an approval in the provider
console, a release approved here (dcctl executor releases allow), and a runner started
here (dcctl executor run). An instance that is destroyed and created again under the
same name is another instance and needs its own approval.

```
dcctl executor manage <instance> [flags]
```

### Options

```
      --dry-run[=true|false]   print the approval that would be recorded, without recording it
  -h, --help[=true|false]      help for manage
      --plan string            digest of the adoption plan to approve (sha256:...), as the provider console shows it
```

### Options inherited from parent commands

```
      --kube-context string   kube-context to target (default: current context)
```

### SEE ALSO

* [dcctl executor](#dcctl-executor)	 - Manage the in-cluster executor (Preview)

## dcctl executor releases {#dcctl-executor-releases}

Manage the releases the executor may deploy (Preview)

### Synopsis

Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.

### Options

```
  -h, --help[=true|false]   help for releases
```

### Options inherited from parent commands

```
      --kube-context string   kube-context to target (default: current context)
```

### SEE ALSO

* [dcctl executor](#dcctl-executor)	 - Manage the in-cluster executor (Preview)
* [dcctl executor releases allow](#dcctl-executor-releases-allow)	 - Aprueba la versión de este dcctl para Upgrade y AreaChange (vista previa)

## dcctl executor releases allow {#dcctl-executor-releases-allow}

Aprueba la versión de este dcctl para Upgrade y AreaChange (vista previa)

### Synopsis

Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.

Aprueba la versión con la que se compiló este `dcctl` e identifica su chart y cada imagen mediante el resumen criptográfico publicado con la versión. El ejecutor exige una versión aprobada para `Upgrade` y `AreaChange`. En esta vista previa, no puede ejecutar `Bootstrap` aunque apruebes la versión. Para aprobar otra versión, ejecuta el `dcctl` de esa versión. Las aprobaciones son permanentes dentro de la inscripción. Para empezar de nuevo, da de baja el ejecutor y vuelve a inscribirlo.

```
dcctl executor releases allow [flags]
```

### Options

```
      --dry-run[=true|false]   check the enrollment and print the approval that would be written, without writing it
  -h, --help[=true|false]      help for allow
```

### Options inherited from parent commands

```
      --kube-context string   kube-context to target (default: current context)
```

### SEE ALSO

* [dcctl executor releases](#dcctl-executor-releases)	 - Manage the releases the executor may deploy (Preview)

## dcctl executor run {#dcctl-executor-run}

Ejecutar en esta máquina las solicitudes que acepta el ejecutor (Preview)

### Synopsis

Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.

Runs until you stop it. While it runs, the executor accepts requests for the instances
you approved (dcctl executor manage), and this command performs them one at a time,
exactly as 'dcctl upgrade', 'dcctl enable-area' or 'dcctl disable-area' would: the same checks, the same cluster lock, the same
output here. It rehearses each request first, so one that would be refused changes
nothing. The provider sees each step and the result.

Run it on the machine that upgrades these instances today, because it needs their
infrastructure state and their root-key escrow. Neither leaves this machine. It
deploys only the release of this dcctl, so before an upgrade to a new release run
'dcctl install', 'dcctl executor enroll' and 'dcctl executor releases allow' from that
release's dcctl, and then start the runner from it.

A cluster has one runner. Stopping it with Ctrl+C stops the run in progress the way
stopping 'dcctl upgrade' does, and reports that. If it is killed, the next runner
reports how the run ended from what the instance records.

```
dcctl executor run <provider> [flags]
```

### Examples

```
  dcctl executor run local --kube-context prod
```

### Options

```
      --escrow-dir string   directory containing the instances' root-key escrow artifacts (default: the dcctl escrow directory)
  -h, --help[=true|false]   help for run
      --once[=true|false]   perform what is waiting and exit, instead of waiting for more
```

### Options inherited from parent commands

```
      --kube-context string   kube-context to target (default: current context)
```

### SEE ALSO

* [dcctl executor](#dcctl-executor)	 - Manage the in-cluster executor (Preview)

## dcctl executor status {#dcctl-executor-status}

Show enrollment, capability and pending operations

### Synopsis

Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.

```
dcctl executor status [flags]
```

### Options

```
  -h, --help[=true|false]   help for status
```

### Options inherited from parent commands

```
      --kube-context string   kube-context to target (default: current context)
```

### SEE ALSO

* [dcctl executor](#dcctl-executor)	 - Manage the in-cluster executor (Preview)

## dcctl executor unenroll {#dcctl-executor-unenroll}

Remove the executor, leaving instances and resource definitions

### Synopsis

Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.

Stop dispatch and revoke requester access first. --force can refuse only unstarted
protocol 1 or 2 requests. Wait for active work to finish. For newer protocols use
the matching dcctl, even if the operation appears terminal.

If the executor is permanently gone, a cluster administrator can recover.
Disable restarts. Verify that the old holder, provider processes, hooks and
database work have stopped. Fence the node if necessary. Lease expiry alone
cannot prove this.

Save kubectl get instanceoperation NAME -o yaml and verify the UID, instance and
checkpoint. Reconcile Helm history, workloads, credentials and infrastructure
state with the matching release. Complete any handback of the latest verified
state. Never clear custody by hand.

Settle the request with that release. Only for an orphan verified safe to retire,
archive the evidence and delete the operation through the Kubernetes API with
the saved UID and resourceVersion as preconditions. Stop if either changed.
For a stranded lock, run dcctl instances reclaim and confirm the stopped holder.
Then retry.

```
dcctl executor unenroll [flags]
```

### Options

```
      --force[=true|false]   mark unstarted protocol 1 or 2 requests Refused/Unenrolled even without enrollment, then remove any enrolled executor
  -h, --help[=true|false]    help for unenroll
```

### Options inherited from parent commands

```
      --kube-context string   kube-context to target (default: current context)
```

### SEE ALSO

* [dcctl executor](#dcctl-executor)	 - Manage the in-cluster executor (Preview)

## dcctl executor unmanage {#dcctl-executor-unmanage}

Retirar la aprobación concedida con `executor manage` (Preview)

### Synopsis

Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.

Withdraws the approval for this instance. Later requests are refused, and so is an
accepted one that no runner has taken yet. A run already in progress finishes. To let
the provider back in, approve again; that is a new approval.

```
dcctl executor unmanage <instance> [flags]
```

### Options

```
      --dry-run[=true|false]   print what would be withdrawn, without withdrawing it
  -h, --help[=true|false]      help for unmanage
```

### Options inherited from parent commands

```
      --kube-context string   kube-context to target (default: current context)
```

### SEE ALSO

* [dcctl executor](#dcctl-executor)	 - Manage the in-cluster executor (Preview)

## dcctl fleet-manager {#dcctl-fleet-manager}

Manage the fleet observer and prepare provider identities

### Synopsis

The observer workload is observation-only. It watches the FleetManager
record on the management cluster. It holds no provider credentials and writes nothing.
The provider commands can write to provider databases and Secrets. Neither the
observer nor those commands change a managed DeviceChain instance.

### Options

```
  -h, --help[=true|false]     help for fleet-manager
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl fleet-manager install](#dcctl-fleet-manager-install)	 - Install or upgrade the fleet observer
* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants
* [dcctl fleet-manager uninstall](#dcctl-fleet-manager-uninstall)	 - Remove the fleet manager, keeping its CustomResourceDefinition and namespace

## dcctl fleet-manager install {#dcctl-fleet-manager-install}

Install or upgrade the fleet observer

### Synopsis

The observer workload is observation-only. It watches the FleetManager
record on the management cluster. It holds no provider credentials and writes nothing.
The provider commands can write to provider databases and Secrets. Neither the
observer nor those commands change a managed DeviceChain instance.

Installs the devicechain-fleet chart carried in this dcctl as the Helm release devicechain-fleet:
the FleetManager CustomResourceDefinition, the cluster's FleetManager record, and one replica of
this release's operator image in its fleet-manager mode, pinned by the digest the release
published. Re-running it upgrades the same observer. It refuses another namespace,
an unrecognized chart, an operation in progress or a downgrade.

dcctl treats an identical observer installed directly with Helm as its own.
Run one command at a time. Pause automation until Helm finishes.
An open provider request or provider revision blocks observer changes.
For a Helm-managed provider, keep using helm upgrade with your provider values file.
See https://docs.devicechain.io/deployment/fleet-manager#rerun

```
dcctl fleet-manager install [flags]
```

### Options

```
      --dry-run[=true|false]   check the cluster and render the release without changing anything
  -h, --help[=true|false]      help for install
      --image-digest string    sha256 digest pinning --image-tag
      --image-tag string       operator image tag to install instead of this dcctl's release (for a development build)
      --registry string        registry to pull the operator image from, for a mirror (default: the published registry)
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager](#dcctl-fleet-manager)	 - Manage the fleet observer and prepare provider identities

## dcctl fleet-manager provider {#dcctl-fleet-manager-provider}

Preview. Manage provider identities and project grants

### Synopsis

Preview. The observer workload is observation-only. These commands write provider databases and Secrets, the provider identity realm and project grants. Bootstrap alone leaves browser sign-in off. Use provider install to enable browser sign-in and provider upgrade to update a dcctl-managed console. Managed instances are unchanged.

### Options

```
  -h, --help[=true|false]   help for provider
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager](#dcctl-fleet-manager)	 - Manage the fleet observer and prepare provider identities
* [dcctl fleet-manager provider bootstrap](#dcctl-fleet-manager-provider-bootstrap)	 - Preview. Seed the provider client and a disabled first account
* [dcctl fleet-manager provider create](#dcctl-fleet-manager-provider-create)	 - Preview. Create a provider account pending enrollment
* [dcctl fleet-manager provider disable](#dcctl-fleet-manager-provider-disable)	 - Preview. Disable a provider account and invalidate its sessions and grants
* [dcctl fleet-manager provider enroll](#dcctl-fleet-manager-provider-enroll)	 - Preview. Enroll a provider account with a new password and TOTP
* [dcctl fleet-manager provider finalize](#dcctl-fleet-manager-provider-finalize)	 - Preview. Grant the first enrolled administrator project access once
* [dcctl fleet-manager provider grant](#dcctl-fleet-manager-provider-grant)	 - Preview. Grant one project permission to an exact identity
* [dcctl fleet-manager provider install](#dcctl-fleet-manager-provider-install)	 - Preview. Install and verify the provider console
* [dcctl fleet-manager provider plan](#dcctl-fleet-manager-provider-plan)	 - Preview. Validate the public plan and show its target and realm digests
* [dcctl fleet-manager provider recover](#dcctl-fleet-manager-provider-recover)	 - Preview. Require fresh password and MFA enrollment after loss of access
* [dcctl fleet-manager provider regrant](#dcctl-fleet-manager-provider-regrant)	 - Preview. Approve one reviewed external permission held in quarantine after restore
* [dcctl fleet-manager provider reset](#dcctl-fleet-manager-provider-reset)	 - Preview. Reset credentials and require fresh enrollment
* [dcctl fleet-manager provider resolve](#dcctl-fleet-manager-provider-resolve)	 - Preview. Show a provider account's current incarnation
* [dcctl fleet-manager provider restore](#dcctl-fleet-manager-provider-restore)	 - Vista previa. Verificar copias emparejadas del proveedor y restaurar sin conexión
* [dcctl fleet-manager provider resume](#dcctl-fleet-manager-provider-resume)	 - Preview. Continue an interrupted provider bootstrap
* [dcctl fleet-manager provider revoke](#dcctl-fleet-manager-provider-revoke)	 - Preview. Revoke one project permission from an exact identity
* [dcctl fleet-manager provider revoke-all](#dcctl-fleet-manager-provider-revoke-all)	 - Preview. Invalidate all sessions and grants for a provider account
* [dcctl fleet-manager provider revoke-session](#dcctl-fleet-manager-provider-revoke-session)	 - Preview. Revoke one session after rollout completes. Use revoke-all during upgrades
* [dcctl fleet-manager provider rotate](#dcctl-fleet-manager-provider-rotate)	 - Vista previa. Rota una credencial del proveedor con el acceso suspendido
* [dcctl fleet-manager provider uninstall](#dcctl-fleet-manager-provider-uninstall)	 - Vista previa. Volver a dejar solo el observador en la versión de la consola del proveedor
* [dcctl fleet-manager provider upgrade](#dcctl-fleet-manager-provider-upgrade)	 - Vista previa. Actualizar una consola de proveedor administrada con dcctl

## dcctl fleet-manager provider bootstrap {#dcctl-fleet-manager-provider-bootstrap}

Preview. Seed the provider client and a disabled first account

```
dcctl fleet-manager provider bootstrap [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for bootstrap
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --temporary-file string    Vista previa. Archivo con la contraseña de registro de un solo uso
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider create {#dcctl-fleet-manager-provider-create}

Preview. Create a provider account pending enrollment

```
dcctl fleet-manager provider create [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for create
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
      --temporary-file string    Vista previa. Archivo con la contraseña de registro de un solo uso
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider disable {#dcctl-fleet-manager-provider-disable}

Preview. Disable a provider account and invalidate its sessions and grants

```
dcctl fleet-manager provider disable [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for disable
      --incarnation string       Vista previa. Encarnación integrada exacta obtenida con resolve
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider enroll {#dcctl-fleet-manager-provider-enroll}

Preview. Enroll a provider account with a new password and TOTP

### Synopsis

Vista previa. El registro usa una conexión privada mediante reenvío de puertos a un pod de identidad del proveedor que esté listo para recibir tráfico.
Usa el plan público y la CA del cliente para el emisor. Necesitas permisos para leer
el UID del clúster, listar pods y reenviar puertos. No necesitas el Secret del operador.

Usa un terminal privado sin grabación. Las contraseñas y los códigos se introducen sin eco.
La clave TOTP y los códigos de recuperación aparecen una sola vez en el terminal, salvo que
elijas archivos nuevos en un directorio privado. Windows solo admite el modo de terminal.

La contraseña temporal dura 15 minutos. Si reinicias antes de confirmar, se sustituye
la clave pendiente. Usa rutas de salida nuevas. Si se interrumpe la confirmación, conserva
el autenticador e intenta iniciar sesión con la contraseña nueva y un código reciente
cuando sea posible. Pide al operador que compare la encarnación obtenida con provider resolve
antes y después del registro o que ejecute provider recover. Los permisos se conceden por separado.

```
dcctl fleet-manager provider enroll [flags]
```

### Options

```
      --builtin-ca string       Vista previa. Paquete de CA del cliente para el emisor (PEM)
  -h, --help[=true|false]       help for enroll
      --plan string             Vista previa. Ruta al plan JSON público del proveedor
      --recovery-file string    Vista previa. Archivo privado nuevo para los códigos de recuperación (0600)
      --seed-file string        Vista previa. Archivo privado nuevo para la clave TOTP (0600)
      --subject string          Vista previa. Correo exacto del proveedor
      --temporary-file string   Vista previa. Archivo privado con la contraseña temporal (0400 o 0600)
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider finalize {#dcctl-fleet-manager-provider-finalize}

Preview. Grant the first enrolled administrator project access once

```
dcctl fleet-manager provider finalize [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for finalize
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider grant {#dcctl-fleet-manager-provider-grant}

Preview. Grant one project permission to an exact identity

```
dcctl fleet-manager provider grant [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for grant
      --incarnation string       Vista previa. Encarnación integrada exacta obtenida con resolve
      --issuer string            Vista previa. Emisor configurado exacto
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --permission string        Vista previa. inventory:read, usage:read, adoption:plan, adoption:accept, management:authorize, operations:request u operations:approve
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider install {#dcctl-fleet-manager-provider-install}

Preview. Install and verify the provider console

### Synopsis

Preview. Check the public provider plan, stamped release and management cluster.
With --dry-run, render each Helm phase and report outstanding prerequisites
without writing to the cluster or disk. A credential helper named in your
kubeconfig runs as usual and can write its own cache or messages.
Otherwise prepare the databases and trust Secrets, verify adoption isolation
and start the private workloads. Complete provider enroll and provider finalize
separately. Repeat install with the same request and escrow to verify every
endpoint, publish the issuer and console routes and confirm Gateway HTTPS.
The installer records ownership and progress in the observer namespace.
Retry with the original request. A live retry withdraws acknowledged routes
from interrupted publication before checking installation prerequisites.

Después de provider uninstall, usa un ID nuevo y los archivos originales de custodia y confianza.
Después de la restauración sin conexión, reutiliza el ID de restore. Omite --temporary-file en ambos casos.
La instalación verifica el estado conservado en privado y exige iniciar sesión de nuevo.

Exit status: 0 when the dry run succeeds or the console is published and verified,
20 when the private workloads are ready and the first operator has to enroll and
be finalized, 1 for every other result. With status 20 the only line on standard
output is "provider-install-outcome: awaiting-enrollment".

For a Helm-managed provider, keep using helm upgrade with your provider values file.
See https://docs.devicechain.io/deployment/fleet-manager#rerun

```
dcctl fleet-manager provider install [flags]
```

### Options

```
      --builtin-ca string                    Vista previa. Ruta al paquete de CA del emisor integrado
      --console-ca string                    Vista previa. Ruta al paquete de CA independiente de la consola
      --dry-run[=true|false]                 Vista previa. Comprueba los requisitos previos y genera cada fase sin cambiar nada
      --escrow string                        Vista previa. Archivo de custodia de la clave raíz de Fleet
      --external-ca string                   Vista previa. Ruta al paquete de CA del emisor externo
      --external-pins string                 Vista previa. Ruta a los valores fijados (pins) del punto de conexión OIDC externo y de la URL de retorno
  -h, --help[=true|false]                    help for install
      --passphrase-file string               Vista previa. Archivo con la frase de contraseña de custodia
      --plan string                          Vista previa. Ruta al plan JSON público del proveedor
      --replace-pending-trust[=true|false]   Vista previa. Corrige la confianza de la consola para esta solicitud, solo mientras ambas bases de datos están vacías y pendientes
      --request string                       Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --temporary-file string                Vista previa. Archivo con la contraseña de registro de un solo uso
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider plan {#dcctl-fleet-manager-provider-plan}

Preview. Validate the public plan and show its target and realm digests

```
dcctl fleet-manager provider plan [flags]
```

### Options

```
  -h, --help[=true|false]   help for plan
      --plan string         Vista previa. Ruta al plan JSON público del proveedor
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider recover {#dcctl-fleet-manager-provider-recover}

Preview. Require fresh password and MFA enrollment after loss of access

```
dcctl fleet-manager provider recover [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for recover
      --incarnation string       Vista previa. Encarnación integrada exacta obtenida con resolve
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
      --temporary-file string    Vista previa. Archivo con la contraseña de registro de un solo uso
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider regrant {#dcctl-fleet-manager-provider-regrant}

Preview. Approve one reviewed external permission held in quarantine after restore

```
dcctl fleet-manager provider regrant [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for regrant
      --issuer string            Vista previa. Emisor configurado exacto
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --permission string        Vista previa. inventory:read, usage:read, adoption:plan, adoption:accept, management:authorize, operations:request u operations:approve
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider reset {#dcctl-fleet-manager-provider-reset}

Preview. Reset credentials and require fresh enrollment

```
dcctl fleet-manager provider reset [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for reset
      --incarnation string       Vista previa. Encarnación integrada exacta obtenida con resolve
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
      --temporary-file string    Vista previa. Archivo con la contraseña de registro de un solo uso
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider resolve {#dcctl-fleet-manager-provider-resolve}

Preview. Show a provider account's current incarnation

```
dcctl fleet-manager provider resolve [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for resolve
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider restore {#dcctl-fleet-manager-provider-restore}

Vista previa. Verificar copias emparejadas del proveedor y restaurar sin conexión

### Synopsis

Antes de ejecutar el comando, restaura ambas bases de datos desde el mismo punto marcado.
Usa un clúster nuevo, el plan autorizado y el archivo de custodia original. Mantén el mismo ID para los reintentos
y para provider install. Revisa las revocaciones y los permisos en cuarentena antes de publicar.
Consulta https://docs.devicechain.io/deployment/fleet-provider-databases#backup-and-restore

```
dcctl fleet-manager provider restore [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for restore
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider resume {#dcctl-fleet-manager-provider-resume}

Preview. Continue an interrupted provider bootstrap

```
dcctl fleet-manager provider resume [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for resume
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --temporary-file string    Vista previa. Archivo con la contraseña de registro de un solo uso
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider revoke {#dcctl-fleet-manager-provider-revoke}

Preview. Revoke one project permission from an exact identity

```
dcctl fleet-manager provider revoke [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for revoke
      --incarnation string       Vista previa. Encarnación integrada exacta obtenida con resolve
      --issuer string            Vista previa. Emisor configurado exacto
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --permission string        Vista previa. inventory:read, usage:read, adoption:plan, adoption:accept, management:authorize, operations:request u operations:approve
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider revoke-all {#dcctl-fleet-manager-provider-revoke-all}

Preview. Invalidate all sessions and grants for a provider account

```
dcctl fleet-manager provider revoke-all [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for revoke-all
      --incarnation string       Vista previa. Encarnación integrada exacta obtenida con resolve
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider revoke-session {#dcctl-fleet-manager-provider-revoke-session}

Preview. Revoke one session after rollout completes. Use revoke-all during upgrades

```
dcctl fleet-manager provider revoke-session [flags]
```

### Options

```
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
  -h, --help[=true|false]        help for revoke-session
      --incarnation string       Vista previa. Encarnación integrada exacta obtenida con resolve
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
      --session-file string      Vista previa. Archivo que contiene el ID de sesión
      --subject string           Vista previa. Identidad principal o sujeto externo exacto
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider rotate {#dcctl-fleet-manager-provider-rotate}

Vista previa. Rota una credencial del proveedor con el acceso suspendido

### Synopsis

Usa la versión instalada de dcctl y el plan y el depósito de claves originales.
Elige trust, identity-db, fleet-db, adoption o signing con --credential.
Proporciona todos los archivos actuales de CA y de valores fijados (*pins*), incluidos
los del punto de conexión OIDC externo y la URL de retorno. Sustituye solo el material
que vas a rotar.
Para una contraseña de ejecución o el JSON de adopción usa --candidate-file o
--candidate-secret. signing genera una clave sellada sin conexión.
Se cierran ambas rutas y se detienen ambas cargas de trabajo. Con --compromised se
sustituye la configuración de confianza de firma, se cierran todas las sesiones y
se invalidan los permisos integrados. Revísalos antes de restituirlos. Para
reintentar, usa la misma solicitud y los mismos datos de entrada. Si Kubernetes creó una ruta o
un Secret preparado y dcctl no recibió la respuesta, puede ser necesaria una
limpieza manual antes de reintentar. Si es una ruta, bloquea el tráfico
externamente. Verifica el UID y la propiedad del objeto en la auditoría de la
API antes de eliminarlo.
Mientras ninguna credencial haya cambiado, --abort con la misma solicitud, plan
y depósito, todos los archivos actuales de CA y de valores fijados (*pins*) y sin candidato
elimina los Secrets preparados cuya creación se confirmó y reabre el acceso
con las credenciales actuales.
La solicitud queda usada. Una rotación comprometida no se puede abortar.
Si hay dudas sobre el origen de un Secret que se retirará en una rotación
nueva, consulta la auditoría de la API y abre la solicitud con
--confirm-origin NOMBRE=dcctl o NOMBRE=foreign. Ambas opciones conservan el
Secret anterior. Omite --confirm-origin al reanudar o usar --abort.

```
dcctl fleet-manager provider rotate [flags]
```

### Options

```
      --abort[=true|false]              Vista previa. Deshace una rotación sin terminar que no ha cambiado ninguna credencial
      --builtin-ca string               Vista previa. Ruta al paquete de CA del emisor integrado
      --candidate-file string           Vista previa. Archivo privado con la nueva contraseña o el JSON de adopción
      --candidate-secret string         Vista previa. Secret inmutable con exactamente tres claves: plan (resumen criptográfico del plan), request (ID de la solicitud) y candidate (nueva contraseña o JSON de adopción)
      --compromised[=true|false]        Vista previa. Sustituye la clave de firma e invalida todas las sesiones y los permisos de cuentas integradas
      --confirm-origin stringToString   Vista previa. NOMBRE=dcctl o NOMBRE=foreign: el creador, según el registro de auditoría, de un Secret que esta rotación nueva retira y cuya creación dcctl no puede demostrar (default [])
      --console-ca string               Vista previa. Ruta al paquete de CA independiente de la consola
      --credential string               Vista previa. Credencial que se va a rotar (trust, identity-db, fleet-db, adoption, signing)
      --escrow string                   Vista previa. Archivo de custodia de la clave raíz de Fleet
      --external-ca string              Vista previa. Ruta al paquete de CA del emisor externo
      --external-pins string            Vista previa. Ruta a los valores fijados (pins) del punto de conexión OIDC externo y de la URL de retorno
  -h, --help[=true|false]               help for rotate
      --passphrase-file string          Vista previa. Archivo con la frase de contraseña de custodia
      --plan string                     Vista previa. Ruta al plan JSON público del proveedor
      --request string                  Vista previa. ID único de la operación; solo se reutiliza para reintentar
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider uninstall {#dcctl-fleet-manager-provider-uninstall}

Vista previa. Volver a dejar solo el observador en la versión de la consola del proveedor

### Synopsis

Usa un ID de solicitud nuevo y el plan, el archivo de custodia y los archivos de confianza originales.
Retira ambas rutas, elimina las cargas propias del proveedor y comprueba su ausencia.
Conserva las dos bases de datos, el volumen del broker, el archivo de custodia, los Secrets generados y los comprobantes.
Tras una interrupción, repite la misma solicitud. La retirada completa es manual.

```
dcctl fleet-manager provider uninstall [flags]
```

### Options

```
      --builtin-ca string        Vista previa. Ruta al paquete de CA del emisor integrado
      --console-ca string        Vista previa. Ruta al paquete de CA independiente de la consola
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
      --external-ca string       Vista previa. Ruta al paquete de CA del emisor externo
      --external-pins string     Vista previa. Ruta a los valores fijados (pins) del punto de conexión OIDC externo y de la URL de retorno
  -h, --help[=true|false]        help for uninstall
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager provider upgrade {#dcctl-fleet-manager-provider-upgrade}

Vista previa. Actualizar una consola de proveedor administrada con dcctl

### Synopsis

Usa el dcctl de la versión de destino y el plan, el archivo de custodia y los archivos de confianza originales.
Elige un identificador de solicitud nuevo. Tras una interrupción, repite el comando con el mismo identificador y los mismos datos.
Solo se admite la misma versión o una actualización validada entre las dos versiones. El inicio de sesión se suspende
mientras dcctl cierra ambas rutas, migra primero identidad y después Fleet con sus respectivos propietarios,
comprueba los permisos y verifica cada punto de acceso privado. El observador sigue activo.
Las instancias administradas no cambian. El código 0 indica que la operación terminó tras verificar HTTPS en el Gateway.
Si recibes el código 1, comprueba el registro de la operación y las rutas.
Para instalaciones de v1.18 con Helm, sigue usando helm upgrade con el archivo de valores del proveedor.

```
dcctl fleet-manager provider upgrade [flags]
```

### Options

```
      --builtin-ca string        Vista previa. Ruta al paquete de CA del emisor integrado
      --console-ca string        Vista previa. Ruta al paquete de CA independiente de la consola
      --escrow string            Vista previa. Archivo de custodia de la clave raíz de Fleet
      --external-ca string       Vista previa. Ruta al paquete de CA del emisor externo
      --external-pins string     Vista previa. Ruta a los valores fijados (pins) del punto de conexión OIDC externo y de la URL de retorno
  -h, --help[=true|false]        help for upgrade
      --passphrase-file string   Vista previa. Archivo con la frase de contraseña de custodia
      --plan string              Vista previa. Ruta al plan JSON público del proveedor
      --request string           Vista previa. ID único de la operación; solo se reutiliza para reintentar
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager provider](#dcctl-fleet-manager-provider)	 - Preview. Manage provider identities and project grants

## dcctl fleet-manager uninstall {#dcctl-fleet-manager-uninstall}

Remove the fleet manager, keeping its CustomResourceDefinition and namespace

### Synopsis

The observer workload is observation-only. It watches the FleetManager
record on the management cluster. It holds no provider credentials and writes nothing.
The provider commands can write to provider databases and Secrets. Neither the
observer nor those commands change a managed DeviceChain instance.

Uninstalls the Helm release devicechain-fleet: the FleetManager record, the Deployment, its
ServiceAccount and permissions. The CustomResourceDefinition and the namespace are kept. A
namespace with no release is a no-op. Requires --yes.

dcctl treats an identical observer installed directly with Helm as its own.
Run one command at a time. Pause automation until Helm finishes.
An open provider request or provider revision blocks observer changes.
For a Helm-managed provider, keep using helm upgrade with your provider values file.
See https://docs.devicechain.io/deployment/fleet-manager#rerun

```
dcctl fleet-manager uninstall [flags]
```

### Options

```
  -h, --help[=true|false]   help for uninstall
      --yes[=true|false]    confirm the uninstall
```

### Options inherited from parent commands

```
      --kube-context string   kube-context of the management cluster (required)
      --namespace string      namespace of the fleet manager's release and workload (default "dc-fleet")
```

### SEE ALSO

* [dcctl fleet-manager](#dcctl-fleet-manager)	 - Manage the fleet observer and prepare provider identities

## dcctl ha {#dcctl-ha}

Inspect an instance's high-availability posture

### Options

```
  -h, --help[=true|false]   help for ha
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl ha leaders](#dcctl-ha-leaders)	 - Report where the broker's per-event stream leaders sit, and whether they could be separated further
* [dcctl ha verify](#dcctl-ha-verify)	 - Assert an instance's broker actually holds the replication it declares
* [dcctl ha verify-db](#dcctl-ha-verify-db)	 - Assert a database store actually holds the replication it declares

## dcctl ha leaders {#dcctl-ha-leaders}

Report where the broker's per-event stream leaders sit, and whether they could be separated further

### Synopsis

Report, from live broker state, which broker server leads each stream every device event passes
through (the capture stream, the inbound stream, the resolved stream and the broker's MQTT message
store), which server leads each consumer of the resolved stream, and how many streams and consumers
each server leads.

Each of those streams costs its leader a replicated write per event. When one server leads several
of them it becomes the broker's bottleneck long before the others are busy, and nothing in the
deployment shows it.

The verdict is a dry run of `dcctl broker rebalance`, under the same rules, and moves nothing:

```
  PASS       no leader move the rebalance may make would separate them further
  FAIL       it would move the resolved stream or one of its consumers to a server leading fewer
             of these streams; the moves are listed. `dcctl broker rebalance` makes them
  UNSETTLED  one of the instance's per-event streams or a leader is missing, or a replica is
             offline or behind where the rebalance would wait on it, so it cannot be judged now
```

The capture stream, the inbound stream and the MQTT message store are never moved: a leader change
on them can lose messages already acknowledged to a device. When two of them share a server, the
report says so; it is not a failure.

Exit status is the result: 0 on PASS, 1 otherwise. A failure to read the broker is an error, never a
verdict. --json prints the report as JSON. --expect-fail inverts the status for the negative
control, and succeeds only on FAIL (never on UNSETTLED).

```
  dcctl ha leaders --instance default
```

```
dcctl ha leaders [flags]
```

### Examples

```
  # exits 0 on PASS; 1 on FAIL or UNSETTLED
  dcctl ha leaders --instance default
  # the report as JSON on stdout, for a script; the exit status is unchanged
  dcctl ha leaders --instance default --json
  # the negative control: exits 0 only on FAIL, never on UNSETTLED
  dcctl ha leaders --instance default --expect-fail
```

### Options

```
      --expect-fail[=true|false]   invert the exit status: succeed only if the check FAILS (the negative control)
  -h, --help[=true|false]          help for leaders
      --instance string            instance id; its services and broker run in namespace dci-<instance> (default "default")
      --json[=true|false]          print the report as JSON
      --kube-context string        kubeconfig context (default: current context)
      --nats-url string            dial this NATS URL instead of opening a port-forward
      --settle duration            keep re-reading for this long while the broker is UNSETTLED (an election under way, a replica behind). A FAIL is reported at once. 0 disables it (default 30s)
      --timeout duration           bound the whole check (default 2m0s)
```

### SEE ALSO

* [dcctl ha](#dcctl-ha)	 - Inspect an instance's high-availability posture

## dcctl ha verify {#dcctl-ha-verify}

Assert an instance's broker actually holds the replication it declares

### Synopsis

Assert, from live broker state, that an instance's JetStream streams, KV
buckets, durable consumers and NATS pods are replicated the way the instance
declares.

This reads the broker, not the deployment. The failure it exists to catch is an
instance that looks highly available from every rendered artifact -- a three-node
NATS cluster, three healthy pods, the HA toggle on -- while every stream and
bucket on it is single-replica: three times the compute, zero node failures
survived. Nothing about that state is visible from Helm values, OpenTofu state,
or pod health, because all three describe what was asked for.

The declared replica factor comes from the instance-config Secret the pods mount,
so the comparison is between what this instance claims and what its broker holds.

Exit status is the result: 0 when every assertion holds, 1 when any does not.

```
  dcctl ha verify --instance default
```

Use --json to print the report as JSON (the only thing written to stdout). Use
--expect-fail to invert that, for the negative control. A check suite that
cannot fail asserts nothing, so the drill runs the SAME command against a
single-node instance and requires it to report failures:

```
  dcctl ha verify --instance default --replicas 3 --expect-fail
```

```
dcctl ha verify [flags]
```

### Examples

```
  # exits 0 when every assertion holds, 1 when any does not
  dcctl ha verify --instance default
  # the negative control: exits 0 only when the check fails, so a suite that cannot fail is caught
  dcctl ha verify --instance default --replicas 3 --expect-fail
  dcctl ha verify --instance default --kube-context prod --json
```

### Options

```
      --expect-fail[=true|false]   invert the exit status: succeed only if the check FAILS (the negative control)
  -h, --help[=true|false]          help for verify
      --instance string            instance id; its services and broker run in namespace dci-<instance> (default "default")
      --json[=true|false]          print the report as JSON
      --kube-context string        kubeconfig context (default: current context)
      --nats-url string            dial this NATS URL instead of opening a port-forward
      --probe-mqtt[=true|false]    open one MQTT connection first so the broker's $MQTT_* streams exist and their replica factor can be observed. MUTATES the broker (it creates those streams if no client has ever connected), so it is off by default
      --replicas int               override the declared replica factor (default: read from the instance's deployed configuration)
      --settle duration            keep re-checking for this long while assertions fail, for the interval in which a RAFT peer set is reconfiguring or a consumer group is remapping. Never turns a failure into a pass: on expiry the last assertion report is returned in full (if the last attempt could not collect state at all, that collection error is returned instead). 0 disables it (default 1m30s)
      --timeout duration           bound the whole check (default 5m0s)
```

### SEE ALSO

* [dcctl ha](#dcctl-ha)	 - Inspect an instance's high-availability posture

## dcctl ha verify-db {#dcctl-ha-verify-db}

Assert a database store actually holds the replication it declares

### Synopsis

Assert, from live PostgreSQL and Kubernetes state, that a CloudNativePG
database store is replicated the way it is expected to be.

This is the database sibling of "ha verify", and it exists for the same reason:
every artifact that describes the store describes what was ASKED for. A Cluster
with three ready pods, a green apply and a healthy operator can still be
replicating asynchronously -- Helm accepts a misspelled field and the Kubernetes
API server prunes it silently, so a one-character slip in a chart template
removes synchronous replication without removing anything visible.

So the checks run against the running server:

```
  the instance count and pod placement  <- the Kubernetes API
  the alias Service and its endpoints   <- the Kubernetes API
  synchronous_standby_names             <- PostgreSQL
  connected + synchronous standbys      <- PostgreSQL
```

Exit status is the result: 0 when every assertion holds, 1 when any does not.

```
  dcctl ha verify-db --cluster dc-rdb --require-synchronous
```

Use --json to print the report as JSON (the only thing written to stdout). Use
--expect-fail for the negative control, stating the topology the store is
expected NOT to hold:

```
  dcctl ha verify-db --cluster dc-rdb --instances 3 --require-synchronous --expect-fail
```

```
dcctl ha verify-db [flags]
```

### Examples

```
  # exits 0 when every assertion holds, 1 when any does not
  dcctl ha verify-db --cluster dc-rdb --require-synchronous
  dcctl ha verify-db --cluster dc-rdb --instances 3 --require-synchronous --json
  # the negative control: exits 0 only when the store does NOT hold the stated topology
  dcctl ha verify-db --cluster dc-rdb --instances 3 --require-synchronous --expect-fail
```

### Options

```
      --alias-service string               the Service name clients use, whose selector must be the operator-maintained primary alias; empty skips that check (and says so in the report) (default "dc-postgresql")
      --cluster string                     the CloudNativePG Cluster object to check (default "dc-rdb")
      --durability string                  the dataDurability this store is expected to declare, checked only with --require-synchronous. Empty means "required". The event store runs "preferred" so a lost standby degrades it to asynchronous replication instead of applying backpressure to ingest, so checking it against "required" would report a correct configuration as broken
      --expect-fail[=true|false]           invert the exit status: succeed only if the check FAILS (the negative control)
  -h, --help[=true|false]                  help for verify-db
      --instances int                      expected instance count (default: read from the live Cluster spec). State it explicitly for the negative control. A single-instance spec expects just one instance, so the count alone cannot detect missing redundancy
      --json[=true|false]                  print the report as JSON
      --kube-context string                kubeconfig context (default: current context)
      --namespace string                   namespace holding the CloudNativePG Cluster: dc-system for the shared relational store (dc-rdb), dci-<instance> for that instance's event store (dc-tsdb) (default "dc-system")
      --require-synchronous[=true|false]   demand synchronous replication. Deliberately NOT derived from the Cluster spec: a pruned or misspelled field leaves a spec that asks for nothing, which a spec-derived check would happily confirm
      --settle duration                    keep re-checking for this long while assertions fail, for the interval in which a failover is completing or a standby rejoining. Never turns a failure into a pass: on expiry the last assertion report is returned in full (if the last attempt could not collect state at all, that collection error is returned instead). 0 disables it (default 1m30s)
      --timeout duration                   bound the whole check (default 5m0s)
      --timescale-jobs[=true|false]        also check TimescaleDB background jobs in databases that allow connections, excluding templates and postgres. Continuous aggregates, retention and compression are all background jobs. If the scheduler stops, the database stays up, replicates, fails over and passes every other check here while silently no longer aggregating
```

### SEE ALSO

* [dcctl ha](#dcctl-ha)	 - Inspect an instance's high-availability posture

## dcctl import {#dcctl-import}

Vista previa. Evalúa una exportación de la plataforma de origen

### Options

```
  -h, --help[=true|false]   help for import
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl import entities](#dcctl-import-entities)	 - Vista previa. Informa de las pérdidas de migración sin conexión

## dcctl import entities {#dcctl-import-entities}

Vista previa. Informa de las pérdidas de migración sin conexión

### Synopsis

Revisa sin conexión una copia local protegida de un solo inquilino. Evita cambios
durante la revisión. Se requiere --preview. Puedes trabajar sin iniciar sesión.
La carpeta y el historial de Git pueden contener credenciales. Protege ambos y
elimínalos tras la revisión.

Proporciona un manifiesto JSON por la entrada estándar con identificadores estables
del origen y del inquilino, las opciones activadas (attributes, relations, credentials,
calculatedFields), los recuentos previstos por clase en mayúsculas y la asignación de
identificadores de perfiles a tipos de dispositivo. Usa [] si no hay opciones y \{\}
si la asignación está vacía. Ejemplo para un activo:
```
  {"source":"demo","tenant":"one","options":[],"expected":{"ASSET":1},"mapping":{}}
```

El informe cuenta las copias de cada relación en ambos extremos. Los bloqueos y los
errores de entrada devuelven un código distinto de cero. La evaluación predeterminada se realiza sin conexión.

Con --check, indica --server host[:puerto], --tenant ID y --email. Suministra la
contraseña mediante DCCTL_IMPORT_PASSWORD. Necesitas device:read y device:write
para todo el inquilino. Usa un destino HTTPS de confianza. La simulación envía
nombres e identificadores propuestos. Revisa el manifiesto y las pérdidas y
repite con --approve RESUMEN y --journal ARCHIVO en un directorio privado fuera
de la exportación. Con --check y --journal puedes verificar una aprobación.
Para crear modelos, añade "metrics" al manifiesto revisado. Para cada ID de perfil
de origen, indica una lista vacía o entradas con key, dataType y, opcionalmente,
unit. Usa DOUBLE, INT, BOOLEAN o STRING. Revisa nombres, descripciones, claves y
unidades por si contienen información privada. Mantén el acceso exclusivo al
inquilino de pruebas durante la creación y la recuperación. Repite --check con
--journal y --create-model para crear y publicar una sola vez y simular todas las
filas pendientes. Conserva el diario para reanudar el proceso. Tras verificar el
modelo y las simulaciones, sustituye --create-model por --create-devices.
Mantén el acceso exclusivo al recuperar respuestas perdidas con el mismo diario.
Emite credenciales nuevas para cada dispositivo. Restaura las etiquetas y los
enlaces con las puertas de enlace por separado.
Tras verificar todos los dispositivos, sustituye --create-devices por
--set-attributes y conserva --check y el --journal aprobado. Revisa en privado
todos los atributos SERVER y SHARED antes de aprobarlos. Los dispositivos
pueden leer los valores SHARED. Mantén el acceso exclusivo hasta terminar la
recuperación. Solo se añaden claves ausentes. Un conflicto detiene el proceso.
Se omiten las entradas del sistema, las confidenciales y las mal formadas.

Para incluir clientes y activos, asigna en mapping cada ID de cliente a un
token de tipo de cliente y cada ID de perfil de activo a un token de tipo de
activo distinto. Revisa en privado los nombres y títulos. Tras verificar los
dispositivos, usa --create-entities con --check y el --journal aprobado.
Reserva tokens de tipo nuevos. Mantén el acceso exclusivo y conserva el diario
para la recuperación. Revisa por separado la propiedad, los contactos y el acceso.
Tras crear los registros, usa --create-relations con --check y el mismo
--journal bajo acceso exclusivo. En el manifiesto, plainRelations permite
asignar un tipo revisado a un token de tipo existente sin seguimiento.
Revisa las concesiones por ID. Para cambiar el acceso, sustituye --create-relations
por --assign-ownership RESUMEN con el resumen de propiedad independiente.
Restaura los usuarios y enlaces de puerta de enlace por separado.

```
dcctl import entities <folder> [flags]
```

### Options

```
      --approve string                  Approve the reviewed check digest
      --assign-ownership string         Aplica las concesiones con el resumen de propiedad independiente
      --check[=true|false]              Check the destination over HTTPS with dry runs
      --create-devices[=true|false]     Crea dispositivos con acceso exclusivo al inquilino
      --create-entities[=true|false]    Crea tipos, clientes y activos aprobados con acceso exclusivo al inquilino
      --create-model[=true|false]       Crea el modelo aprobado con acceso exclusivo al inquilino
      --create-relations[=true|false]   Restaura la jerarquía de activos y los enlaces sin seguimiento aprobados
      --email string                    Destination sign-in email
  -h, --help[=true|false]               help for entities
  -i, --instance string                 instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --journal string                  Private local approval file
      --json[=true|false]               Genera el informe de pérdidas en JSON
      --otp string                      one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --preview[=true|false]            Activa la evaluación (vista previa)
  -s, --server string                   Destination host and optional port
      --set-attributes[=true|false]     Añade atributos ausentes a dispositivos verificados
  -t, --tenant string                   Exact destination tenant ID
      --tls[=true|false]                Require HTTPS for the destination (default true)
```

### SEE ALSO

* [dcctl import](#dcctl-import)	 - Vista previa. Evalúa una exportación de la plataforma de origen

## dcctl install {#dcctl-install}

Prepare a cluster for DeviceChain instances

### Synopsis

Prepares a cluster once, so that any number of instances can be built on it with
"dcctl bootstrap".

For the local provider it creates a kind cluster (named by --cluster, default
"devicechain") if there is none, or uses the one that exists. --kube-context installs
into an existing cluster instead, which dcctl never creates or deletes.

It installs what every instance on the cluster shares: the DeviceChain operator and
its CRDs, the relational store and the backup object store in namespace dc-system,
and the CloudNativePG operator, cert-manager, ingress and the monitoring stack each
in a namespace of its own. It creates the base database identity each instance's own
login is made with, and records the install in the cluster. Every bootstrap follows
that record: an instance on an --ha cluster is HA, an instance on a --compact
cluster is compact.

The operator and its CRDs are the cluster's, not any instance's — there is one copy
shared by every instance, so the release a cluster is prepared at is chosen here with
--version, and moving it is this command's job rather than a side effect of building
or upgrading one instance.

An install by a dcctl older than the one that last installed the cluster is refused:
the operator and its definitions are shared by every instance, and there is no downgrade.
Use that release's dcctl or newer.

--database-node-selector places the relational store, and the event store of every
instance bootstrapped on the cluster, on the nodes it names; --database-toleration lets
them onto nodes tainted to keep other workloads off.

The ingress controller is Traefik, which serves Gateway API routes. ingress-nginx is
retired upstream and is never installed: a cluster that already runs it keeps it, serving, and
gains Traefik beside it; a cluster that does not gets Traefik alone. --remove-legacy-ingress
(DEPRECATED, kept so a finished cutover can remove it) removes only the ingress-nginx
that DeviceChain installed. Move each instance first with 'dcctl upgrade --drop-legacy-ingress'
(also DEPRECATED). Removal requires usable Gateway certificates where TLS is configured.
Ingress objects served by ingress-nginx block removal except for ACME challenge solvers
and cluster-managed Grafana.

Running it again converges. Changing its settings is refused while any instance runs on
the cluster, with two exceptions. You can raise the connection budget and change
--relational-store-max-wal-mib.

```
dcctl install <provider> [flags]
```

### Examples

```
  # a local kind cluster named "devicechain"
  dcctl install local
  # a small-footprint cluster, for a laptop
  dcctl install local --compact
  # an existing cluster (any cloud): dcctl never creates or deletes it
  dcctl install local --kube-context prod
  dcctl install local --kube-context prod --ha --dry-run
```

### Options

```
      --alert-config string                    use this Alertmanager configuration file as it is, for receivers beyond webhook and email (Slack, PagerDuty, OpsGenie, Teams...). It replaces what --alert-webhook and --alert-email would build, so route the Watchdog alert inside it; dcctl checks that it parses and that every route names a receiver it defines
      --alert-email strings                    send alerts to this address (repeatable). Needs --alert-smtp-host and --alert-smtp-from
      --alert-smtp-from string                 sender address for --alert-email
      --alert-smtp-host string                 SMTP server for --alert-email, as host:port (for example smtp.example.com:587)
      --alert-smtp-password-file string        read the SMTP password from this file, so it never appears in the process list or shell history
      --alert-smtp-user string                 SMTP user for --alert-email. Needs --alert-smtp-password-file
      --alert-watchdog-webhook string          send the always-firing Watchdog alert to this URL, every minute, so a dead-man's-switch service (Healthchecks, Dead Man's Snitch, Cronitor) tells you when the alerting pipeline itself goes silent. Without it a broken Alertmanager looks exactly like a healthy, quiet cluster
      --alert-webhook string                   send alerts to this webhook URL (Alertmanager's webhook format, which Slack-compatible relays, PagerDuty, Opsgenie and most incident tools accept). Every alert the platform raises is dropped without a receiver. The URL is a credential and is kept in a Secret, never in the infrastructure state. Naming any --alert-* flag restates ALL the routing
      --allow-legacy-db-removal[=true|false]   proceed even though this cluster still runs the pre-CloudNativePG relational StatefulSet (dc-postgresql). 🔴 This ASSERTS THAT YOU HAVE HANDLED THE DATA — applying with it set destroys that StatefulSet and brings up an empty database on the same hostname
      --aws-nlb string                         EKS: which ingress controllers' LoadBalancer Services get an AWS Network Load Balancer (service.beta.kubernetes.io/aws-load-balancer-type: nlb) instead of the Classic one a plain Service gets: traefik, nginx, all, or none (turns it off); the values nginx and all are DEPRECATED, kept for a cluster still running ingress-nginx, and removable in a later major. Only a Network Load Balancer passes the client's address through, which the per-source rate limits and the trusted-proxy rule depend on. Left off, each controller's Service keeps what it has. A value that CHANGES an existing Service replaces its load balancer and so changes the hostname clients resolve: repoint DNS afterwards (the install says so). traefik alone leaves ingress-nginx's Service as it is, for a cluster mid-cutover
      --backup-credentials-file string         send database backups to an object store you already own, described by this JSON file: {endpointUrl, bucketRdb, bucketTsdb, accessKeyId, secretAccessKey}. Without it the cluster provisions its own in-cluster store, which lives in the same failure domain as the databases it backs up. Keep the file readable only by you
      --backup-snapshot-class string           take each database's daily base backup as a CSI volume snapshot with this VolumeSnapshotClass instead of a full copy in the backup store. A full copy still goes to the store weekly, WAL archiving is unchanged, and restores still read the store. The class must exist, use deletionPolicy Delete, and belong to the driver that provisions the database volumes. Every instance on the cluster follows it
      --build[=true|false]                     developer path: ko-build the operator image from this source checkout and push it to a local registry, instead of pulling a published one. Builds ONLY the operator; the service images are an instance's and are built by dcctl bootstrap --build
      --clear-alert-routing[=true|false]       remove the alert routing: alerts go back to no receiver and the instance reports ALERTS NOT ROUTED
      --cluster string                         local provider: the kind cluster to create or use (default "devicechain")
      --compact[=true|false]                   small-footprint preset for the cluster and every instance on it: smaller volumes, lowered JetStream/KV ceilings and scheduling requests, no monitoring stack, and — unless --no-tls=false — no cert-manager and therefore no database backups. Instances on a compact cluster keep the default profile or a smaller one
      --database-node-selector strings         run the databases only on nodes with this label, as key=value (repeatable; every label must match). Applies to the relational store and to the event store of every instance bootstrapped on the cluster. Refused when too few schedulable nodes match
      --database-toleration strings            let the databases run on nodes with this taint, written as kubectl taint writes it: key=value:Effect, or key:Effect for any value (repeatable). Needs --database-node-selector
      --dev[=true|false]                       local-developer preset: --build --yes (builds the operator image from this source checkout); rejects contradictory flags
      --dry-run[=true|false]                   print what would happen without applying changes
      --expose-lan[=true|false]                local provider: create the kind cluster with its ports (80, 443 and the MQTT ports 1883-1885) published on every host interface instead of 127.0.0.1 only, so other machines on the network can reach the console and the broker. Off by default: a local install is reachable only from this machine. Applies only when the cluster is created
      --ha[=true|false]                        a replicated relational store (3 CloudNativePG instances, synchronous), and every instance bootstrapped on this cluster HA too: a 3-server NATS cluster with replicated streams and a replicated event store. Needs at least 3 schedulable nodes; database volumes are sized per instance
  -h, --help[=true|false]                      help for install
      --kube-context string                    install into this existing cluster instead of a local kind cluster (never created or deleted by dcctl)
      --max-connections int                    the relational store's connection budget (default 700 on a first install, and what the cluster has on a re-run). Each instance reserves (its relational services x 40) of it when bootstrapped; the default admits two default-profile instances
      --mqtt-gateway[=true|false]              open TCP 8883 on the ingress controller (Traefik) so an instance can serve MQTT over TLS to devices outside the cluster through its Gateway (dcctl bootstrap|upgrade --mqtt-exposure gateway). It publishes a NEW port on the controller's load balancer, so it is off unless asked for. The broker terminates TLS itself; the controller passes the connection through by SNI. Left off, the install keeps whatever the controller's Service has; --mqtt-gateway=false closes it
      --no-cnpg[=true|false]                   skip the CloudNativePG operator and the database backup plugin — for a cluster that ALREADY runs CNPG, since Helm cannot adopt objects another installer created
      --no-monitoring[=true|false]             skip the monitoring stack (Prometheus/Grafana); instances on the cluster render no ServiceMonitors or alerts
      --no-splash[=true|false]                 with the terminal UI: skip the DeviceChain logo shown before the install starts
      --no-tls[=true|false]                    with --compact: instances serve plain HTTP, so cert-manager is not installed and database backups (whose plugin needs it) are off. --compact --no-tls=false keeps both
  -o, --output string                          output format: text (the output dcctl has always printed) or json (the install's events, one JSON object per line on stdout and nothing else there, for automation; it never reads stdin, so a confirmation is given with --yes or the run is refused before it changes anything) (default "text")
      --registry string                        pull the operator image from this registry (default: the published registry, or the local one with --build)
      --relational-store-max-wal-mib int       relational store max_wal_size soft checkpoint target in MiB (0: stock default; positive: at least 64). Omitted keeps the recorded choice, or the root default on a first install. Recorded before apply; limited to a quarter of storage by the root
      --remove-legacy-ingress[=true|false]     remove only DeviceChain's own ingress-nginx. An install otherwise leaves it serving and installs Traefik beside it. Move each instance first with 'dcctl upgrade --drop-legacy-ingress'. Other Ingress objects it serves block removal except ACME solvers and cluster-managed Grafana. Required Gateway certificates must be usable. On a local cluster Traefik takes the node's ports 80 and 443 in the same apply (DEPRECATED: kept so a cutover off ingress-nginx can be finished; it may be removed in a later major)
      --restore-rdb-at string                  stop the relational store's recovery at this RFC3339 timestamp instead of replaying the whole archive. For the disaster where the data was destroyed correctly — a bad migration, a mistaken delete — so pick a moment strictly before the damage. Needs --restore-rdb-from
      --restore-rdb-from string                disaster recovery: recover the RELATIONAL store from this archive path (the serverName inside the backup bucket, e.g. dc-rdb) instead of initialising an empty database. 🔴 Only takes effect when the store is CREATED — recover by installing into a cluster whose relational store is not there, not by re-running against a live one
      --size string                            cluster size: base (the default) or compact, which is the same as --compact. The perf sizes are chosen per instance with dcctl bootstrap --size
      --skip-preflight[=true|false]            skip the local-system preflight checks
      --ui string                              how the install presents itself: plain (the text output dcctl has always printed), tui (a full-screen terminal UI, when stdin, stdout and stderr are all an interactive terminal; otherwise plain, unchanged), or auto (the terminal UI on an interactive terminal, and plain everywhere else, including with --yes or --dev). --dry-run is always plain (default "auto")
      --version string                         install the operator at this released tag (default: the release this dcctl was built for). This is the CLUSTER's version — the instances on it carry their own
  -y, --yes[=true|false]                       assume yes for prompts
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl instances {#dcctl-instances}

Inspect the DeviceChain instances on this machine

### Options

```
  -h, --help[=true|false]   help for instances
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl instances break-glass](#dcctl-instances-break-glass)	 - Recover an operator account without signing in, with cluster credentials
* [dcctl instances list](#dcctl-instances-list)	 - List the instances bootstrapped on this machine and the clusters they live in
* [dcctl instances reclaim](#dcctl-instances-reclaim)	 - Take the cluster lock from an operator whose run has stopped
* [dcctl instances release](#dcctl-instances-release)	 - Remove an instance declaration without destroying the instance
* [dcctl instances rewrite-storage](#dcctl-instances-rewrite-storage)	 - Reescribe todas las instancias con almacenamiento v1 y retira v1beta1 de las versiones almacenadas del CRD

## dcctl instances break-glass {#dcctl-instances-break-glass}

Recover an operator account without signing in, with cluster credentials

### Options

```
  -h, --help[=true|false]   help for break-glass
```

### SEE ALSO

* [dcctl instances](#dcctl-instances)	 - Inspect the DeviceChain instances on this machine
* [dcctl instances break-glass mfa-reset](#dcctl-instances-break-glass-mfa-reset)	 - Remove an operator's second factor and replace its password, from inside a pod

## dcctl instances break-glass mfa-reset {#dcctl-instances-break-glass-mfa-reset}

Remove an operator's second factor and replace its password, from inside a pod

### Synopsis

Removes the two-factor authentication from an identity that holds a system role, replaces
its password, and ends every session it has. For the operator who cannot sign in: an enrolled
superuser who lost the phone and the recovery codes has no one the admin API could reset them.

It does not talk to the admin API and needs no sign-in. It runs the service's own binary inside a
ready user-management pod of the instance (`dc-user-management break-glass mfa-reset`), so it needs the
cluster credentials to list pods and exec into that pod (pods/exec in the instance namespace).
For the seed superuser, it also needs permission to get the password Secret and patch it if present.
The reset is the store code the service itself runs. This command carries no SQL.

The password is ALWAYS replaced, because this route has no caller to vouch for: removing the factor
alone would hand the account to whoever holds the old password. dcctl generates the new password
itself, sends it to the pod on stdin and prints it ONCE, here. For automation, or to choose the
password yourself, use --password-stdin with --yes. dcctl reads the first line of stdin and
prints status without echoing the password. For the instance's seed superuser, dcctl also updates
only the password key of the instance Secret that dcctl sim, the probes and a bootstrap re-run read.
If the Secret is missing, dcctl skips it but still reports an update. If reading or patching it
fails, dcctl warns loudly because the reset has already happened.

It refuses an identity that holds no system role. Reset anyone else through the admin API
(resetIdentityMfa), where the log names the operator who did it. The reset is recorded as mfa_reset
by "break-glass:pod-exec".

```
dcctl instances break-glass mfa-reset [email] [flags]
```

### Examples

```
  dcctl instances break-glass mfa-reset --instance acme --email superuser@devicechain.local
  dcctl instances break-glass mfa-reset superuser@devicechain.local --instance acme --kube-context prod
  # read the password from the first line of stdin and print status without the password
  dcctl instances break-glass mfa-reset --instance acme --email superuser@devicechain.local --password-stdin --yes
```

### Options

```
      --email string                  the operator identity's address (or give it as the argument)
  -h, --help[=true|false]             help for mfa-reset
      --instance string               instance whose pod to run in (required)
      --kube-context string           kube context of the cluster the instance runs in (default: the one recorded for the instance, else the current one)
      --password-stdin[=true|false]   read the new password from the first line of stdin (requires --yes)
  -y, --yes[=true|false]              skip the confirmation prompt
```

### SEE ALSO

* [dcctl instances break-glass](#dcctl-instances-break-glass)	 - Recover an operator account without signing in, with cluster credentials

## dcctl instances list {#dcctl-instances-list}

List the instances bootstrapped on this machine and the clusters they live in

### Synopsis

Lists every instance dcctl has state for, the cluster it was bootstrapped into,
and whether that cluster is still there.

The cluster column is read from a record written at bootstrap. An instance created
before dcctl recorded that shows as "no record" — destroy still works on it, but it
falls back to guessing the cluster from the instance name, which is wrong for any
instance bootstrapped with --kube-context.

A row reading "cluster gone" is an instance whose cluster has been deleted out from
under it, leaving only local state. That is the normal end state of a validation rig
run, and clearing it is what `dcctl destroy` does.

-o json prints an array with one object per instance (instance, namespace, provider, cluster,
kubeContext, status, hasRecord) and nothing else on stdout; an empty array when there are none.

```
dcctl instances list [flags]
```

### Examples

```
  dcctl instances list
  dcctl instances list -o json
```

### Options

```
  -h, --help[=true|false]   help for list
  -o, --output string       output format: table or json (default "table")
```

### SEE ALSO

* [dcctl instances](#dcctl-instances)	 - Inspect the DeviceChain instances on this machine

## dcctl instances reclaim {#dcctl-instances-reclaim}

Take the cluster lock from an operator whose run has stopped

### Synopsis

Takes the lock a dcctl run holds while it applies to a cluster.

A run holds the lock and renews it continuously. If the process is killed without
being able to give it back — a lost laptop, a dead SSH session, an OOM — the lock
stays until somebody takes it.

This command refuses until the lock has gone a full lease duration with nothing
touching it, which it verifies by watching rather than by comparing timestamps, so
that two machines whose clocks disagree cannot produce a wrong answer. That check
takes about a minute and there is no way to skip it.

🔴 It cannot tell a dead process from one that is merely stopped — a suspended VM
or a closed laptop lid looks exactly the same from here, and no amount of waiting
changes that. Confirm the other process is really gone before you take its lock.
You will be asked to type the holder's identity back, which is there to make you
read it. Live executor operations or target custody block reclaim. For recovery
after executor loss, see dcctl executor unenroll --help.

```
dcctl instances reclaim [flags]
```

### Examples

```
  dcctl instances reclaim
  dcctl instances reclaim --kube-context prod
```

### Options

```
  -h, --help[=true|false]     help for reclaim
      --kube-context string   kube context of the cluster whose lock to take (default: current context)
```

### SEE ALSO

* [dcctl instances](#dcctl-instances)	 - Inspect the DeviceChain instances on this machine

## dcctl instances release {#dcctl-instances-release}

Remove an instance declaration without destroying the instance

### Synopsis

Removes the finalizer from an instance declaration and deletes it.

🔴 THIS DESTROYS NOTHING. The namespaces, the databases, the volumes and the
workloads are all still there afterwards, and dcctl will no longer have a
declaration describing them. That is the point: it is the escape hatch for a
declaration that cannot be deleted because the operator that would clear its
finalizer is gone.

If what you want is to remove the instance, use `dcctl destroy`, which
clears the finalizer itself as its last step.

It first checks the cluster's DeviceChain operator. A cluster whose operator is not
the one this dcctl was built for is refused: run the release from the dcctl that
matches it, or pass --force to release anyway. A cluster with no operator at all is
let through, because a declaration left without one is what this command is for.

It needs get on customresourcedefinitions (to read the operator's definitions),
get and patch on instances.core.devicechain.io (it patches the finalizer list rather
than updating the whole declaration), and delete on it. Release and reclaim also
need list on InstanceOperations and get on the operator namespace's
dcctl-infra-custody ConfigMap. --force cannot override these checks.

```
dcctl instances release <instance> [flags]
```

### Examples

```
  dcctl instances release acme
  dcctl instances release acme --kube-context prod --yes
```

### Options

```
      --force[=true|false]    release even when the cluster's operator does not match this dcctl
  -h, --help[=true|false]     help for release
      --kube-context string   kube context of the cluster holding the declaration
      --yes[=true|false]      skip the confirmation prompt
```

### SEE ALSO

* [dcctl instances](#dcctl-instances)	 - Inspect the DeviceChain instances on this machine

## dcctl instances rewrite-storage {#dcctl-instances-rewrite-storage}

Reescribe todas las instancias con almacenamiento v1 y retira v1beta1 de las versiones almacenadas del CRD

### Synopsis

Inicia o reanuda la reescritura del almacenamiento de instancias en todo el clúster.

Ejecuta `dcctl instances rewrite-storage --kube-context <context>` después de que `dcctl install` cambie a `v1` el almacenamiento de un CRD existente. El comando usa el recibo verificado de la instantánea del plano de control, mantiene el bloqueo del clúster, reescribe las instancias mediante el endpoint `v1`, comprueba un inventario actualizado y elimina `v1beta1` de `status.storedVersions`. Vuelve a ejecutarlo para reanudar una reescritura interrumpida. Si el comando indica `[v1]` sin una prueba válida de reescritura, sigue sus instrucciones para restaurar `v1beta1` en `status.storedVersions` de la CRD y vuelve a ejecutarlo.

Para actualizar a v2, se exige una prueba de que solo se usa el almacenamiento `v1`. Si el CRD se creó con almacenamiento `v1`, el punto de control que registra `dcctl install` ya aporta esa prueba.

```
dcctl instances rewrite-storage [flags]
```

### Options

```
  -h, --help[=true|false]     help for rewrite-storage
      --kube-context string   Contexto de kubeconfig del clúster que se reescribirá (obligatorio)
```

### SEE ALSO

* [dcctl instances](#dcctl-instances)	 - Inspect the DeviceChain instances on this machine

## dcctl intent {#dcctl-intent}

Read and change tenant intents

### Synopsis

Read and change tenant intents using your own tenant identity. Reading requires intent:read. Changes require intent:write. To suspend an intent you can use alarm:write instead. Scoped members and service tokens are refused. In SHADOW, intents observe the desired record. An intent can change device settings only after separate authorization and an explicit start.

### Options

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl intent counts](#dcctl-intent-counts)	 - Read desired and reported configuration counts for an intent
* [dcctl intent create](#dcctl-intent-create)	 - Create a DRAFT intent from a file
* [dcctl intent edit](#dcctl-intent-edit)	 - Replace an intent's draft spec from a file
* [dcctl intent get](#dcctl-intent-get)	 - Read an intent and its draft spec and digest
* [dcctl intent list](#dcctl-intent-list)	 - List every page of tenant intents
* [dcctl intent plans](#dcctl-intent-plans)	 - Read one page of an intent's recorded plans
* [dcctl intent preview](#dcctl-intent-preview)	 - Show what an intent file's target holds and whether it is eligible to publish
* [dcctl intent publish](#dcctl-intent-publish)	 - Publish an intent's draft as a new version
* [dcctl intent resume](#dcctl-intent-resume)	 - Return a SUSPENDED intent to SHADOW
* [dcctl intent retire](#dcctl-intent-retire)	 - Retire an intent for good
* [dcctl intent rollback](#dcctl-intent-rollback)	 - Publish an earlier version of an intent again
* [dcctl intent shadow-report](#dcctl-intent-shadow-report)	 - Summarize an intent's shadow evaluations over a window
* [dcctl intent status](#dcctl-intent-status)	 - Read an intent's current evaluation status
* [dcctl intent suspend](#dcctl-intent-suspend)	 - Suspend a SHADOW intent
* [dcctl intent versions](#dcctl-intent-versions)	 - Read every page of an intent's published versions

## dcctl intent counts {#dcctl-intent-counts}

Read desired and reported configuration counts for an intent

### Synopsis

Read configuration counts for a published intent's frozen group or one current profile within it. Requires tenant-wide intent:read and device:read. Use -o table or -o json.

```
dcctl intent counts TOKEN [flags]
```

### Options

```
  -o, --output string    Output format: table or json (default "table")
      --profile string   Limit the count to a current device profile in the group
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent create {#dcctl-intent-create}

Create a DRAFT intent from a file

### Synopsis

Create a DRAFT intent from a file. Reads the intent file strictly and creates the intent as a DRAFT owned by you. Before signing in, dcctl rejects unknown or missing keys, a different apiVersion or kind, or a spec that fails local checks. The server can enforce a lower limit on devices per intent. A token the tenant has ever used is refused CONFLICT. Requires intent:write unless stated; scoped members, agents and service tokens are refused.

Use -o table or -o json; the intent is printed as the server returned it. Server refusal codes are preserved. Unsupported instances and clusters still upgrading return an error; retry after the upgrade.

```
dcctl intent create [flags]
```

### Options

```
  -f, --file string     Intent file, YAML or JSON (required)
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent edit {#dcctl-intent-edit}

Replace an intent's draft spec from a file

### Synopsis

Replace an intent's draft spec from a file. Reads the intent, then replaces its draft spec with the file's, naming the draft digest it read. If the draft changed in between the server refuses CONFLICT; the command prints that and does not try again. Read the intent again and decide. Only the spec is replaced: a file whose token, name or description differs from the intent's is rejected before anything is changed. Requires intent:write unless stated; scoped members, agents and service tokens are refused.

Use -o table or -o json; the intent is printed as the server returned it. Server refusal codes are preserved. Unsupported instances and clusters still upgrading return an error; retry after the upgrade.

```
dcctl intent edit TOKEN [flags]
```

### Options

```
  -f, --file string     Intent file, YAML or JSON (required)
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent get {#dcctl-intent-get}

Read an intent and its draft spec and digest

### Synopsis

Read an intent and its draft spec and digest. Requires intent:read; scoped members and service tokens are refused.

Use -o table or -o json. Unsupported instances and clusters still upgrading return an error; retry after the upgrade. Server refusal codes are preserved. Version numbers and epoch are identifiers, not device counts.

```
dcctl intent get TOKEN [flags]
```

### Options

```
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent list {#dcctl-intent-list}

List every page of tenant intents

### Synopsis

List every page of tenant intents. Requires intent:read; scoped members and service tokens are refused.

Use -o table or -o json. Unsupported instances and clusters still upgrading return an error; retry after the upgrade. Server refusal codes are preserved. Version numbers and epoch are identifiers, not device counts.

```
dcctl intent list [flags]
```

### Options

```
      --lifecycle string   Filter by DRAFT, SHADOW, ACTIVE, SUSPENDED or RETIRED
  -o, --output string      Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent plans {#dcctl-intent-plans}

Read one page of an intent's recorded plans

### Synopsis

Read one page of an intent's recorded plans. Plans are ordered newest first across published versions. The output includes the page bounds and total.

Requires intent:read. Scoped members and service tokens are refused. Use -o table or -o json. When a cluster is still upgrading, retry after the upgrade.

```
dcctl intent plans TOKEN [flags]
```

### Options

```
  -o, --output string     Output format: table or json (default "table")
      --page-number int   Page to read (starting at 1) (default 1)
      --page-size int     Plans per page (default 100)
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent preview {#dcctl-intent-preview}

Show what an intent file's target holds and whether it is eligible to publish

### Synopsis

Show what an intent file's target holds and whether it is eligible to publish. Reads the intent file strictly and asks the server what its target holds now: the member count, the members by the value type their profile declares for the key (a 'not declared' row for the rest) and how many hold a value. Nothing is stored. Requires intent:write and device:read; scoped members, agents and service tokens are refused.

The verdict is eligibility to publish, not a promise: it covers the target, the declarations and overlap with other intents, while publishing also checks the observed-devices quota and may still refuse. The answer is a snapshot. A count shown as unknown means the target was not observed; it is never zero. Counts are from the desired record, not from device reports. One preview runs per tenant at a time; a second is refused CONFLICT and may be retried. Use -o table or -o json.

```
dcctl intent preview [flags]
```

### Options

```
  -f, --file string     Intent file, YAML or JSON (required)
  -o, --output string   Output format: table or json (default "table")
      --token string    Token of the intent the file is a draft of, so its own published version is not counted as an overlap
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent publish {#dcctl-intent-publish}

Publish an intent's draft as a new version

### Synopsis

Publish an intent's draft as a new version. Publishes the draft as a new version and puts the intent in SHADOW, where it is observed and reported on. Also requires device:read. With --draft-digest the server publishes only that draft. If the digest differs, it refuses CONFLICT. Without it the command uses intent:read to fetch the current digest and publishes that draft. If that read returns no digest, dcctl stops before requesting publication. Refused DEPENDENCY_UNAVAILABLE whenever the instance cannot check the target. Requires intent:write unless stated; scoped members, agents and service tokens are refused.

Use -o table or -o json; the intent is printed as the server returned it. Server refusal codes are preserved. Unsupported instances and clusters still upgrading return an error; retry after the upgrade.

```
dcctl intent publish TOKEN [flags]
```

### Options

```
      --draft-digest string   Publish only the draft with this digest, as printed by get, create or edit
  -o, --output string         Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent resume {#dcctl-intent-resume}

Return a SUSPENDED intent to SHADOW

### Synopsis

Return a SUSPENDED intent to SHADOW. Returns a SUSPENDED intent to SHADOW. Requires intent:write unless stated; scoped members, agents and service tokens are refused.

Use -o table or -o json; the intent is printed as the server returned it. Server refusal codes are preserved. Unsupported instances and clusters still upgrading return an error; retry after the upgrade.

```
dcctl intent resume TOKEN [flags]
```

### Options

```
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent retire {#dcctl-intent-retire}

Retire an intent for good

### Synopsis

Retire an intent for good. Ends an intent for good. There is no delete and no way back: a retired intent's token is never reused in the tenant. Requires intent:write unless stated; scoped members, agents and service tokens are refused.

Use -o table or -o json; the intent is printed as the server returned it. Server refusal codes are preserved. Unsupported instances and clusters still upgrading return an error; retry after the upgrade.

```
dcctl intent retire TOKEN [flags]
```

### Options

```
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent rollback {#dcctl-intent-rollback}

Publish an earlier version of an intent again

### Synopsis

Publish an earlier version of an intent again. Publishes the version named by --version again, as the next version, with the same checks as publish. Also requires device:read. Allowed for a SHADOW intent only. Requires intent:write unless stated; scoped members, agents and service tokens are refused.

Use -o table or -o json; the intent is printed as the server returned it. Server refusal codes are preserved. Unsupported instances and clusters still upgrading return an error; retry after the upgrade.

```
dcctl intent rollback TOKEN [flags]
```

### Options

```
  -o, --output string   Output format: table or json (default "table")
      --version int     Number of the published version to publish again (required)
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent shadow-report {#dcctl-intent-shadow-report}

Summarize an intent's shadow evaluations over a window

### Synopsis

Summarize an intent's shadow evaluations over a window. Use RFC 3339 timestamps. The start is inclusive and the end is exclusive. Omitting --to uses the server's current time. Counts come from the desired record DeviceChain holds for each device.

Requires intent:read. Scoped members and service tokens are refused. Use -o table or -o json. When a cluster is still upgrading, retry after the upgrade.

```
dcctl intent shadow-report TOKEN [flags]
```

### Options

```
      --from string     Window start (inclusive, RFC 3339, required)
  -o, --output string   Output format: table or json (default "table")
      --to string       Window end (exclusive, RFC 3339, defaults to now)
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent status {#dcctl-intent-status}

Read an intent's current evaluation status

### Synopsis

Read an intent's current evaluation status. Shows the evaluation state, code and timestamp, and the intent's epoch. The table prints no status when the evaluation status is absent.

Requires intent:read. Scoped members and service tokens are refused. Use -o table or -o json. When a cluster is still upgrading, retry after the upgrade.

```
dcctl intent status TOKEN [flags]
```

### Options

```
      --after string         Resume a watch after this saved cursor
  -o, --output string        Output format: table or json (default "table")
      --watch[=true|false]   Pull new events. Print the current snapshot first unless you resume with --after
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent suspend {#dcctl-intent-suspend}

Suspend a SHADOW intent

### Synopsis

Suspend a SHADOW intent. Stops a SHADOW intent, recording an optional note. Allowed with alarm:write instead of intent:write: stopping needs less than starting. Requires intent:write unless stated; scoped members, agents and service tokens are refused.

Use -o table or -o json; the intent is printed as the server returned it. Server refusal codes are preserved. Unsupported instances and clusters still upgrading return an error; retry after the upgrade.

```
dcctl intent suspend TOKEN [flags]
```

### Options

```
      --note string     Why the intent is suspended, in at most 1000 bytes
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl intent versions {#dcctl-intent-versions}

Read every page of an intent's published versions

### Synopsis

Read every page of an intent's published versions. Requires intent:read; scoped members and service tokens are refused.

Use -o table or -o json. Unsupported instances and clusters still upgrading return an error; retry after the upgrade. Server refusal codes are preserved. Version numbers and epoch are identifiers, not device counts.

```
dcctl intent versions TOKEN [flags]
```

### Options

```
  -o, --output string   Output format: table or json (default "table")
```

### Options inherited from parent commands

```
      --email string        tenant member sign-in identity (required)
  -h, --help[=true|false]   help for intents
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant ID or visible name (exact ID required for changes without a terminal)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl intent](#dcctl-intent)	 - Read and change tenant intents

## dcctl preflight {#dcctl-preflight}

Check local prerequisites for installing a cluster

### Synopsis

Proactively diagnoses local-system prerequisites (tools, docker, kernel limits, disk, ports, kube contexts) before 'dcctl install' prepares a cluster, with an actionable fix for each problem found.

These are the prerequisites for standing a cluster up, not for building an instance on one: a bootstrap runs against a cluster 'dcctl install' has already prepared, so run this before the install.

```
dcctl preflight [provider] [flags]
```

### Examples

```
  dcctl preflight local
  dcctl preflight local --kube-context prod
  dcctl preflight local --cluster scratch --build
```

### Options

```
      --build[=true|false]    check for building images from source (needs Docker even on an existing cluster)
      --cluster string        local provider: the kind cluster the run would create or use (default "devicechain")
  -h, --help[=true|false]     help for preflight
      --kube-context string   check for installing into this existing cluster instead of a local kind cluster
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl presence {#dcctl-presence}

Inspect and repair device presence

### Synopsis

Operate on the live presence projection of a tenant's devices.

A device's presence is either INFERRED — derived from its own traffic, and swept to
offline after a period of silence — or ASSERTED, meaning some event source is telling
the platform directly whether that device is connected.

An asserted device is judged only by that source. If the source stops running, the
platform stops hearing about the device and neither of the two mechanisms that would
ordinarily repair a stale row can touch it: the inactivity sweep skips asserted rows,
and a data event cannot flip one. The device keeps whatever presence it last had, for
as long as the source stays away.

'presence demote' is the way back: it releases a source's custody of its devices and
hands them to inference again.

### Options

```
      --email string        identity to authenticate as; it must be a member of the tenant (required)
  -h, --help[=true|false]   help for presence
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant whose devices are affected (required)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl presence demote](#dcctl-presence-demote)	 - Return an event source's asserted devices to inferred presence

## dcctl presence demote {#dcctl-presence-demote}

Return an event source's asserted devices to inferred presence

### Synopsis

Release an event source's custody of every device it asserts presence for,
returning those devices to inferred presence.

Use this when a presence source has stopped running and its devices are frozen. A
device that was connected when the source went away reads connected forever — the
console, agents and rules all report a live device, and commands are dispatched into a
transport that drops them. A device that was disconnected has its commands held, and
those held commands count against the tenant's undelivered ceiling, so one wedged
device can block enqueues for healthy ones.

Demoting asserts NOTHING about connectivity. It does not mark anything offline: it
changes who decides. A stale-online device becomes eligible for the inactivity sweep
again and is judged on its own traffic; a wedged-offline device is reconnected by its
next event.

THE BLAST RADIUS IS AN ENTIRE EVENT SOURCE unless you narrow it with --device, so
--source is required and is never guessed. Pass it exactly as a device's reported
source: for MQTT and HTTP that is the event source's own configured id ("mqtt1",
"http1"), for Sparkplug "sparkplug:\<hostId>", for LwM2M "lwm2m". A source nobody uses
is not an error — it simply matches nothing — so a misspelling looks exactly like a
finished run, and this command says so when the first page matches no rows.

The server answers one page at a time; this command walks the whole source and reports
the totals. It is safe to re-run: an interrupted walk resumes by running it again, and
a device that is already inferred is not matched a second time.

Start with --dry-run, which writes nothing and lists the devices in scope.

```
dcctl presence demote [flags]
```

### Examples

```
  # first, list the devices in scope and write nothing
  dcctl presence demote -t acme --email ops@example.com --password '<password>' --source mqtt1 --reason "broker replaced" --dry-run
  dcctl presence demote -t acme --email ops@example.com --password '<password>' --source mqtt1 --reason "broker replaced"
  # narrow the run to two devices within the source
  dcctl presence demote -t acme --email ops@example.com --password '<password>' --source sparkplug:plant1 --reason "host retired" --device pump-7 --device pump-8
```

### Options

```
      --device stringArray     limit the run to this device token, within the source; repeat for more (default: the whole source)
      --dry-run[=true|false]   list the devices in scope and write nothing
  -h, --help[=true|false]      help for demote
      --page int               devices per server round-trip, 1-1000 (default 200)
      --reason string          why this source is being released; recorded on every event written (required)
      --source string          event source whose devices are released, exactly as they report it (required)
  -y, --yes[=true|false]       assume yes for prompts
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant whose devices are affected (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl presence](#dcctl-presence)	 - Inspect and repair device presence

## dcctl product {#dcctl-product}

Export, plan and apply a tenant's product as files

### Synopsis

Promote a tenant's product through git: export it to a directory of files, review a change
as a plan, and apply the files to the same or another tenant.

The product is the device types, device profiles (metrics, calculated metrics, payload
decoders with their test vectors, typed commands, detection rules and canvas graphs),
dashboards, outbound connectors and inbound integrations. Everything is read and written over
the same tenant GraphQL the console uses, as the identity you sign in with, so the server
authorizes every call; this command checks no permission itself.

The command tree and bundle format are covered by the versioning policy from v1.10; the bundle
format keeps the version product.devicechain.io/v1alpha1.

SECRETS ARE HANDLES, NEVER VALUES. The platform never reveals a stored connector credential or
an integration's bearer token, so an export cannot contain one. A connector's credential is
named by a handle (credential: \{handle: env:NAME\}) that apply resolves from the environment.
Plan and apply scan the bundle for values shaped like a secret. They refuse matches by default.
Use --allow-suspected-secrets only for false positives.

### Options

```
      --email string        identity to authenticate as; it must be a member of the tenant (required)
  -h, --help[=true|false]   help for product
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --kinds string        comma-separated kinds to include: device-types, profiles, integrations, connectors, dashboards (export default: all)
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant to read or change (required)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl product apply](#dcctl-product-apply)	 - Make the tenant hold the bundle, then publish
* [dcctl product export](#dcctl-product-export)	 - Write the tenant's product to a directory
* [dcctl product plan](#dcctl-product-plan)	 - Show what applying a bundle would change, without changing it
* [dcctl product rotate-integration-token](#dcctl-product-rotate-integration-token)	 - Issue a new bearer token for an inbound integration

## dcctl product apply {#dcctl-product-apply}

Make the tenant hold the bundle, then publish

### Synopsis

Make the tenant hold the bundle in \<dir>. Apply creates or updates drafts by token, then
publishes changes by default. After a partial failure, fix the cause and run apply again.
--republish repeats publication on every run. --rotate-secrets resends available credentials.

Order: connectors, profiles (with their definitions), device types, integrations, dashboards.

Concurrency: connector and dashboard writes are conditional on the version stamp read when the
plan was made, so an edit made by someone else in between is refused rather than overwritten.
Device types, profiles and their definitions, and integrations carry no such stamp, so a
concurrent edit to those is last-writer-wins.

Publishing: apply publishes changed or unpublished profiles, connectors and dashboards by
default. It also publishes newer connector drafts. It publishes profiles and dashboards when
it detects a difference between the published version and the bundle. Use --no-publish to
keep changes in draft. A profile's rules and position declaration cannot be read back from a
published version. If you used --no-publish or a run failed after writing the draft, run apply
with --republish to publish those changes.

Credentials: omitting the credential field from a bundled connector clears its stored credential.
If you include a handle and the connector has no credential, apply requires the environment
variable the handle names. Apply also resends its value when the destination changes or you
pass --rotate-secrets. If the variable is empty or unset, rotation keeps the stored credential.

A new inbound integration gets a server-generated bearer token that this command does not capture.
Run 'dcctl product rotate-integration-token \<integration-token>' to issue one.

```
dcctl product apply <dir> [flags]
```

### Examples

```
  dcctl product apply ./acme --tenant acme-prod --email you@example.com --password '<password>'
  # converge drafts and stop, without publishing
  dcctl product apply ./acme --tenant acme-prod --email you@example.com --password '<password>' --no-publish
  # apply without printing the plan first
  dcctl product apply ./acme --tenant acme-prod --email you@example.com --password '<password>' --yes
```

### Options

```
      --allow-suspected-secrets[=true|false]   proceed although the bundle holds values shaped like a secret
  -h, --help[=true|false]                      help for apply
      --no-publish[=true|false]                converge drafts and stop; do not publish
      --republish[=true|false]                 publish every profile, connector and dashboard in the bundle even if nothing seems to have changed
      --rotate-secrets[=true|false]            send every connector credential whose handle is set, not only to connectors without one
      --yes[=true|false]                       apply without printing the plan first
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --kinds string       comma-separated kinds to include: device-types, profiles, integrations, connectors, dashboards (export default: all)
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant to read or change (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl product](#dcctl-product)	 - Export, plan and apply a tenant's product as files

## dcctl product export {#dcctl-product-export}

Write the tenant's product to a directory

### Synopsis

Write the tenant's product to \<dir> as a product.yaml and one file per resource.

\<dir> must be empty, absent, or already a bundle (it holds a product.yaml). Export clears the
bundle's resource directories before writing. This removes files for deleted resources and
for kinds you omit with --kinds. Exporting twice with nothing changed in between writes the
same bytes both times.

What is exported is the DRAFT of each profile, connector and dashboard; apply publishes it
again. Device-type maintenance windows, dynamic groups and customers are NOT part of the
bundle: a device type or rule that names one carries its token as a reference, which must
already exist where the bundle is applied.

An opt-in area this instance does not serve (outbound connectors) is skipped with a warning
unless you name it in --kinds.

```
dcctl product export <dir> [flags]
```

### Examples

```
  dcctl product export ./acme --tenant acme --email you@example.com --password '<password>'
  dcctl product export ./acme --tenant acme --email you@example.com --password '<password>' --kinds device-types,profiles
  dcctl product export ./acme --tenant acme --email you@example.com --password '<password>' --name "Acme product"
```

### Options

```
  -h, --help[=true|false]   help for export
      --name string         label for the product, written to product.yaml (default: the existing bundle's)
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --kinds string       comma-separated kinds to include: device-types, profiles, integrations, connectors, dashboards (export default: all)
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant to read or change (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl product](#dcctl-product)	 - Export, plan and apply a tenant's product as files

## dcctl product plan {#dcctl-product-plan}

Show what applying a bundle would change, without changing it

### Synopsis

Read the tenant and print what 'apply' would do to make it hold the bundle in \<dir>.
Nothing is written.

A line starts with + (create), ~ (update), - (delete) or ^ (publish). Deletes happen only to
the metric, command and rule definitions UNDER a profile the bundle carries. A device type,
profile, integration, connector or dashboard outside the bundle is reported as a note and
normally left alone. A matching token can move a definition from an omitted profile to a
profile in the bundle.

A matching tenant usually has an empty plan. --republish and --rotate-secrets can still
produce changes. Use --fail-on-changes to exit non-zero on changes for drift detection in CI.

```
dcctl product plan <dir> [flags]
```

### Examples

```
  dcctl product plan ./acme --tenant acme-prod --email you@example.com --password '<password>'
  # exits non-zero when the tenant has drifted from the bundle, for CI
  dcctl product plan ./acme --tenant acme-prod --email you@example.com --password '<password>' --fail-on-changes
```

### Options

```
      --allow-suspected-secrets[=true|false]   proceed although the bundle holds values shaped like a secret
      --fail-on-changes[=true|false]           exit non-zero when the plan has changes
  -h, --help[=true|false]                      help for plan
      --no-publish[=true|false]                converge drafts and stop; do not publish
      --republish[=true|false]                 publish every profile, connector and dashboard in the bundle even if nothing seems to have changed
      --rotate-secrets[=true|false]            send every connector credential whose handle is set, not only to connectors without one
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --kinds string       comma-separated kinds to include: device-types, profiles, integrations, connectors, dashboards (export default: all)
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant to read or change (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl product](#dcctl-product)	 - Export, plan and apply a tenant's product as files

## dcctl product rotate-integration-token {#dcctl-product-rotate-integration-token}

Issue a new bearer token for an inbound integration

### Synopsis

Replace an inbound integration's bearer token with a server-generated token.
The old token stops working immediately with no overlap. The new token is shown only this once.

Only the issued token is printed to stdout, followed by a newline, so it can be captured by
a shell. A warning is written to stderr. This command does not save the token to a file.

```
dcctl product rotate-integration-token <integration-token> [flags]
```

### Examples

```
  dcctl product rotate-integration-token chirpstack-1 --tenant acme --email you@example.com --password '<password>'
  dcctl product rotate-integration-token chirpstack-1 --tenant acme --email you@example.com --password '<password>' --server dc.example.com --tls
```

### Options

```
  -h, --help[=true|false]   help for rotate-integration-token
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --kinds string       comma-separated kinds to include: device-types, profiles, integrations, connectors, dashboards (export default: all)
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
  -t, --tenant string      tenant to read or change (required)
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl product](#dcctl-product)	 - Export, plan and apply a tenant's product as files

## dcctl relationship {#dcctl-relationship}

Add, list and remove typed entity relationships

### Synopsis

Manage a tenant's typed entity relationship graph as the identity you sign in with.
Endpoints are identified by entity type and token. The relationship type must already exist;
the server validates entity types, endpoints and permissions.

### Options

```
      --email string        identity to authenticate as; it must be a member of the tenant (required)
  -h, --help[=true|false]   help for relationship
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --json[=true|false]   print JSON (equivalent to --output json)
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -o, --output string       output format: table or json (default "table")
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant that owns the relationships (required)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl relationship add](#dcctl-relationship-add)	 - Create one typed entity relationship
* [dcctl relationship list](#dcctl-relationship-list)	 - List one page of typed entity relationships
* [dcctl relationship remove](#dcctl-relationship-remove)	 - Remove relationships by their tokens

## dcctl relationship add {#dcctl-relationship-add}

Create one typed entity relationship

### Synopsis

Create a relationship with its own token between a source and a target entity.
Give --source-type, --source, --target-type, --target and --relationship-type.
Optional --metadata is passed as the API's metadata string.

```
dcctl relationship add <token> [flags]
```

### Options

```
  -h, --help[=true|false]          help for add
      --metadata string            optional relationship metadata string
      --relationship-type string   relationship type token
      --source string              source entity token
      --source-type string         source entity type
      --target string              target entity token
      --target-type string         target entity type
```

### Options inherited from parent commands

```
      --email string        identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --json[=true|false]   print JSON (equivalent to --output json)
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -o, --output string       output format: table or json (default "table")
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant that owns the relationships (required)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl relationship](#dcctl-relationship)	 - Add, list and remove typed entity relationships

## dcctl relationship list {#dcctl-relationship-list}

List one page of typed entity relationships

### Synopsis

List one page of relationships, including pagination totals in table and JSON output.
Narrow by source, target, relationship type or whether the relationship type is tracked.
An endpoint token filter requires its corresponding entity type. --tracked=false selects
untracked relationships; omitting --tracked includes both.

```
dcctl relationship list [flags]
```

### Options

```
  -h, --help[=true|false]          help for list
      --page-number int            page to read (starting at 1) (default 1)
      --page-size int              number of relationships per page (default 100)
      --relationship-type string   relationship type token
      --source string              source entity token
      --source-type string         source entity type
      --target string              target entity token
      --target-type string         target entity type
      --tracked[=true|false]       filter by whether the relationship type is tracked (default: both)
```

### Options inherited from parent commands

```
      --email string        identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --json[=true|false]   print JSON (equivalent to --output json)
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -o, --output string       output format: table or json (default "table")
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant that owns the relationships (required)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl relationship](#dcctl-relationship)	 - Add, list and remove typed entity relationships

## dcctl relationship remove {#dcctl-relationship-remove}

Remove relationships by their tokens

### Synopsis

Remove the relationships named by their own tokens in one API request.
If none of the tokens match, the command succeeds and reports that nothing was removed.

```
dcctl relationship remove <token> [token...] [flags]
```

### Options

```
  -h, --help[=true|false]   help for remove
```

### Options inherited from parent commands

```
      --email string        identity to authenticate as; it must be a member of the tenant (required)
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --json[=true|false]   print JSON (equivalent to --output json)
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -o, --output string       output format: table or json (default "table")
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant that owns the relationships (required)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl relationship](#dcctl-relationship)	 - Add, list and remove typed entity relationships

## dcctl resgen {#dcctl-resgen}

Generate configuration resources

### Synopsis

Generates configuration resources directly from the microservice codebase.

Writes the default instance configuration as a YAML file under ./resources (created in
the current directory if it does not exist), named \<group>_\<name>.yaml. The files are
rendered from the same typed configuration the services validate at startup, so they
are a starting point for an instance declaration that is known to parse.

```
dcctl resgen [flags]
```

### Options

```
  -h, --help[=true|false]   help for resgen
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl restore {#dcctl-restore}

Verify a backup and print a restore plan, or restore its object store

### Synopsis

Verify local backup bytes, identity and coverage before connecting to the installed instance.
--plan reads target stream state and blob bytes, refuses possible newer-data loss and prints the plan; it changes nothing.
Freeze target writers while planning; a plan is an observation, not a reservation for a later apply.

--apply --only object-store writes the backup's objects into the target instance's blob store. It refuses a
target holding any object that differs from the backup, or is not in it, unless --overwrite-target is given;
objects already identical are left alone, so an interrupted restore is finished by running it again.
Every object is checked against the verified backup before it is committed, and the target is read back at
the end. Stream restore is experimental and unsupported in this release. It requires --only streams,
DCCTL_EXPERIMENTAL_STREAM_RESTORE=1 and an active stream recovery hold on the target. Otherwise --apply
requires --only object-store.

```
dcctl restore <instance> --from <backup-set> (--plan | --apply --only object-store) [flags]
```

### Examples

```
  dcctl restore acme --from ./acme-backup --plan
  dcctl restore acme --from ./acme-backup --plan --kube-context prod
  dcctl restore acme-copy --from ./acme-backup --plan --force-foreign
  dcctl restore acme --from ./acme-backup --apply --only object-store --blob-directory /mnt/acme-blob
```

### Options

```
      --apply[=true|false]              Restore the resources named by --only into the target instance
      --blob-directory string           Mounted/exported target filesystem blob PVC root (read-only for --plan, writable for --apply)
      --force-foreign[=true|false]      Allow a foreign instance or tenant identity when planning. Object restore requires the same instance and a whole-instance backup. Coverage and loss checks still apply.
      --from string                     Local verified backup-set directory (required)
  -h, --help[=true|false]               help for restore
      --kube-context string             Kubernetes context of the installed instance
      --nats-url string                 Reachable broker URL (default: port-forward)
      --only string                     resource to restore: object-store or streams (experimental and unsupported, requires DCCTL_EXPERIMENTAL_STREAM_RESTORE=1 and a recovery hold)
      --overwrite-target[=true|false]   With --apply, replace target objects that differ from the backup; objects not in the backup are kept
      --plan[=true|false]               Print a plan without applying it
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl rollout-fence {#dcctl-rollout-fence}

Inspect an instance's protocol floors

### Synopsis

Inspect an instance's protocol floors.

Exit code 0 means success, 1 an operational failure, and 2 invalid arguments.

```
dcctl rollout-fence [flags]
```

### Options

```
  -h, --help[=true|false]     help for rollout-fence
      --instance string       Instance ID
      --kube-context string   Kubernetes context (default: recorded context or kind-<instance>)
  -o, --output string         output format: text or json (default "text")
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl rollout-fence status](#dcctl-rollout-fence-status)	 - Show floors, process evidence and blockers for the next protocol level

## dcctl rollout-fence status {#dcctl-rollout-fence-status}

Show floors, process evidence and blockers for the next protocol level

### Synopsis

Show floors, process evidence and blockers for the next protocol level.

Exit code 0 means success, 1 an operational failure, and 2 invalid arguments.

```
dcctl rollout-fence status [flags]
```

### Options

```
  -h, --help[=true|false]   help for status
```

### Options inherited from parent commands

```
      --instance string       Instance ID
      --kube-context string   Kubernetes context (default: recorded context or kind-<instance>)
  -o, --output string         output format: text or json (default "text")
```

### SEE ALSO

* [dcctl rollout-fence](#dcctl-rollout-fence)	 - Inspect an instance's protocol floors

## dcctl secrets {#dcctl-secrets}

Inspect and verify instance secret material

### Options

```
  -h, --help[=true|false]   help for secrets
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl secrets escrow](#dcctl-secrets-escrow)	 - Work with root-key escrow artifacts

## dcctl secrets escrow {#dcctl-secrets-escrow}

Work with root-key escrow artifacts

### Synopsis

The instance secret-store root key wraps every stored secret. Kubernetes stores the key in
etcd, which no DeviceChain backup contains — so `dcctl bootstrap` normally writes an
encrypted escrow artifact, and these commands are how you check that artifact is the right
one BEFORE the day you need it.

### Options

```
  -h, --help[=true|false]   help for escrow
```

### SEE ALSO

* [dcctl secrets](#dcctl-secrets)	 - Inspect and verify instance secret material
* [dcctl secrets escrow show](#dcctl-secrets-escrow-show)	 - Print what an escrow artifact says about itself (no passphrase needed)
* [dcctl secrets escrow verify](#dcctl-secrets-escrow-verify)	 - Compare an escrow header with a live instance, or open it with --open

## dcctl secrets escrow show {#dcctl-secrets-escrow-show}

Print what an escrow artifact says about itself (no passphrase needed)

### Synopsis

Print the cleartext header of a root-key escrow artifact: the instance it belongs to, when it
was created, its cipher and key-derivation parameters, and the digest of the root key it holds.

Everything printed is cleartext and needs no passphrase; nothing is decrypted. The header is
bound to the encrypted key, so an edit to it fails at restore, but show does not check that. Use it to tell which of several files belongs to which instance. To check an
artifact against a live instance, use "dcctl secrets escrow verify".

```
dcctl secrets escrow show <file> [flags]
```

### Examples

```
  dcctl secrets escrow show ~/.devicechain/escrow/prod.escrow
  dcctl secrets escrow show ./prod-rootkey.escrow
```

### Options

```
  -h, --help[=true|false]   help for show
```

### SEE ALSO

* [dcctl secrets escrow](#dcctl-secrets-escrow)	 - Work with root-key escrow artifacts

## dcctl secrets escrow verify {#dcctl-secrets-escrow-verify}

Compare an escrow header with a live instance, or open it with --open

### Synopsis

Compare a root-key escrow artifact with the root key a live instance is running.

By default, compare only the cleartext header fingerprint with the key in the instance's
root-key Secret or the legacy key in its configuration Secret. If both exist, they must
agree. Use --kube-context to override the current context. This needs no passphrase and
decrypts nothing. A matching header does not prove the artifact can open.

With --open, decrypt and authenticate the artifact and compare the recovered key bytes
with the running key. Supply the original passphrase using --escrow-passphrase-file or
DCCTL_ESCROW_PASSPHRASE (the file takes precedence). This mode never prompts. A missing or
wrong passphrase, damaged artifact, or different key exits non-zero.

Without --open, a fingerprint mismatch also exits non-zero: the header names a different
key, usually because the instance was re-bootstrapped or the file belongs to another instance.

```
dcctl secrets escrow verify <file> [flags]
```

### Examples

```
  # compare the header only; this does not check recoverability
  dcctl secrets escrow verify --instance prod ./prod-rootkey.escrow
  # prove that the artifact opens to the key the instance is running
  dcctl secrets escrow verify --instance prod --open --escrow-passphrase-file ./passphrase ./prod-rootkey.escrow
  dcctl secrets escrow verify --instance prod --open --kube-context prod ./prod-rootkey.escrow
```

### Options

```
      --escrow-passphrase-file string   read the original passphrase for --open from this file (or $DCCTL_ESCROW_PASSPHRASE)
  -h, --help[=true|false]               help for verify
      --instance string                 instance id to check the artifact against (required)
      --kube-context string             kube-context to target (default: current)
      --open[=true|false]               decrypt the artifact and compare its key bytes with the live instance (requires a passphrase)
```

### SEE ALSO

* [dcctl secrets escrow](#dcctl-secrets-escrow)	 - Work with root-key escrow artifacts

## dcctl setup {#dcctl-setup}

Guided set-up: a cluster, then an instance on it

### Synopsis

Guided set-up of DeviceChain on one terminal. See "dcctl setup local".

dcctl install and dcctl bootstrap are unchanged by it, and stay the way to script either step.

### Options

```
  -h, --help[=true|false]   help for setup
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl setup local](#dcctl-setup-local)	 - A guided install, then bootstrap, each with its own approval

## dcctl setup local {#dcctl-setup-local}

A guided install, then bootstrap, each with its own approval

### Synopsis

Prepares a cluster and creates an instance on it, in two stages on one terminal
screen, each with its own review and its own approval:

```
  1. the cluster: the same screens as "dcctl install local --ui=tui", ending on its review;
     Approve installs the cluster.
  2. the instance: once the cluster is installed, a hand-over screen, then the instance and
     root-key escrow choices, ending on the instance's review; Approve creates the instance.
```

Nothing of the instance runs without its own approval, and no key typed before a review has
settled approves it. Leaving after the cluster stage leaves the cluster installed, and setup
prints the dcctl bootstrap command that creates the instance later.

It is guided only. It needs stdin, stdout and stderr to be an interactive terminal (not CI,
not TERM=dumb), has no --yes, and refuses rather than approve anything on its own. To script
the same result, run "dcctl install local" and then "dcctl bootstrap local".

Exit status:
```
  0  the cluster is installed and the instance was created
  1  the cluster stage failed, or was interrupted after its approval (as dcctl install exits 1)
  2  nothing was changed: stopped before the cluster's approval, or refused before starting
  3  the cluster is installed; no instance was created (left before the instance's approval)
  4  the cluster is installed; creating the instance failed, or was interrupted after its approval
```

```
dcctl setup local [flags]
```

### Examples

```
  # a local kind cluster named "devicechain", then an instance on it
  dcctl setup local
  # a small-footprint cluster, for a laptop
  dcctl setup local --compact
  # an existing cluster: dcctl never creates or deletes it
  dcctl setup local --kube-context prod
```

### Options

```
      --cluster string            Start from this local kind cluster, created if it does not exist; it can be changed on screen (default "devicechain")
      --compact[=true|false]      Start with the small-footprint cluster preset (as dcctl install --compact); it can be changed on screen
      --expose-lan[=true|false]   local provider: create the kind cluster with its ports (80, 443 and the MQTT ports 1883-1885) published on every host interface instead of 127.0.0.1 only, so other machines on the network can reach the console and the broker. Off by default: a local install is reachable only from this machine. Applies only when the cluster is created (as dcctl install --expose-lan)
      --ha[=true|false]           Start with the HA cluster topology (as dcctl install --ha); it can be changed on screen
  -h, --help[=true|false]         help for local
      --kube-context string       Start from this existing cluster instead of a local kind cluster (never created or deleted by dcctl); it can be changed on screen
      --no-splash[=true|false]    Skip the DeviceChain logo shown before the first screen
```

### SEE ALSO

* [dcctl setup](#dcctl-setup)	 - Guided set-up: a cluster, then an instance on it

## dcctl sim {#dcctl-sim}

Create and drive DeviceChain simulations

### Synopsis

Create and drive standalone DeviceChain simulations.

'sim create' mints a scoped per-sim identity + tenant on the instance and writes a
handshake file the dc-simulator process reads to come up. 'sim start/stop/status'
drive an already-running sim through its control API; 'sim destroy' tears the
scoped identity and the tenant back down.

The superuser password comes from --admin-password, else $DC_ADMIN_PASSWORD, else the
instance's own Secret on the cluster (read through --kube-context, or the context the
instance was bootstrapped on).

### Options

```
      --admin-email string      superuser identity that mints the scoped sim identity (default "superuser@devicechain.local")
      --admin-password string   superuser password (default: $DC_ADMIN_PASSWORD, else read from the instance's Secret on the cluster)
      --control-addr string     override the control API address for 'sim create' only. By default it reuses the saved address if possible or chooses a localhost port from 8090 to 8189. Other commands use the saved address (default "http://localhost:8090")
  -h, --help[=true|false]       help for sim
  -i, --instance string         instance id (the literal event-ingress path segment; must match the deployed instance.id) (default "devicechain")
      --kube-context string     kube-context to read the superuser password from when none is given (default: the one the instance was bootstrapped on)
      --otp string              one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -s, --server string           instance host for platform API calls (default "localhost")
      --tls[=true|false]        use https/wss for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl sim create](#dcctl-sim-create)	 - Mint a scoped identity + tenant for a sim and write its handshake
* [dcctl sim destroy](#dcctl-sim-destroy)	 - Delete a sim's scoped identity and its tenant
* [dcctl sim run](#dcctl-sim-run)	 - Run the dc-simulator process for a sim, in the foreground
* [dcctl sim start](#dcctl-sim-start)	 - Start (resume) a stopped sim's emit loop
* [dcctl sim status](#dcctl-sim-status)	 - Show a running sim's lifecycle state
* [dcctl sim stop](#dcctl-sim-stop)	 - Stop a running sim's emit loop (tenant + data are kept)
* [dcctl sim windows](#dcctl-sim-windows)	 - Print the recorded episode windows (role, start, end)

## dcctl sim create {#dcctl-sim-create}

Mint a scoped identity + tenant for a sim and write its handshake

### Synopsis

Mint a scoped per-sim identity and tenant on the instance, then write the
handshake file the dc-simulator actor reads to come up.

dcctl is the ONLY caller of the instance admin surface: it logs in as the superuser,
creates the sim's tenant, creates an identity with NO system roles, and binds it to
that tenant with the tenant-admin role (full authority scoped to that one tenant).
The sim actor authenticates as that identity and never touches the admin surface.

Idempotent: re-running create against an existing sim reconciles it (and keeps the
stored password in sync with the identity).

A scenario that needs more than the default tier allows gets its own. towerpulse and
harborpulse publish calculated metrics, which a tier may turn off, so create
ensures a tier of the scenario's own (tp-showcase: calculated metrics on, ingest sized
for the scenario; hp-governed: calculated metrics on, 40 readings/s and burst 256,
so ordinary ticks fit and the restore burst is rate limited) before creating the tenant. It is
created if absent and only RAISED if present, never lowered, and sim destroy leaves it
in place because it is shared by every sim of that scenario. Pass
--tier to use an existing tier instead; that tier is then never created or changed.
dcctl bootstrap seeds only the platform tiers, so a load run that needs a bigger one
(--tier rc-100k, say) adds --tier-config with the limits it must hold and create makes
the tier the same way, raising but never lowering it. A tier that already exists must state
every limit the config names (dcctl cannot see an inherited default), or create refuses and
names the missing key.

```
dcctl sim create <name> [flags]
```

### Examples

```
  dcctl sim create demo
  dcctl sim create demo --manifest harborpulse --instance my-instance --server dc.example.com --tls
  dcctl sim create tower --manifest towerpulse --episode night-shift
  dcctl sim create load --tier rc-100k --tier-config '{"ingestReadingsPerSecond":100000}'
```

### Options

```
      --episode string               towerpulse episode (classic or night-shift; default classic)
  -h, --help[=true|false]            help for create
      --host-header string           Host the instance Gateway routes on, when --server is an address (an IP or localhost) rather than that host; the sim presents it too (default: the instance's recorded host)
      --ingress string               device-plane HTTP ingress base URL (default http(s)://<server>:8081)
      --manifest string              built-in scenario to run (devicepulse, buildingpulse, widgetlab, sitepulse, fleetpulse, towerpulse, harborpulse, officepulse, drone-race, airpulse, campuspulse) (default "devicepulse")
      --mqtt-broker string           NATS MQTT gateway a scenario's command far end dials (default: the local cluster's published MQTT port on a loopback --server, else ssl://<server>:1883; set it explicitly for any other topology)
      --mqtt-insecure[=true|false]   skip verification of the MQTT gateway's certificate (defaults ON without --tls, since a local bring-up's gateway cert is self-signed; pass --mqtt-insecure=false to force verification)
      --seed int                     deterministic generation seed for the sim's populations (default 1)
      --shed-priority int            shed-priority override 1-100 (0 = inherit the tier's); a load-test lever to place a probe tenant in a shed band
      --tenant-name string           the tenant's display name, as the console shows it (default: the scenario's own, else "<sim> (sim)")
      --tier string                  tenant tier to package the sim at (default: the tier the scenario needs, which create makes if absent, else silver)
      --tier-config string           with --tier: JSON object of integer limits the named tier must hold, such as '{"ingestReadingsPerSecond":100000}'; create makes the tier if absent and raises (never lowers) a present one, which must already state every limit named
```

### Options inherited from parent commands

```
      --admin-email string      superuser identity that mints the scoped sim identity (default "superuser@devicechain.local")
      --admin-password string   superuser password (default: $DC_ADMIN_PASSWORD, else read from the instance's Secret on the cluster)
      --control-addr string     override the control API address for 'sim create' only. By default it reuses the saved address if possible or chooses a localhost port from 8090 to 8189. Other commands use the saved address (default "http://localhost:8090")
  -i, --instance string         instance id (the literal event-ingress path segment; must match the deployed instance.id) (default "devicechain")
      --kube-context string     kube-context to read the superuser password from when none is given (default: the one the instance was bootstrapped on)
      --otp string              one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -s, --server string           instance host for platform API calls (default "localhost")
      --tls[=true|false]        use https/wss for platform endpoints
```

### SEE ALSO

* [dcctl sim](#dcctl-sim)	 - Create and drive DeviceChain simulations

## dcctl sim destroy {#dcctl-sim-destroy}

Delete a sim's scoped identity and its tenant

### Synopsis

Tear a sim back down: delete its scoped identity (with its membership), then its
tenant, then the local sim record.

Teardown always tries to delete the tenant after removing the sim's scoped identity.
If other memberships block deletion, dcctl keeps the local sim record. Remove those
memberships and retry 'dcctl sim destroy'.

Teardown order is enforced: the people go first, because the server refuses a tenant
delete while any membership still references it. That is the sim's scoped identity and any
account the scenario minted for its own people (a customer user), which the simulator
records in the sim record as it creates it. A recorded account that belongs to this tenant
alone is deleted; one that also belongs to another tenant only loses its membership here.
The shared owner address an earlier simulator attached loses its membership here too and is
never deleted. Anyone else -- including an account that merely carries the sim's tag -- is not
touched, and the tenant delete will say so.

Cuando se elimina el tenant del simulador, empieza la purga de sus datos en segundo plano, incluidos los dispositivos, los paneles y la telemetría. Usa un nombre nuevo para el simulador de reemplazo. El token del tenant eliminado queda retirado de forma permanente.

After deletion, human access ends at once: no membership remains and no token can be
minted. The DEVICE plane is cut too, but it drains rather than stopping dead, and the
difference matters if you are watching a dashboard. New connects, ingest and command
dispatch are refused within about a minute (the refusal is a cached read, refreshed on
that interval). A session already established keeps its broker-issued credential until it
expires — up to 12 hours by default — though its ingest is refused at admission regardless.
And a device still holding a lifetime or a subscription drops off on its own schedule, so
presence can read connected for a while after the data stops.

```
dcctl sim destroy <name> [flags]
```

### Examples

```
  dcctl sim destroy demo
  dcctl sim destroy demo --instance my-instance --server dc.example.com --tls
```

### Options

```
  -h, --help[=true|false]    help for destroy
      --host-header string   Host the instance Gateway routes on, when --server is an address (an IP or localhost) rather than that host; the sim presents it too (default: the instance's recorded host)
```

### Options inherited from parent commands

```
      --admin-email string      superuser identity that mints the scoped sim identity (default "superuser@devicechain.local")
      --admin-password string   superuser password (default: $DC_ADMIN_PASSWORD, else read from the instance's Secret on the cluster)
      --control-addr string     override the control API address for 'sim create' only. By default it reuses the saved address if possible or chooses a localhost port from 8090 to 8189. Other commands use the saved address (default "http://localhost:8090")
  -i, --instance string         instance id (the literal event-ingress path segment; must match the deployed instance.id) (default "devicechain")
      --kube-context string     kube-context to read the superuser password from when none is given (default: the one the instance was bootstrapped on)
      --otp string              one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -s, --server string           instance host for platform API calls (default "localhost")
      --tls[=true|false]        use https/wss for platform endpoints
```

### SEE ALSO

* [dcctl sim](#dcctl-sim)	 - Create and drive DeviceChain simulations

## dcctl sim run {#dcctl-sim-run}

Run the dc-simulator process for a sim, in the foreground

### Synopsis

Run the dc-simulator process for a sim that 'sim create' made, in the foreground,
with that sim's handshake file and the control port 'sim status/start/stop' reach.

dc-simulator is looked up on PATH unless --simulator names it. Interrupt (Ctrl+C) stops
it gracefully.

--play-devices (sitepulse only) makes the simulator play the device plane itself, the
scene's machine model driving the scene's fleet tracks, instead of a Unity player. Do not
run a player against the same sim while it is on.

```
dcctl sim run <name> [flags]
```

### Examples

```
  dcctl sim run demo
  dcctl sim run harbor --day-length 48m
  dcctl sim run site --play-devices --publish-log ./published.ndjson
  dcctl sim run demo --emit-interval 3s --simulator ./bin/dc-simulator
```

### Options

```
      --day-length duration         harborpulse only: wall time one compressed sim day takes, e.g. 48m (0 keeps the scenario's own 24m day)
      --emit-interval duration      override the telemetry cadence, e.g. 3s (0 keeps the scenario's own)
  -h, --help[=true|false]           help for run
      --play-devices[=true|false]   sitepulse only: play the device plane in the simulator instead of a Unity player
      --publish-log string          with --play-devices: append every event the ingress accepted to this NDJSON file
      --simulator string            path to the dc-simulator binary (default: dc-simulator on PATH)
```

### Options inherited from parent commands

```
      --admin-email string      superuser identity that mints the scoped sim identity (default "superuser@devicechain.local")
      --admin-password string   superuser password (default: $DC_ADMIN_PASSWORD, else read from the instance's Secret on the cluster)
      --control-addr string     override the control API address for 'sim create' only. By default it reuses the saved address if possible or chooses a localhost port from 8090 to 8189. Other commands use the saved address (default "http://localhost:8090")
  -i, --instance string         instance id (the literal event-ingress path segment; must match the deployed instance.id) (default "devicechain")
      --kube-context string     kube-context to read the superuser password from when none is given (default: the one the instance was bootstrapped on)
      --otp string              one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -s, --server string           instance host for platform API calls (default "localhost")
      --tls[=true|false]        use https/wss for platform endpoints
```

### SEE ALSO

* [dcctl sim](#dcctl-sim)	 - Create and drive DeviceChain simulations

## dcctl sim start {#dcctl-sim-start}

Start (resume) a stopped sim's emit loop

```
dcctl sim start <name> [flags]
```

### Examples

```
  dcctl sim start demo
  dcctl sim start harbor
```

### Options

```
  -h, --help[=true|false]   help for start
```

### Options inherited from parent commands

```
      --admin-email string      superuser identity that mints the scoped sim identity (default "superuser@devicechain.local")
      --admin-password string   superuser password (default: $DC_ADMIN_PASSWORD, else read from the instance's Secret on the cluster)
      --control-addr string     override the control API address for 'sim create' only. By default it reuses the saved address if possible or chooses a localhost port from 8090 to 8189. Other commands use the saved address (default "http://localhost:8090")
  -i, --instance string         instance id (the literal event-ingress path segment; must match the deployed instance.id) (default "devicechain")
      --kube-context string     kube-context to read the superuser password from when none is given (default: the one the instance was bootstrapped on)
      --otp string              one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -s, --server string           instance host for platform API calls (default "localhost")
      --tls[=true|false]        use https/wss for platform endpoints
```

### SEE ALSO

* [dcctl sim](#dcctl-sim)	 - Create and drive DeviceChain simulations

## dcctl sim status {#dcctl-sim-status}

Show a running sim's lifecycle state

```
dcctl sim status <name> [flags]
```

### Examples

```
  dcctl sim status demo
  dcctl sim status harbor
```

### Options

```
  -h, --help[=true|false]   help for status
```

### Options inherited from parent commands

```
      --admin-email string      superuser identity that mints the scoped sim identity (default "superuser@devicechain.local")
      --admin-password string   superuser password (default: $DC_ADMIN_PASSWORD, else read from the instance's Secret on the cluster)
      --control-addr string     override the control API address for 'sim create' only. By default it reuses the saved address if possible or chooses a localhost port from 8090 to 8189. Other commands use the saved address (default "http://localhost:8090")
  -i, --instance string         instance id (the literal event-ingress path segment; must match the deployed instance.id) (default "devicechain")
      --kube-context string     kube-context to read the superuser password from when none is given (default: the one the instance was bootstrapped on)
      --otp string              one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -s, --server string           instance host for platform API calls (default "localhost")
      --tls[=true|false]        use https/wss for platform endpoints
```

### SEE ALSO

* [dcctl sim](#dcctl-sim)	 - Create and drive DeviceChain simulations

## dcctl sim stop {#dcctl-sim-stop}

Stop a running sim's emit loop (tenant + data are kept)

```
dcctl sim stop <name> [flags]
```

### Examples

```
  dcctl sim stop demo
  dcctl sim stop harbor
```

### Options

```
  -h, --help[=true|false]   help for stop
```

### Options inherited from parent commands

```
      --admin-email string      superuser identity that mints the scoped sim identity (default "superuser@devicechain.local")
      --admin-password string   superuser password (default: $DC_ADMIN_PASSWORD, else read from the instance's Secret on the cluster)
      --control-addr string     override the control API address for 'sim create' only. By default it reuses the saved address if possible or chooses a localhost port from 8090 to 8189. Other commands use the saved address (default "http://localhost:8090")
  -i, --instance string         instance id (the literal event-ingress path segment; must match the deployed instance.id) (default "devicechain")
      --kube-context string     kube-context to read the superuser password from when none is given (default: the one the instance was bootstrapped on)
      --otp string              one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -s, --server string           instance host for platform API calls (default "localhost")
      --tls[=true|false]        use https/wss for platform endpoints
```

### SEE ALSO

* [dcctl sim](#dcctl-sim)	 - Create and drive DeviceChain simulations

## dcctl sim windows {#dcctl-sim-windows}

Print the recorded episode windows (role, start, end)

```
dcctl sim windows <name> [flags]
```

### Examples

```
  dcctl sim windows tower
```

### Options

```
  -h, --help[=true|false]   help for windows
```

### Options inherited from parent commands

```
      --admin-email string      superuser identity that mints the scoped sim identity (default "superuser@devicechain.local")
      --admin-password string   superuser password (default: $DC_ADMIN_PASSWORD, else read from the instance's Secret on the cluster)
      --control-addr string     override the control API address for 'sim create' only. By default it reuses the saved address if possible or chooses a localhost port from 8090 to 8189. Other commands use the saved address (default "http://localhost:8090")
  -i, --instance string         instance id (the literal event-ingress path segment; must match the deployed instance.id) (default "devicechain")
      --kube-context string     kube-context to read the superuser password from when none is given (default: the one the instance was bootstrapped on)
      --otp string              one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
  -s, --server string           instance host for platform API calls (default "localhost")
      --tls[=true|false]        use https/wss for platform endpoints
```

### SEE ALSO

* [dcctl sim](#dcctl-sim)	 - Create and drive DeviceChain simulations

## dcctl tenant {#dcctl-tenant}

Manage tenants on an instance

### Options

```
      --email string        operator identity to authenticate as (required)
  -h, --help[=true|false]   help for tenant
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the operator identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl tenant create](#dcctl-tenant-create)	 - Create a tenant or resume a saved creation

## dcctl tenant create {#dcctl-tenant-create}

Create a tenant or resume a saved creation

### Synopsis

Create an enabled tenant with the given name and tier using an operator identity. dcctl saves the request locally before sending it. After a lost answer, use --resume with the same instance and email.

```
dcctl tenant create [flags]
```

### Examples

```
  dcctl tenant create --name "Acme Manufacturing" --tier silver --email ops@example.com --password '<password>'
  dcctl tenant create --resume --email ops@example.com --password '<password>'
```

### Options

```
  -h, --help[=true|false]     help for create
      --id string             explicit tenant ID (default: generate a UUIDv4)
      --name string           tenant display name (required for a new attempt)
  -o, --output string         output format: table or json (default "table")
      --resume[=true|false]   resend the saved attempt for this instance and operator
      --tier string           tenant tier token (required for a new attempt)
```

### Options inherited from parent commands

```
      --email string       operator identity to authenticate as (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the operator identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl tenant](#dcctl-tenant)	 - Manage tenants on an instance

## dcctl tenant-deletion {#dcctl-tenant-deletion}

Check whether a deleted tenant's data is established as erased

### Options

```
      --email string        identity to authenticate as (required)
  -h, --help[=true|false]   help for tenant-deletion
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl tenant-deletion status](#dcctl-tenant-deletion-status)	 - Report a tenant deletion's outcome; exit non-zero unless the data is erased

## dcctl tenant-deletion status {#dcctl-tenant-deletion-status}

Report a tenant deletion's outcome; exit non-zero unless the data is erased

### Synopsis

Report the outcome of a tenant deletion, and exit non-zero unless the tenant's data is
established as erased.

"Erased" is the platform's own claim, read from the deletion record: every storage system has
reported clean and has stayed clean for the settle window. It is not inferred here from an empty
list of blockers. It comes before the deletion completes. Completion also waits for the
quarantine period (12 hours by default). Use --wait --until complete for final confirmation.
The deleted tenant's token is permanently retired.

-o json prints the deletion record as JSON on stdout (progress and errors go to stderr); the
exit status is unchanged.

With --wait the command polls until the target is reached, and exits non-zero if --timeout passes
first. A tenant with no deletion record is an error, never a success.

A token can have multiple deletion records from before the upgrade. A tenant
that is being deleted is bound to its own deletion (its current epoch); a tenant that is not being
deleted is an error; and once the tenant is gone, the newest completed deletion of the token is
reported with its epoch printed. Pass --epoch to bind to one specific deletion regardless.

The erased claim is as of the latest pass and is withdrawn if data reappears; it is final only
when the deletion completes. The output shows when it was last verified.

This reads the operator plane and authenticates as an identity, not as a tenant.

```
dcctl tenant-deletion status <token> [flags]
```

### Examples

```
  dcctl tenant-deletion status acme --email ops@example.com --password '<password>'
  dcctl tenant-deletion status acme --wait --timeout 1h --email ops@example.com --password '<password>'
  dcctl tenant-deletion status acme --wait --timeout 13h --until complete -o json --email ops@example.com --password '<password>'
```

### Options

```
      --epoch string        bind to the deletion at exactly this epoch (RFC 3339, as printed by this command)
  -h, --help[=true|false]   help for status
      --interval duration   how often --wait polls (default 10s)
  -o, --output string       output format: table or json (default "table")
      --timeout duration    how long --wait polls before giving up (default 30m0s)
      --until string        required result: erased (data established as gone) or complete (erasure finalized) (default "erased")
      --wait[=true|false]   poll until the target is reached
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl tenant-deletion](#dcctl-tenant-deletion)	 - Check whether a deleted tenant's data is established as erased

## dcctl test {#dcctl-test}

Run rule unit tests against a tenant's detection rules

### Synopsis

Run rule unit tests: check what a tenant's detection rules would do over events you describe,
without waiting for them to happen and without touching live traffic.

\<path> is a directory, searched for *.test.yaml files, or one test file. Each test file runs a
scenario (scenario.yaml in the same directory unless the file names another) and checks the
result against its expect blocks. A scenario says what happens: devices, the readings each
reports (a constant, a bounded random walk, a step schedule, or a recorded CSV or NDJSON series),
and the faults delivery suffers (a gap, duplicates, reordering, an offline window), all from a
seed, so a failing run fails the same way every time. A test file says what should follow:
which alarms are raised or cleared, within what time, which never are, and which side effect
(a command, a webhook, a published message) is requested.

The platform evaluates the rules, not dcctl: the same detection engine and the same REACT
rendering that run them in production, in event time, over exactly the events the scenario
generates. A rule that waits seven days is tested by advancing seven days, which takes
milliseconds. Nothing is executed: an intent in the result is what a rule ASKS for. No alarm is
raised, no command sent, no request made, and live detection is not touched.

The scenario evaluates the profile's PUBLISHED rules, or a DRAFT given as a rule definition or a
canvas graph file, so a rule can be tested before it is published.

The result is a report on standard output, optionally JUnit XML (--junit) for CI, and an exit
status:

```
  0  every expectation held
  1  an expectation was judged and did not hold
  2  something could not be judged: a file did not load, the platform refused the evaluation,
     sign-in or the network failed, or an expectation was inconclusive (it names a rule that
     was not evaluated, or it claims an absence or a count on a partial result)
```

A directory with no test file is an error, because a run that checks nothing must not pass. An
expectation about a rule the evaluation did not run is an error, never a pass. When the platform
is busy, dcctl waits and retries a few times before reporting it.

Rule testing is covered by the versioning policy from v1.10; the scenario and test file formats
keep the version devicechain.io/ruletest/v1alpha1.

The server authorizes the evaluation as the identity you sign in with (device:read). The password
may be given in the DCCTL_PASSWORD environment variable instead of --password, which keeps it out
of the shell history and the process list.

```
dcctl test <path> [flags]
```

### Examples

```
  dcctl test ./tests --tenant acme --email you@example.com --password '<password>'
  # the password from the environment, and a JUnit report for CI
  DCCTL_PASSWORD='<password>' dcctl test ./tests/low-battery.test.yaml --tenant acme --email you@example.com --junit results.xml
  dcctl test ./tests --tenant acme --email you@example.com --password '<password>' --server dc.example.com --tls
```

### Options

```
      --email string        identity to authenticate as; it must be a member of the tenant (required)
  -h, --help[=true|false]   help for test
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --junit string        also write the results as JUnit XML to this file
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required unless DCCTL_PASSWORD is set)
  -s, --server string       instance host for platform API calls (default "localhost")
  -t, --tenant string       tenant whose rules are tested (required)
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl upgrade {#dcctl-upgrade}

Move a live instance onto a released version

### Synopsis

Upgrades an existing instance: its message broker and event store, applied
from this release's OpenTofu configuration; the configuration document its
services read; and the Helm release that runs them.

Para una instancia nueva, usa `dcctl install` y `dcctl bootstrap` o su interfaz de terminal.
Guía de instalación: https://docs.devicechain.io/deployment/bootstrap

Si ya instalaste la instancia directamente con Helm, sigue el procedimiento de actualización para instalaciones existentes de Helm:
https://docs.devicechain.io/deployment/releases-and-upgrades#chart-only-upgrade

A DeviceChain release is one version across the service images, the Helm chart,
the operator and dcctl — but this command moves ONE INSTANCE, not the cluster.
The operator and its CRDs are cluster-scoped: there is one copy, shared by every
instance on the cluster. Moving them is 'dcctl install', so that a cluster-wide
change happens when somebody asks for one, rather than as a side effect of
upgrading whichever instance came first.

So an upgrade is two commands, in this order:

```
  dcctl install <provider> --version <tag>     # once, moves the cluster
  dcctl upgrade <provider> <instance> --version <tag>   # per instance
```

This command checks the cluster's operator and never moves it. It REFUSES when the
cluster has no operator, or has one identifiably from another release, naming the
install command that fixes it. An operator installed by hand carries no identity,
and dcctl cannot tell that apart from one an older dcctl overwrote, so that one check
lets it through with a note rather than refusing; the install check below still applies.

It also REFUSES, before anything is written, when the cluster-level install is older than
this dcctl, or cannot be shown to be current for it: the operator's definitions can stay
the same across a release while its controller changes, so the check reads the install
record in the cluster, which names the dcctl that last finished 'dcctl install'. A
cluster with no usable record (an install that never finished, or never ran) is refused
until 'dcctl install' has run. A re-run at the same version satisfies this install check,
as does a cluster installed by a newer dcctl; the instance version checks below still apply.
A dcctl built from source is not compared against the install record. From
this release, a flag-less upgrade with a newer patch dcctl needs 'dcctl install' first.

An explicit release tag for '--version' must match this dcctl's own release.
The same holds for 'dcctl install --version'. An OLDER release is refused. This dcctl would
plan its own release's chart and infrastructure configuration around images that have never
seen them. There is no downgrade (see
https://docs.devicechain.io/deployment/versioning-policy#upgrade-paths). An upgrade to
a release older than the one the instance is declared at is refused, whichever dcctl
runs it. A NEWER release is refused too, and installing it with
this dcctl would not help, because the install record names the dcctl that ran the
install, not the --version it was given: get the dcctl of the newer release, run
'dcctl install' with it, then upgrade. A release tag (v1.4.0, v1.4.0-rc.1) is that
release on any registry, a mirror included, so these checks apply to it there too; any
other tag on a registry of your own (--registry), such as a local build's, skips
the release comparison. A v2 dcctl still requires its own published version and registry.
If the instance declares an older version, pass --version with this dcctl's release.

A flag-less upgrade is refused when the instance is declared at a release newer than this
dcctl, and when it would replace images pinned by digest with tags. This happens when
the instance's release pins images of a release other than the declared one (an upgrade
that did not finish), or its broker is pinned and the instance's release is missing.
Images pinned to the declared release itself are kept. To repair an older pinned release
without changing versions, use that release's dcctl.

The upgrade reads back and keeps the database passwords, the broker's authority and
per-service logins, the cross-service secret and the secret-store root key.
A version change here cannot become a credential change for any of them.

The upgrade can replace the broker's certificate and private key. It can create missing
credentials that areas use to obtain service tokens. When MQTT 5 Preview is active, it can
create missing Preview logins. On older instances the first upgrade mints the device
authentication callout's encryption key, the login of the broker's identity account
and the per-service broker logins, once each.

Aunque MQTT 5 Preview esté desactivado, `dcctl upgrade` comprueba la configuración del broker, los Secrets, el historial de Helm y las cargas de trabajo para determinar el estado de Preview. Si falla una lectura necesaria, la actualización se detiene antes de aplicar cambios. Restablece el acceso al recurso indicado en el error y vuelve a intentarlo.

The upgrade removes credentials you explicitly withdraw. It also retires the shared
message broker login of an instance upgraded from a release that had one. The upgrade
that gives every area a login of its own keeps the shared one, so pods that have not
restarted yet stay connected. Run the upgrade once more. When every area already runs
its own login, it drops the shared login from the broker and from the instance
configuration. The closing summary says which phase ran. A new instance never has the
shared login. Once it is gone, rolling back across this release is not supported.
Run the newer upgrade again.

It does not change an instance's shape. The profile, topology and functional
areas come from the instance's own declaration, which is what 'dcctl bootstrap'
recorded. Use it to move versions, not to reconfigure.

The fail-closed MQTT acknowledgement is the other: '--mqtt-fail-closed' (or
'--mqtt-fail-closed=false') sets it on a live instance, and the declaration records the
choice. A plain upgrade with no flag keeps whatever was recorded, so an instance built
with it stays on, and one told off stays off.

The instance is served by a Gateway and HTTPRoutes (Traefik). This release's chart renders no
Ingress objects for ingress-nginx. If the instance still has them and lacks a Gateway, the
upgrade refuses before applying anything. Follow the steps it prints with a v1.18 dcctl.
'--ingress-controller nginx' was removed for the same reason. 'gateway' and 'auto' remain.
Move DNS to Traefik before using '--drop-legacy-ingress' (DEPRECATED) to drop the instance's
Ingress objects. A DNS warning does not stop removal. The Gateway must serve the host and
any required certificate must be Ready. Once every instance has moved, run
'dcctl install --remove-legacy-ingress' (also DEPRECATED) to remove DeviceChain's ingress-nginx.
Other Ingress objects it serves block removal except ACME solvers and cluster-managed Grafana.
Any required Gateway certificates must be usable.

LwM2M identities ('--lwm2m-identities \<file>') are kept the same way. The pre-shared keys are not in the Helm
release: dcctl writes them into a Secret of its own, dci-\<instance>-lwm2m-identities, which the upgrade leaves
alone, and '--withdraw-lwm2m-identities' removes both. An instance built before the keys moved out of the release is
migrated by its first upgrade: the keys are copied into the new Secret before the release changes, and Helm then
removes the chart-rendered one. Helm's earlier revisions still hold the old values, so rotate the keys afterwards
(give '--lwm2m-identities' with new keys) if those revisions matter to you.

A Sparkplug source ('--sparkplug-source \<file>') is carried the same way as the tuning below: the
sources stay on the instance through every later upgrade, and a run given the file again replaces
them. The broker password is not in the Helm release: dcctl writes it into a Secret of its own,
which the upgrade leaves alone, and '--withdraw-sparkplug-sources' removes both. The area must already be enabled
('dcctl enable-area ... sparkplug-ingest'); a bootstrap with the flag enables it.

Operator tuning is the exception, and it is carried: a values overlay given to
'dcctl bootstrap --values' or to this command is recorded on the instance and applied
again by every later upgrade. '--values \<file>' replaces the recorded overlay,
'--reset-values' removes it, and --dry-run prints what would change in it.

The broker and event store are applied from this machine's OpenTofu state for the
instance, in ~/.devicechain/instances/\<instance>/, so the upgrade needs 'tofu' on
PATH and runs where the instance was bootstrapped. It plans first, prints what
changes, and REFUSES to apply if this machine has no state for the instance or the plan
would delete or replace a managed resource other than a terraform_data check.
It also REFUSES to shorten the event store's recovery window or drop an analytics
reader unless you declare the change in a setting the upgrade uses. Volume sizes are kept.
NATS servers restart one at a time under --ha. Without it the single server restarts
and the broker is unavailable meanwhile. The upgrade waits for both to be healthy before it moves
the services. Set OpenTofu values in terraform.tfvars or *.auto.tfvars beside the state
(~/.devicechain/instances/\<instance>/infra/instance/). You can also use their .json
forms or TF_VAR_\<name> environment variables. Values dcctl passes with -var take priority.
The event store has flags for WAL and checkpoint timing. An upgrade derives
max_wal_size as a fifth of the event store volume (up from Postgres's 1 GiB on an existing
store), says so when it rises, and warns when the volume has less free space than that.
'--event-store-max-wal-mib 1024' keeps the previous allowance, and
'--event-store-checkpoint-timeout' sets the checkpoint cadence; later upgrades keep both.
--skip-infrastructure skips the OpenTofu apply for the broker and event store and says so.
Renewing the broker certificate can still restart the broker. If MQTT is exposed, omit
this flag or close the exposure first with --mqtt-exposure none.

```
  # From v2.0.0, use v2.1.0 dcctl and its published registry
  # Run 'dcctl install local' with the cluster's settings, then preview the plan
  dcctl upgrade local devicechain --version v2.1.0 --dry-run

  # Move the instance onto the published release
  dcctl upgrade local devicechain --version v2.1.0

  # With MQTT closed, skip the broker and event store apply (the broker may still restart)
  dcctl upgrade local devicechain --version v2.1.0 --skip-infrastructure

  # Tune the instance; later upgrades keep applying it without --values
  dcctl upgrade local devicechain --values tuning.yaml

  # Keep the event store's previous 1 GiB WAL allowance (a nearly full volume)
  dcctl upgrade local devicechain --event-store-max-wal-mib 1024

  # Connect a Sparkplug broker (the file is kept: later upgrades carry it)
  dcctl upgrade local devicechain --sparkplug-source sources.yaml

  # Turn the fail-closed MQTT acknowledgement on (kept by later upgrades), or back off
  dcctl upgrade local devicechain --mqtt-fail-closed
  dcctl upgrade local devicechain --mqtt-fail-closed=false
```

```
dcctl upgrade <provider> <instance> [flags]
```

### Examples

```
  dcctl upgrade local my-instance --dry-run
  dcctl upgrade local my-instance
  # name the cluster explicitly; it must be the one recorded at bootstrap
  dcctl upgrade local prod --kube-context prod
```

### Options

```
      --accept-major-pause[=true|false]           accept the planned service pause when upgrading from v1.18 to v2.0
      --alert-config string                       use this Alertmanager configuration file as it is, for receivers beyond webhook and email (Slack, PagerDuty, OpsGenie, Teams...). It replaces what --alert-webhook and --alert-email would build, so route the Watchdog alert inside it; dcctl checks that it parses and that every route names a receiver it defines
      --alert-email strings                       send alerts to this address (repeatable). Needs --alert-smtp-host and --alert-smtp-from
      --alert-smtp-from string                    sender address for --alert-email
      --alert-smtp-host string                    SMTP server for --alert-email, as host:port (for example smtp.example.com:587)
      --alert-smtp-password-file string           read the SMTP password from this file, so it never appears in the process list or shell history
      --alert-smtp-user string                    SMTP user for --alert-email. Needs --alert-smtp-password-file
      --alert-watchdog-webhook string             send the always-firing Watchdog alert to this URL, every minute, so a dead-man's-switch service (Healthchecks, Dead Man's Snitch, Cronitor) tells you when the alerting pipeline itself goes silent. Without it a broken Alertmanager looks exactly like a healthy, quiet cluster
      --alert-webhook string                      send alerts to this webhook URL (Alertmanager's webhook format, which Slack-compatible relays, PagerDuty, Opsgenie and most incident tools accept). Every alert the platform raises is dropped without a receiver. The URL is a credential and is kept in a Secret, never in the infrastructure state. Naming any --alert-* flag restates ALL the routing
      --allow-envelope-downgrade[=true|false]     move to a release below the first one that reads event envelopes even though the streams may still hold one: a service on such a release dead-letters an envelope and the events in it are lost to that service
      --allow-skipped-minor[=true|false]          UNSUPPORTED: move more than one minor release ahead of the version the instance's workloads run. Skipping a minor is untested, and this never disables a protection the database enforces
      --broker-max-connections int                cap the platform broker's simultaneous client connections (nats-server max_connections), devices and platform clients alike. It bounds a connection flood against the MQTT port when that is exposed (--mqtt-exposure): every connection costs a TLS handshake and, for a device, an authentication round trip. Size it above your fleet with headroom for a reconnect storm; devices past it are refused. 0 returns to the server's own limit, which is also what an instance that never set it has. Recorded on the instance and kept by 'dcctl upgrade' when the flag is omitted
      --clear-alert-routing[=true|false]          remove the alert routing: alerts go back to no receiver and the instance reports ALERTS NOT ROUTED
      --dev-allow-egress strings                  DEVELOPMENT ONLY, local clusters only (kind, minikube, k3d, docker-desktop, rancher-desktop): let tenant webhooks and connectors reach these private destinations (IP addresses or CIDRs, repeatable or comma-separated), for example a service on your own machine or LAN. Recorded on the instance so every upgrade keeps it, shown by 'dcctl instances', and logged as a warning by every service that uses it. The cloud metadata addresses, loopback, link-local and multicast stay blocked whatever you list. 'none' removes it. Refused on any other cluster
      --drop-legacy-ingress[=true|false]          drop the instance's Ingress objects after you move DNS to Traefik. A DNS warning does not block removal. The Gateway must serve the host and any required certificate must be Ready. Run this before 'dcctl install --remove-legacy-ingress' (DEPRECATED: kept so a cutover off ingress-nginx can be finished; it may be removed in a later major)
      --dry-run[=true|false]                      print what would happen without changing anything
      --escrow-file string                        where this instance's root-key escrow artifact lives (default ~/.devicechain/escrow/<instance>-rootkey.escrow). The upgrade checks it still protects the key the instance is running on
      --escrow-passphrase-file string             read the escrow passphrase from this file (or $DCCTL_ESCROW_PASSPHRASE). Needed to write a missing escrow or open an existing one; without it, only the cleartext header is checked
      --event-store-checkpoint-timeout string     set the event store's checkpoint_timeout, a Postgres time such as 15min (between 30s and 1d; default 15min). An empty value returns to the default. Applied now and kept by later upgrades when the flag is omitted (recorded beside the instance's infrastructure state on this machine). Reload-only: the event store does not restart
      --event-store-max-wal-mib int               set the event store's max_wal_size, in MiB (at least 64). An upgrade derives it as a fifth of the event store volume, never below 1024, so a store close to full can keep the previous allowance with 1024. 0 returns to the derived value. Applied now and kept by later upgrades when the flag is omitted (recorded beside the instance's infrastructure state on this machine). Reload-only: the event store does not restart
      --failed-event-replay[=true|false]          let members with device:write on the whole tenant replay failed events (Preview). Off by default. Switching it on or off stops device-management and event-management together: devices keep sending and their messages wait, but Console calls to these services and new device sign-ins fail for about 1 to 2 minutes. Only events that fail after the switch can be replayed. =false turns it off. Recorded on the instance and kept by upgrade when omitted
  -h, --help[=true|false]                         help for upgrade
      --ingress-controller string                 which front end serves the instance's host: gateway (a Gateway API Gateway and HTTPRoutes, served by Traefik) or auto, which also selects gateway. nginx was removed in v2.0: this release's chart renders no Ingress objects for ingress-nginx, and the flag refuses it, naming gateway as its replacement
      --kube-context string                       kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)
      --lwm2m-identities string                   path to a JSON file of LwM2M DTLS credentials to provision: [{identity, psk(base64) or certificateSha256(hex), tenant, externalId, deviceTypeToken, autoRegister}]. The identities bind each credential to lwm2m-ingest; the pre-shared keys are written by dcctl into a Secret of its own, dci-<instance>-lwm2m-identities, OUTSIDE the Helm release: the release records only the Secret's name and a version stamp, never a key. The identities are kept by every later upgrade, and a run given the file again replaces them and rewrites the Secret (a rotation). Implies --enable-area lwm2m-ingest on a bootstrap (on an upgrade the area must already run). Validated up front (short PSK / missing tenancy fails before any cluster). A bootstrap over an instance that has identities, given none, is refused unless --withdraw-lwm2m-identities is given
      --mqtt-device-uplinks[=true|false]          let a device publish its own payload to its raw-payload MQTT topic for the decoder on its device type's profile (infrastructure.nats.mqttDeviceUplinks). Off by default; turn it on only after every event-sources and device-management replica runs a release that knows the topic, in an upgrade of its own. =false turns it off; a connected device keeps its grant until it reconnects or its session token expires. Recorded on the instance and kept by upgrade when omitted
      --mqtt-exposure string                      how devices OUTSIDE the cluster reach the MQTT broker: gateway (a TLSRoute in Passthrough mode on the instance's Gateway, TCP 8883, routed by SNI; needs 'dcctl install local --mqtt-gateway' once for the cluster), loadbalancer (a LoadBalancer Service for 8883 straight to the broker, for a cluster without Gateway API) or none (turns it off). Off by default. An upgrade keeps the recorded mode if you omit this flag. The broker terminates TLS itself and plaintext MQTT is never exposed. For gateway or loadbalancer, set --mqtt-host unless 'dcctl upgrade' can reuse the recorded host. Omit --mqtt-host with none
      --mqtt-fail-closed[=true|false]             make a QoS 1 PUBACK from the MQTT gateway mean the platform holds the message (infrastructure.nats.mqttFailClosed). The trade: a QoS 1 publish is REFUSED (no PUBACK, connection closed, the device resends) while the broker's MQTT message store has no leader, instead of being acknowledged and possibly lost, and the ingest ceiling is lower, so size the instance below it. It covers QoS 1 only, and its guarantee is stated for a replicated broker (a cluster installed with --ha). --mqtt-fail-closed=false turns it off again. Fixed configuration, recorded on the instance and kept by 'dcctl upgrade' when the flag is omitted; not giving the flag leaves the platform default
      --mqtt-host string                          the DNS name devices dial for --mqtt-exposure (for example mqtt.example.com): the Gateway routes by it and it is added to the broker's certificate. One per instance. Point its DNS at the ingress controller's address (gateway) or the <broker>-mqtt-lb Service's (loadbalancer)
      --mqtt-websocket[=true|false]               ofrece MQTT por WebSocket en wss://HOST/mqtt (vista previa). Requiere una puerta de enlace HTTPS y un nombre DNS completo. Desactivado de forma predeterminada. Omite la opción para conservar la elección guardada o usa =false para desactivarla. Los cambios requieren actualizar la infraestructura
      --registry string                           image registry to pull from (default: the instance's declared registry)
      --reset-values[=true|false]                 remove the tuning overlay recorded on the instance: it returns to the values dcctl computes. Cannot be combined with --values
      --skip-infrastructure[=true|false]          skip the broker and event store OpenTofu apply (refused while MQTT is exposed)
      --sparkplug-source string                   path to a YAML or JSON file of Sparkplug sources to connect: a list of {tenant, hostId, broker{url, username, password | passwordFile | passwordSecretRef{name, key}}, groups, deviceTypeToken, autoRegister, commands{enabled, hostRole, writableMetrics, ...}}. Each source is one Host Application connection out to a customer broker, bound to one tenant. The broker password is written by dcctl into a Secret of its own, dci-<instance>-sparkplug-broker, OUTSIDE the Helm release: the release records only the Secret's name and a salted digest, never the password (or name a Secret you manage yourself with passwordSecretRef, which dcctl neither reads nor writes). The sources are kept by every later upgrade. Implies --enable-area sparkplug-ingest on a bootstrap (on an upgrade the area must already run). Validated up front. A bootstrap over an instance that has sources, given none, is refused unless --withdraw-sparkplug-sources is given
      --trusted-proxies strings                   CIDR ranges of the proxies whose X-Forwarded-For the services believe (infrastructure.http.trustedProxies); repeat or comma-separate. Default: the cluster's pod range, read from its nodes, which is where the ingress controller runs; add a fronting load balancer's ranges when there is one. It is recorded on the instance and kept by every upgrade; "auto" returns to deriving it from the cluster
      --values stringArray                        a YAML file of operator tuning (replica counts, resources, an area's own configuration), merged over the values dcctl computes (repeatable; later files win). The overlay is recorded on the instance, so 'dcctl upgrade' keeps applying it; on upgrade, --values REPLACES the recorded overlay. Only tunable values are accepted: a key dcctl owns (images, credentials, endpoints, ingress host and TLS, the area set) is refused, naming it, before anything changes
      --version string                            target version (default: the instance's declared version). A v2 build requires its own release tag
      --withdraw-lwm2m-identities[=true|false]    remove the instance's LwM2M identities and the Secret holding their pre-shared keys. Not combinable with --lwm2m-identities
      --withdraw-sparkplug-sources[=true|false]   remove the instance's Sparkplug sources and the Secret holding their broker passwords. Not combinable with --sparkplug-source
  -y, --yes[=true|false]                          accepted for scripts shared with install and bootstrap. The planned pause still prompts unless you use --accept-major-pause or --dry-run
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

## dcctl usage {#dcctl-usage}

Work with tenant event usage

### Options

```
      --email string        identity to authenticate as (required)
  -h, --help[=true|false]   help for usage
  -i, --instance string     instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string          one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string     password for the identity (required)
  -s, --server string       instance host for platform API calls (default "localhost")
      --tls[=true|false]    use https for platform endpoints
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI
* [dcctl usage export](#dcctl-usage-export)	 - Exportar el uso diario de eventos por tenant en CSV o JSON

## dcctl usage export {#dcctl-usage-export}

Exportar el uso diario de eventos por tenant en CSV o JSON

### Synopsis

Exporta una fila por tenant y por día natural en UTC. El intervalo incluye ambas fechas y admite hasta 366 días. `--from` debe ser igual o posterior a `1970-01-01`. La lista predeterminada incluye todos los tenants registrados, incluso los deshabilitados. Usa `--tenant` para seleccionar un token exacto. El nivel es el que tiene asignado el tenant al leer la lista. Una fila con `complete=true` tiene cerrados los 24 agregados horarios de eventos. Los eventos almacenados después de que se cierre su agregado horario quedan fuera del recuento. Por eso, el resultado puede omitir esos eventos incluso si `complete=true`.

Usa `--include-admissions ai,connectors` (versión preliminar) para añadir los recuentos diarios y su calidad. Selecciona `ai` para las llamadas de inferencia admitidas o `connectors` para los intentos de envío de los conectores. Los recuentos se agrupan por fecha de registro en UTC y siempre indican un límite inferior (`LOWER_BOUND`), incluso si son cero o los eventos están completos. Cada servicio seleccionado requiere `usage:read` y debe devolver todos los días solicitados.

Usa `--include-dimensions` cuando todos los pods en servicio estén actualizados para añadir `registeredDevices` y `commandsAccepted` después de las columnas de admisiones, si las hay. Un campo CSV vacío o un `null` en JSON indica que el origen no tiene una cifra sellada para ese día. Cada dimensión tiene su propia cobertura, y `complete=true` no se refiere a ellas.

La identidad del operador necesita `tenant:read` en `user-management` y `usage:read` en `event-management`. La exportación se publica tras verificar todos los tenants y días seleccionados. Si la purga de algún tenant seleccionado comienza antes o durante la recopilación, la exportación falla. En caso de error, el comando termina con estado 1 y conserva cualquier archivo de salida existente. Si falla la verificación, stdout queda vacío. Si falla la escritura en stdout, puedes recibir una exportación parcial. Exporta el historial de facturación antes de purgar un tenant. La purga borra los datos de uso y elimina al tenant del registro.

```
dcctl usage export [flags]
```

### Examples

```
  dcctl usage export --from 2026-11-01 --to 2026-11-30 --email ops@example.com --password '<password>'
  dcctl usage export --tenant acme --from 2026-11-01 --to 2026-11-30 --format json --output usage.json --email ops@example.com --password '<password>'
```

### Options

```
      --format string                     output format (csv or json) (default "csv")
      --from string                       first day, YYYY-MM-DD UTC (required)
  -h, --help[=true|false]                 help for export
      --include-admissions stringArray    añade ai, connectors o ambos (versión preliminar, separados por comas o repitiendo la opción)
      --include-dimensions[=true|false]   añade los dispositivos registrados y los comandos aceptados
  -o, --output string                     output file path, or - for stdout (default "-")
      --tenant string                     exact tenant token (omit to export all tenants)
      --to string                         last day, YYYY-MM-DD UTC (required)
```

### Options inherited from parent commands

```
      --email string       identity to authenticate as (required)
  -i, --instance string    instance id: when --server is not given, the host (and TLS setting, unless --tls is given) the instance was declared with is used, read from its declaration on the cluster
      --otp string         one-time code (or a recovery code) for an account with two-factor authentication; used for the first sign-in only. A terminal is prompted instead when none is given
      --password string    password for the identity (required)
  -s, --server string      instance host for platform API calls (default "localhost")
      --tls[=true|false]   use https for platform endpoints
```

### SEE ALSO

* [dcctl usage](#dcctl-usage)	 - Work with tenant event usage

## dcctl version {#dcctl-version}

Get version info

### Synopsis

Gets build information for the CLI: version, source commit, build date,
and the container image tag this binary deploys by default.

A dcctl built outside the makefile carries no build stamps; the fields it cannot
know are reported as unknown rather than guessed.

En una compilación publicada, la línea `manifest:` muestra el resumen criptográfico de la lista de artefactos de la versión y el número de imágenes. Una compilación sin los metadatos de publicación muestra `none (not a release build)`.

```
dcctl version [flags]
```

### Options

```
  -h, --help[=true|false]    help for version
      --short[=true|false]   print just the version string (for scripts)
```

### SEE ALSO

* [dcctl](#dcctl)	 - DeviceChain CLI

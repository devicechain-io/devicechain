# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0


# NATS: messaging + MQTT ingress + JetStream KV (ADR-003/006/007).
module "nats" {
  source = "../modules/nats"

  namespace                = var.instance_namespace
  chart_version            = var.nats_chart_version
  server_image_repository  = var.nats_server_image_repository
  server_image_tag         = var.nats_server_image_tag
  server_image_digest      = var.nats_server_image_digest
  jetstream_storage_class  = var.nats_jetstream_storage_class
  jetstream_storage        = var.nats_jetstream_storage
  jetstream_max_file_store = var.nats_jetstream_max_file_store
  ha                       = var.ha
  cluster_replicas         = var.nats_cluster_replicas
  shard_groups             = var.nats_shard_groups
  enable_prom_exporter     = var.nats_prom_exporter
  enable_tls               = var.nats_enable_tls
  ca_cert_pem              = var.nats_ca_cert_pem
  reject_qos2_publish      = var.nats_mqtt_reject_qos2_publish
  enable_auth              = var.nats_enable_auth
  callout_issuer_public    = var.nats_callout_issuer_public
  callout_xkey_public      = var.nats_callout_xkey_public
  service_password_bcrypt  = var.nats_service_password_bcrypt
  sys_password_bcrypt      = var.nats_sys_password_bcrypt
  observer_password_bcrypt = var.nats_observer_password_bcrypt
  identity_password_bcrypt = var.nats_identity_password_bcrypt
  login_password_bcrypts   = var.nats_login_password_bcrypts
  service_users            = var.nats_service_users
  mqtt5_preview            = var.nats_mqtt5_preview
  mqtt_node_port           = var.nats_mqtt_node_port
  mqtt_websocket           = var.nats_mqtt_websocket
  mqtt_websocket_origin    = var.nats_mqtt_websocket_origin
  traefik_namespace        = var.traefik_namespace
  mqtt_capable_users       = var.nats_mqtt_capable_users
  max_connections          = var.nats_max_connections
  max_payload              = var.nats_max_payload
  cpu_request              = var.nats_cpu_request
  memory_request           = var.nats_memory_request
  memory_limit             = var.nats_memory_limit
  route_compression        = var.nats_route_compression
  profiling_port           = var.nats_profiling_port
  profiling_block_rate     = var.nats_profiling_block_rate

  # 🔑 NO depends_on ON THE NAMESPACE, BECAUSE THIS ROOT NO LONGER OWNS IT. The
  # namespace is a cluster prerequisite now — created by the cluster root, and by
  # dcctl before either apply, because the credentials these workloads are built
  # from are Secrets that have to be written into it first. An ordering edge to a
  # resource in another root is not expressible, and faking one with a data source
  # would only turn a missing namespace into a slightly earlier error than the
  # apply already gives.
}

# 🔴 THE CUTOVER GUARD. Read this before touching anything below it.
#
# A2.3 replaced the relational store's StatefulSet with a CloudNativePG Cluster,
# and A2.4 did the same to the event store. On a FRESH cluster that is
# unremarkable. On an EXISTING one it is a silent data-abandonment bug, and the
# reason is a Terraform behaviour that is easy to get exactly backwards:
#
#   `lifecycle { prevent_destroy = true }` protects a resource that is STILL IN
#   THE CONFIGURATION. Delete the module block and the resource becomes an
#   ORPHAN in state — and orphans are destroyed WITHOUT consulting a lifecycle
#   block, because there is no longer a lifecycle block to consult.
#
# Measured against a copy of a real state file: the plan succeeds, exit 0, and
# the StatefulSet is marked for destruction. The guard that exists precisely to
# stop this does not fire.
#
# What the operator would then get is the worst shape available: the StatefulSet
# and its Service are destroyed, the PVC survives (its retention policy is
# Retain, and it was never in Terraform state anyway because the StatefulSet's
# volumeClaimTemplate created it), and a brand-new EMPTY Cluster takes over the
# same hostname. The instance comes up green with the data gone from the running
# system while still sitting on a detached volume. Nothing reports a problem.
#
# There is no in-place upgrade to offer instead: a StatefulSet's PGDATA cannot
# be adopted by CloudNativePG. The migration is a dump and restore, or — pre-GA,
# and for local instances, usually the right answer — a rebuild.
#
# So this refuses, at PLAN time, before the destroy can be planned. It covers
# `tofu apply` run directly as well as `dcctl bootstrap`, which is why it lives
# here rather than only in the CLI.
#
# It is written PER-STORE rather than once, and that is deliberate: this guard is
# the thing a future storage move is most likely to forget, precisely because the
# version that forgets it still applies cleanly and still comes up green. Adding
# a store here is one map entry, and an absent entry is visible in a way a
# missing copy of a 40-line block is not.
locals {
  # The event-store connections the platform keeps after every analytics reader has
  # taken its limit: one event-management pod's pool, doubled for a rollout
  # (timescale_analytics_reserved_connections), per pod. Multiplied rather than "plus
  # one pool per extra pod" because a two-pod RollingUpdate can hold four pools at
  # once: the Deployment creates the next new pod while an old one is still
  # terminating, and that one closes its pool only at teardown. At one replica it is
  # the variable unchanged. Read by the event store (reserved_application_connections
  # below) and by timescale_analytics_readers' plan-time check, so both count the same
  # number.
  event_store_reserved_connections = var.timescale_analytics_reserved_connections * var.event_management_replicas

  # Each pre-CloudNativePG StatefulSet this configuration replaces, keyed by the
  # store it belonged to. `dump` is the recovery recipe quoted back at whoever
  # trips the guard.
  #
  # 🔑 ONE ENTRY, WHERE THE PRE-SPLIT ROOT HAD TWO. The relational store's entry
  # moved to the cluster root with the store itself; this root replaces only the
  # event store, so guarding the other one from here would refuse an instance for
  # the state of a database it no longer owns.
  legacy_db_statefulsets = {
    tsdb = {
      statefulset = "dc-timescaledb-single"
      store       = "event-database"
      holds       = "all recorded device event history"
      allow       = var.allow_legacy_tsdb_removal
      allow_var   = "allow_legacy_tsdb_removal"
      dump        = "pg_dumpall -U <user> > events.sql   # NOT pg_dump: every service CREATEs its own database, so this store holds one per instance"
    }
  }

  # 🔴 THIS IS NOT `enable_database_backups && enable_cnpg`, AND THE DIFFERENCE IS
  # A SILENTLY UNBACKED-UP EVENT STORE.
  #
  # Before the split one root both installed the operator and created the stores,
  # so ANDing the two was right: asking for backups without the plugin that
  # performs them is a contradiction, and deriving it once stopped the halves
  # drifting apart.
  #
  # After the split the operator belongs to the CLUSTER root, so this root always
  # runs in the mode `enable_cnpg = false` describes — "the cluster already runs
  # CNPG". MEASURED: with enable_database_backups = true and enable_cnpg = false
  # the old conjunction evaluates FALSE, which drops the ObjectStore, the
  # ScheduledBackup and every archive setting on the Cluster. The operator asks
  # for backups and gets none, and nothing fails.
  #
  # So the flag now means what it says, and the question the conjunction was
  # really asking — IS THE PLUGIN ACTUALLY HERE? — is asked of the cluster instead,
  # by backup_prerequisite_guard below. A belief about another root was never
  # evidence about it.
  backups_on = var.enable_database_backups

  # The archive target, SUPPLIED rather than derived. The object store lives in the
  # cluster root now, so its endpoint and the key names inside its Secret are not
  # readable from here — they are outputs of that root, threaded through by dcctl
  # (or by hand, from `tofu output -raw <name>`, for someone applying the two roots
  # directly; for example, `tofu output -raw backup_endpoint_url`).
  #
  # 🔑 The key names are supplied too, not assumed. They differ by destination —
  # an in-cluster MinIO names them MINIO_ROOT_USER/MINIO_ROOT_PASSWORD and an
  # external store ACCESS_KEY_ID/SECRET_ACCESS_KEY — and this root deliberately
  # does not know which kind it was pointed at. That is the whole benefit of taking
  # them as values: `backup_destination` is the cluster root's question now, and a
  # copy of it here could disagree with the store that actually exists.
  tsdb_backup = local.backups_on ? {
    bucket                = var.backup_bucket_tsdb
    endpoint_url          = var.backup_endpoint_url
    credentials_secret    = var.backup_credentials_secret
    access_key_id_key     = var.backup_access_key_id_key
    secret_access_key_key = var.backup_secret_access_key_key
    schedule              = var.backup_schedule
    snapshot_class        = var.backup_snapshot_class
    object_store_schedule = var.backup_object_store_schedule
    retention_policy      = var.backup_retention_tsdb
    server_name           = var.backup_server_name_tsdb

    # 🔴 Four parallel WAL uploads for the event store against the relational
    # store's two, and this asymmetry is the same judgement that gave the two
    # stores different durability settings. This one takes device telemetry at
    # ingest rates, so it generates WAL far faster; an archiver that cannot keep
    # up does not drop segments, it leaves them on the database's own volume
    # until that volume fills and Postgres stops. On GKE at up to 6,800 events/s
    # offered, the store reported no failed archives at 4 in any logged run.
    # More parallelism does not cut the archiver's CPU: every segment is its own
    # archiver process either way.
    wal_max_parallel = 4
  } : null

  # The event store's RESTORE configuration (ADR-028, ADR-020 A2.5). Null is a
  # normal install; non-null recovers from the archive instead of initialising
  # empty.
  #
  # 🔴 PER STORE, NEVER ONE SWITCH FOR BOTH — which the split now enforces
  # structurally rather than by convention: the relational store's restore is a
  # different root's variable. The two have independent WAL timelines and
  # independent archives, so "restore the database" was never one operation, and
  # losing the event store to a bad retention change does not mean the control
  # plane needs rewinding.
  #
  # 🔴 A RESTORE ONLY TAKES EFFECT ON A CLUSTER THAT DOES NOT YET EXIST.
  # `spec.bootstrap` is read when CloudNativePG CREATES the Cluster; setting this
  # against a live instance is expected to change nothing at all, quietly. That is
  # why it is a rebuild-time lever and not a repair one.
  tsdb_restore = var.restore_tsdb_from == "" ? null : {
    source_server_name = var.restore_tsdb_from
    recovery_target = var.restore_tsdb_target_time == "" ? {} : {
      targetTime = var.restore_tsdb_target_time
    }
  }
}

# 🔴 A missing namespace returns ZERO objects rather than erroring, which is the
# behaviour this depends on: on a fresh install there is no namespace yet and
# the guard must pass, not explode. Verified.
data "kubernetes_resources" "legacy_db_statefulsets" {
  for_each = local.legacy_db_statefulsets

  api_version    = "apps/v1"
  kind           = "StatefulSet"
  namespace      = var.legacy_namespace
  field_selector = "metadata.name=${each.value.statefulset}"
}

resource "terraform_data" "cutover_guard" {
  for_each = local.legacy_db_statefulsets

  input = length(data.kubernetes_resources.legacy_db_statefulsets[each.key].objects)

  lifecycle {
    precondition {
      condition     = length(data.kubernetes_resources.legacy_db_statefulsets[each.key].objects) == 0 || each.value.allow
      error_message = <<-EOT
        This cluster still runs the OLD ${each.value.store} StatefulSet
        (${each.value.statefulset} in ${var.legacy_namespace}), and this configuration
        replaces it with a CloudNativePG Cluster.

        That store holds ${each.value.holds}.

        Applying as-is would DESTROY that StatefulSet and leave its data on an
        orphaned PersistentVolumeClaim while a new, EMPTY database takes over the
        same hostname. The instance would come up healthy and empty. Terraform's
        prevent_destroy does NOT stop this, because removing a module block
        orphans its resources and orphans are destroyed without consulting their
        lifecycle rules.

        There is no in-place upgrade: a StatefulSet's PGDATA cannot be adopted by
        CloudNativePG.

          To DISCARD the old data (local/dev instances, the usual case):

            dcctl destroy <instance>     # or delete the cluster entirely and
                                         # dcctl install it again first
            dcctl bootstrap ...          # rebuild on the new storage tier

          To KEEP it, dump before cutting over:

            kubectl -n ${var.legacy_namespace} exec ${each.value.statefulset}-0 -- \
              ${each.value.dump}
            # then remove the old objects, apply this configuration, and restore
            # into the new Cluster through its service.

        Once the data is safe, set ${each.value.allow_var} = true to proceed.
        Setting it is an assertion that you have handled the data — it is not a
        migration, and nothing checks it for you.
      EOT
    }
  }
}

# THE RESTORE GUARD (ADR-028, ADR-020 A2.5).
#
# The cnpg-cluster chart refuses these combinations too, and that is not
# redundant — it is deliberately doubled, because WHEN each one fires is the
# whole point. A chart `fail` surfaces during `helm_release` APPLY: the operator
# has already created a cluster, already run the infrastructure apply, and is
# some minutes into a rebuild before anything says the restore was
# mis-specified. A root precondition fires at PLAN, before a single object is
# created, which is the difference between a typo and a restart of the
# procedure.
#
# The audience is an operator working an incident against a runbook. Everything
# below is therefore refused with a message that says what to set, not what is
# wrong.
resource "terraform_data" "restore_guard" {
  count = local.tsdb_restore == null ? 0 : 1

  # Sensitive, so a plan does not print the restore source: see database_restored_from.
  input = sensitive(var.restore_tsdb_from)

  lifecycle {
    precondition {
      condition     = local.backups_on
      error_message = <<-EOT
        A restore was requested while database backups are off.

        There is no ObjectStore to read from: enable_database_backups is false.
        Nothing would be recovered, and the cluster would come up EMPTY rather
        than failing — which during a rebuild looks exactly like a restore that
        found no data to bring back.

        Set enable_database_backups = true, with the bucket and endpoint the
        backup was written to.
      EOT
    }

    # 🔴 The wedge, refused before it can happen. Verified in CloudNativePG's
    # own recovery documentation: a cluster that archives into a non-empty
    # archive is stopped by a safety check and sits in `Setting up primary` with
    # the pod logging that the archive is not empty. It does not fail the apply
    # and it does not resume without editing the Cluster in place.
    precondition {
      condition     = var.backup_server_name_tsdb != "" && var.backup_server_name_tsdb != var.restore_tsdb_from
      error_message = <<-EOT
        Restoring the event store needs backup_server_name_tsdb set to a path of
        its OWN, different from restore_tsdb_from.

        A recovered cluster keeps archiving. CloudNativePG refuses to archive
        into an archive that already has data in it, so a restored store pointed
        back at the path it recovered from comes up and then HANGS in `Setting up
        primary` — not an apply failure, a wedged database, discovered while
        restoring.

        Unset is the same collision: it means "use the cluster's own name".

        Set backup_server_name_tsdb to something like "${var.restore_tsdb_from}-restored".
      EOT
    }
  }
}

# 🔴 THE CROSS-ROOT PRECONDITION, ASKED OF THE CLUSTER RATHER THAN ASSUMED.
#
# Archiving is performed by the Barman Cloud plugin, which is an extension of the
# CloudNativePG operator — and after the split both belong to the CLUSTER root.
# One OpenTofu graph used to order that dependency; two roots cannot, so the
# instance root is applied against a cluster whose plugin it has no way to
# require.
#
# The pre-split answer was `enable_database_backups && enable_cnpg`, a conjunction
# over this root's OWN variable. That was never evidence about the cluster, and
# after the split it is actively wrong: this root runs with enable_cnpg false by
# construction, so the conjunction reads FALSE and silently drops every archive
# setting.
#
# So ask the cluster. The plugin serves ObjectStore objects, so its CRD being
# established is the plugin being installed — the same "does the thing that must
# already be here exist?" shape as the cutover guard above, and it fires at PLAN
# time, before a Cluster is created with archiving it cannot perform.
data "kubernetes_resources" "barman_plugin_crd" {
  count = local.backups_on ? 1 : 0

  api_version    = "apiextensions.k8s.io/v1"
  kind           = "CustomResourceDefinition"
  field_selector = "metadata.name=objectstores.barmancloud.cnpg.io"
}

resource "terraform_data" "backup_prerequisite_guard" {
  count = local.backups_on ? 1 : 0

  input = length(data.kubernetes_resources.barman_plugin_crd[0].objects)

  lifecycle {
    precondition {
      condition     = length(data.kubernetes_resources.barman_plugin_crd[0].objects) > 0
      error_message = <<-EOT
        Database backups are enabled for this instance, but the Barman Cloud
        plugin is not installed on this cluster.

        The plugin is what performs WAL archiving and base backups, and it is a
        cluster prerequisite: it is installed by the cluster root, not by this
        one. Without it the event store would be created with archive settings
        nothing acts on — no WAL shipped, no base backup taken, and no error,
        until a restore is attempted and finds an empty archive.

        Apply the cluster root against this cluster first (dcctl install does
        this for you), or set enable_database_backups = false to create an
        instance that deliberately has no backups.
      EOT
    }
  }
}

# TimescaleDB — the event store's hypertables (ADR-004), as a CloudNativePG
# Cluster (ADR-020 A2.4). Same module as the relational store; the stores differ
# in their image, their durability and their instance count, and in nothing else.
#
# The Cluster object is `dc-tsdb`; clients keep reaching it at
# `dc-timescaledb-single`, the name that is baked into the Helm chart defaults,
# the compiled-in instance-config defaults and dcctl's shipped default CR. The
# name is inherited rather than chosen — it reads as "single instance", which
# above one instance it no longer is — but renaming a DNS contract is a separate
# change from replacing a storage tier, and doing both at once would make a
# failure of either indistinguishable from the other.
locals {
  # 🔴 THE EVENT STORE'S max_wal_size IS SIZED FROM ITS VOLUME. pg_wal lives on the same
  # volume as the data, and max_wal_size is the most it holds while archiving keeps up, so
  # it is a fifth of the volume (never below Postgres's own 1 GiB): 6.4 GiB on the 32Gi
  # default. At the rate measured on GKE (r26, about 6,000 events/s) that lets a checkpoint
  # be requested by the 15-minute timer rather than by WAL volume. Under the stock 1 GiB a
  # checkpoint was requested after about a third of that, every minute or two, and each one
  # re-logged a full page for every page touched (full-page images were about half the log).
  #
  # It follows timescale_storage, which dcctl upgrade sets to the LIVE size, so an existing
  # instance gets the value for the volume it has. A volume in a unit this cannot read
  # (anything but Mi, Gi, Ti) falls back to the 1 GiB stock, never to a guess.
  # var.timescale_max_wal_size_mib overrides it, and is how a store sized for sustained
  # higher rates asks for more (see its description).
  event_store_storage_parts = try(regex("^([0-9]+)(Mi|Gi|Ti)$", var.timescale_storage), null)
  event_store_storage_mib = local.event_store_storage_parts == null ? null : (
    tonumber(local.event_store_storage_parts[0]) * lookup({ Mi = 1, Gi = 1024, Ti = 1048576 }, local.event_store_storage_parts[1])
  )
  event_store_max_wal_mib = (
    var.timescale_max_wal_size_mib > 0 ? var.timescale_max_wal_size_mib :
    local.event_store_storage_mib == null ? 1024 :
    max(1024, floor(local.event_store_storage_mib / 5))
  )
  event_store_max_wal_size = format("%dMB", local.event_store_max_wal_mib)
}

module "cnpg_tsdb" {
  source = "../modules/cnpg-cluster"

  namespace          = var.instance_namespace
  name               = "dc-tsdb"
  alias_service_name = "dc-timescaledb-single"
  image              = var.timescale_image
  database           = var.timescale_database
  username           = var.timescale_username
  storage            = var.timescale_storage
  storage_class      = var.timescale_storage_class

  # Checkpoints on the clock, not on WAL volume. See local.event_store_max_wal_size.
  max_wal_size       = local.event_store_max_wal_size
  checkpoint_timeout = var.timescale_checkpoint_timeout

  # Where this store's instances may run (dcctl install --database-node-selector /
  # --database-toleration). Both stores take the same pair: the setting is the
  # cluster's, and an instance's event store follows the install record.
  node_selector = var.database_node_selector
  tolerations   = var.database_tolerations

  instances = var.timescale_instances != 0 ? var.timescale_instances : (var.ha ? 3 : 1)

  # The read-only SQL/BI surface's roles.
  #
  # The GROUP role is unconditional and the per-tenant readers are not, which is
  # the whole shape of "shipped, not sold": the surface exists on every install,
  # and it has no readers until an operator names one. The group is NOLOGIN and
  # holds nothing but SELECT on the analytics views, so an install with no readers
  # carries a role that can neither connect nor be connected through.
  #
  # 🔴 It is declared even with no readers ON PURPOSE. event-management grants the
  # surface to this role at boot; without the role there is nothing to grant to,
  # and adding the first reader would then need a restart of event-management as
  # well as an apply. Declared always, adding a reader is one apply.
  # 🔴 TWO GROUP ROLES, BECAUSE POSITION IS A SEPARATE AUTHORITY. analytics_reader
  # holds the surface; analytics_location_reader holds the one view carrying
  # latitude/longitude/elevation/accuracy/speed/heading. A reader joins the first
  # unconditionally and the second only where the operator wrote reads_location = true,
  # which is the one place a SQL session can carry an authority at all: it has no
  # claims, only a role. Both are declared on every install for the same reason the
  # first always was — event-management grants to them at boot, and a group created
  # later would need a restart as well as an apply.
  extra_roles = concat(
    [{
      name     = "analytics_reader"
      login    = false
      in_roles = []
      },
      {
        name     = "analytics_location_reader"
        login    = false
        in_roles = []
    }],
    [for r in var.timescale_analytics_readers : {
      name                 = r.name
      login                = true
      connection_limit     = r.connection_limit
      password_secret_name = r.password_secret
      in_roles             = r.reads_location ? ["analytics_reader", "analytics_location_reader"] : ["analytics_reader"]
    }]
  )
  reserved_application_connections = local.event_store_reserved_connections

  # 🔑 NO max_connections OVERRIDE HERE — the relational store carries one and this
  # store deliberately does not. (This block DOES set `parameters`, further down,
  # for timescaledb.telemetry_level and wal_compression (max_wal_size and checkpoint_timeout are module inputs); add to that map rather than
  # starting a second one.) timescale_analytics_readers' plan-time check reads the
  # resulting 97 usable as a literal: an override here must move it too.
  #
  # The pools against this store are event-management's, one per pod (the only
  # caller passing Persistence.Tsdb), plus user-management's tenant-purge
  # connection, which it opens serially and normally one at a time. Each
  # event-management pool is 20: 20 at one replica, and under dcctl --ha, which runs
  # 2 (event_management_replicas), up to 4 x 20 = 80 mid-rollout, because the next
  # new pod starts while an old one is still terminating. The reserve below counts
  # that, so analytics readers cannot take what a rollout needs.
  #
  # 🔴 THE CEILING IS 97, so the break point is 5 concurrent pools (5 x 20 = 100 >
  # 97): replicas 3 can reach 6 mid-rollout, and its reserve (120) is refused at plan
  # by the readers' check even with no reader declared. Before running more
  # event-management pods than 2, raise max_connections here (and the literal in that
  # check). A second tsdb-backed service moves the break point sooner.
  #
  # Remember the failure is silent: pools open lazily, the Cluster keeps reporting
  # Ready, and the exporter's own metrics vanish with the application's. The
  # CNPGClusterUnusable alert covers this store too, and would be the only warning.
  # 🔴 `preferred`, NOT `required` — the opposite of the relational store, and
  # the asymmetry is the decision rather than an oversight.
  #
  # This store takes device telemetry at ingest rates. Holding a write until a
  # standby confirms it would convert a lost standby into ingest backpressure,
  # and the events are already held durably UPSTREAM in JetStream until they are
  # persisted, so the ingest path can replay what a failover drops. `preferred`
  # falls back to asynchronous when no standby is available and self-heals when
  # one returns; the exposure is bounded by replication lag rather than being
  # unbounded.
  #
  # The relational store makes the other trade for the other reason: it holds the
  # audit journal, has no upstream replay, and a stall there is a loud recoverable
  # failure rather than silent loss.
  synchronous     = true
  data_durability = "preferred"

  # The event-data half of the DR split (ADR-028): its own bucket, restorable
  # without touching the control plane. The root key gates the CORE half only, so
  # a core-restore-alone yields an operational instance and an event-restore-
  # alone yields history — two operations, deliberately, because they are.
  backup  = local.tsdb_backup
  restore = local.tsdb_restore

  # 🔴 BOTH of these are load-bearing, and each was found by building the operand
  # image rather than by reading anything.
  #
  # shared_preload_libraries: TimescaleDB is not a plain extension — its custom
  # WAL resource manager must be loaded at server start. Recovery bootstrap is
  # also known to drop this (cnpg#10840), which kills a restore during WAL
  # replay, so it is set on the Cluster itself rather than inherited.
  shared_preload_libraries = ["timescaledb"]

  # A profiling RUN switch (off by default); see modules/cnpg-cluster var.statement_stats.
  statement_stats = var.timescale_statement_stats

  post_init_template_sql = [
    # Coupling (b). NOTHING in the codebase ever issues `CREATE EXTENSION` — grep
    # confirms zero occurrences — so the instance database has to be cloned from a
    # template that already carries it. initdb creates that database (named by
    # `timescale_database`, which dcctl sets to the instance id) AFTER this runs, so
    # it inherits the extension here rather than from any service. Measured: a
    # database created from this template1 carries timescaledb 2.28.3.
    "CREATE EXTENSION IF NOT EXISTS timescaledb;",

    # 🔴 Remove the telemetry job, which is NOT the same thing as turning
    # telemetry off, and the difference bites the job-health oracle.
    #
    # `timescaledb.telemetry_level=off` below stops the phone-home. It does NOT
    # remove the job: measured, `policy_telemetry` remains present and
    # `scheduled = true` while never being given a `next_start` and never
    # running. So a healthy cluster permanently carries one job whose next_start
    # is NULL — the exact shape an oracle would read as "the scheduler is
    # stuck", on every cluster, forever, caused by our own setting. A check that
    # is red on a working system is a check that gets switched off.
    #
    # Deleting it here is a no-op if a future image stops creating it.
    "SELECT delete_job(job_id) FROM timescaledb_information.jobs WHERE proc_name = 'policy_telemetry';",
  ]

  parameters = {
    # No phone-home. The operand image ships the telemetry job enabled by
    # default; this is the half that stops it reporting, and the delete_job above
    # is the half that stops it confusing the oracle.
    "timescaledb.telemetry_level" = "off"

    # Compress the full-page images in the write-ahead log. The first change to a
    # page after each checkpoint logs the whole 8 KB page, and on this store most of
    # those pages are leaves of the indexes keyed by a content digest, where every
    # insert lands on a random leaf. At ten-minute soak scale the images were about
    # half the log. Measured on a three-node GKE cluster at 5,200 events/s, same
    # configuration back to back: WAL per event 3,042 -> 1,673 bytes, and checkpoints
    # forced by max_wal_size 5.8 -> 3.2 per million events stored (the two windows
    # differed in length, so the raw counts do not compare). Postgres applies it on
    # reload; no instance restarts.
    #
    # 🔴 lz4 must be compiled into the operand image, or Postgres refuses to START
    # with this file (and on a reload keeps the old value, so the failure waits for
    # the next restart). The operand image's smoke test asserts it
    # (deploy/images/timescaledb/smoke.sql, section 8): move one and move the other.
    #
    # max_wal_size and checkpoint_timeout are not in this map: they are computed (from the
    # volume) and so cannot be string literals; they travel as the module's own inputs.
    # PostgresWALArchiveBacklog's threshold is an absolute count of unshipped segments and
    # does not move with max_wal_size (prometheusrule-database-backup.yaml).
    #
    # The relational store does NOT set this; the reason is on its parameters in the
    # cluster root.
    #
    # backend/cli/bootstrap/walcompression_test.go reads this map and checks the
    # rendered Cluster by value. It reads string literals only, and refuses any
    # other line here rather than skip it.
    "wal_compression" = "lz4"
  }

  # 🔑 NO depends_on, for the same reason as the broker above: both the namespace
  # and the CloudNativePG operator this Cluster needs belong to the cluster root.
  # The operator's presence is not left to hope — backup_prerequisite_guard checks
  # the plugin at plan time, and a Cluster created with no operator at all simply
  # never reconciles, which is loud rather than silent.
}

# 🔴 THE VOLUMESNAPSHOTCLASS, CHECKED AT PLAN TIME. A class that is not there, or
# that keeps the provider's snapshot when its VolumeSnapshot is deleted, applies
# cleanly: the Cluster and the ScheduledBackup are accepted, and then every snapshot
# fails, or every snapshot is kept for ever while retention reads as working. dcctl
# checks both, and the driver, before it changes anything; this is the same refusal
# for whoever runs tofu directly.
#
# On a cluster that serves no snapshot.storage.k8s.io API at all the read below
# errors on its own, which is loud enough.
data "kubernetes_resources" "backup_snapshot_class" {
  count = var.backup_snapshot_class != "" ? 1 : 0

  api_version    = "snapshot.storage.k8s.io/v1"
  kind           = "VolumeSnapshotClass"
  field_selector = "metadata.name=${var.backup_snapshot_class}"
}

# The DeviceChain operator, by the CRD it installs with it. CloudNativePG does not
# prune volume snapshots; the operator does, so a cluster without it would keep every
# snapshot while retention read as configured. dcctl installs the operator before
# either apply; this is for whoever applies these configurations without it.
data "kubernetes_resources" "devicechain_operator_crd" {
  count = var.backup_snapshot_class != "" ? 1 : 0

  api_version    = "apiextensions.k8s.io/v1"
  kind           = "CustomResourceDefinition"
  field_selector = "metadata.name=instances.core.devicechain.io"
}

resource "terraform_data" "backup_snapshot_class_guard" {
  count = var.backup_snapshot_class != "" ? 1 : 0

  input = var.backup_snapshot_class

  lifecycle {
    precondition {
      condition     = local.backups_on
      error_message = <<-EOT
        backup_snapshot_class is set while database backups are off. Snapshots are
        base backups: without WAL archiving they restore to nothing but their own
        moment. Turn backups on, or clear backup_snapshot_class.
      EOT
    }
    precondition {
      condition     = length(data.kubernetes_resources.backup_snapshot_class[0].objects) == 1
      error_message = <<-EOT
        VolumeSnapshotClass "${var.backup_snapshot_class}" does not exist on this
        cluster, so every scheduled snapshot would fail. Create one for the driver
        that provisions the database volumes (on GKE, pd.csi.storage.gke.io), or
        clear backup_snapshot_class.
      EOT
    }
    precondition {
      condition     = try(data.kubernetes_resources.backup_snapshot_class[0].objects[0].deletionPolicy, "") == "Delete"
      error_message = <<-EOT
        VolumeSnapshotClass "${var.backup_snapshot_class}" does not have
        deletionPolicy Delete. Old snapshots are removed by deleting them, and under
        Retain the provider's snapshot outlives that, so the recovery window would
        never be honoured. Use a class with deletionPolicy Delete.
      EOT
    }
    precondition {
      condition     = length(data.kubernetes_resources.devicechain_operator_crd[0].objects) == 1
      error_message = <<-EOT
        backup_snapshot_class is set, but the DeviceChain operator is not installed
        on this cluster (no instances.core.devicechain.io CRD). CloudNativePG does
        not delete old snapshots, and the operator is what does, so every snapshot
        would be kept. Install the operator (dcctl install does), or clear
        backup_snapshot_class.
      EOT
    }
  }
}

# An area-bound area (automation) holds no broker login, so it is refused on a broker without
# authentication, before anything is applied (see the module).
module "area_bound_guard" {
  source = "../modules/area-bound-guard"

  area_bound_areas_enabled = var.area_bound_areas_enabled
  nats_enable_auth         = var.nats_enable_auth
}

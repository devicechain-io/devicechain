# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

module "namespace" {
  source = "../modules/namespace"

  name   = var.namespace
  create = var.create_namespace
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
  # Each pre-CloudNativePG StatefulSet this configuration replaces, keyed by the
  # store it belonged to. `dump` is the recovery recipe quoted back at whoever
  # trips the guard.
  #
  # 🔑 ONE ENTRY, WHERE THE PRE-SPLIT ROOT HAD TWO. The event store's entry moved
  # to the instance root with the store itself. The map shape is kept rather than
  # flattened to a single object because the reason it was written per-store still
  # holds: adding a store here is one map entry, and an absent entry is visible in
  # a way a missing copy of a 40-line block is not.
  legacy_db_statefulsets = {
    rdb = {
      statefulset = "dc-postgresql"
      store       = "relational-database"
      holds       = "tenants, users, devices and relationships"
      allow       = var.allow_legacy_rdb_removal
      allow_var   = "allow_legacy_rdb_removal"
      dump        = "pg_dumpall -U <user> > rdb.sql"
    }
  }

  # Backups need the plugin, and the plugin is an extension of the operator, so
  # an install without the operator has no backups no matter what the backup flag
  # says. Deriving it ONCE here rather than writing the conjunction at each of
  # the five places that need it is what stops the two halves drifting: a site
  # that tested only var.enable_database_backups would provision an object store
  # and two ObjectStore resources for a plugin that is not installed.
  backups_on = var.enable_database_backups && var.enable_cnpg

  # Where the archiver actually points, resolved once from the destination. The
  # in-cluster case reads the module's outputs rather than re-deriving the
  # Service DNS name and the Secret's key names, so the module stays free to
  # change either without this file silently disagreeing.
  backup_endpoint = local.backups_on ? (
    var.backup_destination == "in-cluster" ? module.object_store[0].endpoint_url : var.backup_endpoint_url
  ) : ""

  backup_credentials = local.backups_on ? (
    var.backup_destination == "in-cluster" ? {
      secret     = module.object_store[0].credentials_secret
      access_key = module.object_store[0].access_key_id_key
      secret_key = module.object_store[0].secret_access_key_key
      } : {
      # Written by dcctl from --backup-credentials-file, before this apply. Named
      # here as a STRING because that is all this tree needs -- and because reading
      # it back with a data source would put the supplied credential into state,
      # which is the whole thing moving it out was for.
      secret     = var.backup_credentials_secret
      access_key = "ACCESS_KEY_ID"
      secret_key = "SECRET_ACCESS_KEY"
    }
  ) : null

  # The two per-store backup configurations. Null when backups are off, which is
  # what the cnpg-cluster module reads as "this store has no backups" — one
  # nullable object rather than an `enabled` flag beside five fields that are
  # meaningless without it.
  rdb_backup = local.backups_on ? {
    bucket                = var.backup_bucket_rdb
    endpoint_url          = local.backup_endpoint
    credentials_secret    = local.backup_credentials.secret
    access_key_id_key     = local.backup_credentials.access_key
    secret_access_key_key = local.backup_credentials.secret_key
    schedule              = var.backup_schedule
    snapshot_class        = var.backup_snapshot_class
    object_store_schedule = var.backup_object_store_schedule
    retention_policy      = var.backup_retention_rdb

    # Threaded from the root so a RESTORE is expressible without editing module
    # source mid-incident. CloudNativePG refuses to let a recovered cluster
    # archive back over the path it recovered from, and it refuses by hanging in
    # `Setting up primary` rather than by failing — so the operator who needs this
    # is the one least able to go looking for it.
    server_name = var.backup_server_name_rdb
  } : null


  # The two per-store RESTORE configurations (ADR-028, ADR-020 A2.5). Null is a
  # normal install; non-null recovers that store from the archive instead of
  # initialising it empty.
  #
  # 🔴 PER STORE, NEVER ONE SWITCH FOR BOTH. The relational store and the event
  # store have independent WAL timelines and independent archives, so "restore
  # the database" is not a single operation and a shared point-in-time target
  # would be a coincidence rather than a guarantee. They are also genuinely
  # restored separately in practice: losing the event store to a bad retention
  # change does not mean the control plane needs rewinding, and rewinding it
  # anyway would discard every tenant, device and rule created since.
  #
  # 🔴 A RESTORE ONLY TAKES EFFECT ON A CLUSTER THAT DOES NOT YET EXIST.
  # `spec.bootstrap` is read when CloudNativePG CREATES the Cluster; setting
  # these against a live instance is expected to change nothing at all, quietly.
  # That is not yet measured — hack/dr-rig.sh is what will settle it — so treat
  # it as the reason this is a rebuild-time lever and not a repair one.
  rdb_restore = var.restore_rdb_from == "" ? null : {
    source_server_name = var.restore_rdb_from
    recovery_target = var.restore_rdb_target_time == "" ? {} : {
      targetTime = var.restore_rdb_target_time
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
  namespace      = var.namespace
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
        (${each.value.statefulset} in ${var.namespace}), and this configuration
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

            delete the cluster entirely, then
            dcctl install ...            # rebuild the cluster on the new storage tier
            dcctl bootstrap ...          # and each instance on top of it

          To KEEP it, dump before cutting over:

            kubectl -n ${var.namespace} exec ${each.value.statefulset}-0 -- \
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

# Database backups — the destination, and the two per-store configurations that
# point at it (ADR-028, ADR-020 A2.5).
#
# 🔑 ONE FLAG DECIDES FOR BOTH STORES. It would be easy to make backups
# per-store, and it would be a mistake: the state nobody would ever choose on
# purpose is one store backed up and the other not, and that is exactly what a
# per-store flag produces the first time someone edits one of two nearly
# identical blocks. Whether a store HAS backups is a property of the instance;
# WHERE they go is per-store, and that part genuinely differs (two buckets).

# The credentials the ObjectStore resources present to the endpoint.
#
# For the in-cluster destination this is the object-store module's own Secret,
# reused rather than copied -- MinIO's root credentials and the credentials the
# archiver presents ARE the same credentials, and two Secrets holding one value
# is two things to rotate and one of them to forget.
#
# 🔴 FOR AN EXTERNAL DESTINATION THIS MODULE NO LONGER WRITES ONE. The credentials
# belong to somebody else's object store: they are SUPPLIED, not minted, and putting
# a supplied secret into a variable puts it in the state file just as surely as a
# generated one. dcctl reads them from --backup-credentials-file and writes
# `dc-backup-credentials` before this apply; the name below is all this tree needs.
#
# That also removed the last credential this configuration declared. The variables
# that carried them (backup_access_key / backup_secret_key) are gone with the
# resource, and hack/dr-rig.sh -- the only thing that ever set them -- moved to the
# file in the same change, because a validation rig that cannot run is worse than
# one that fails.

# The in-cluster object store. Only for backup_destination = "in-cluster"; an
# external destination provisions nothing here.
module "object_store" {
  source = "../modules/object-store"
  count  = local.backups_on && var.backup_destination == "in-cluster" ? 1 : 0

  namespace = var.namespace
  buckets   = [var.backup_bucket_rdb, var.backup_bucket_tsdb]
  # 🔴 NO CREDENTIALS PASSED. dcctl mints the store's root credentials per instance
  # and writes them into the Secret this module names, before this apply -- so the
  # variables that used to carry them here provision nothing. They still serve the
  # EXTERNAL destination above, where the credentials belong to somebody else's
  # object store and are supplied rather than minted.
  storage       = var.backup_object_store_storage
  storage_class = var.backup_object_store_storage_class
  # Decided by the caller from inputs, never by listing the cluster's classes:
  # the class's count must be known when a fresh cluster is planned.
  standard_disk_class = var.backup_object_store_gke_standard_disk

  depends_on = [module.namespace]
}

# 🔴 THE BACKUPS ARE THE LEAST-PROTECTED THING IN THIS CONFIGURATION, and this
# guard is what fixes that.
#
# The database Clusters carry prevent_destroy because "databases outlive the
# deployment". Until this existed, the thing that outlives the DATABASE carried
# nothing: the object store is `count = local.backups_on && in-cluster`, so
# anything that flips either half drops the count to zero and takes the PVC — and
# on a default StorageClass with reclaimPolicy Delete, the retention window's
# worth of backups — with it. No confirmation, no diff anyone would read as
# destructive.
#
# The paths that do it are ordinary, not exotic:
#   - enable_database_backups = false
#   - backup_destination flipped to "external"
#   - `dcctl install --compact` (or `--compact --no-tls`) over an existing
#     install, which emits enable_database_backups=false on its own
#
# 🔴 AND prevent_destroy ON THE PVC WOULD NOT HELP, which is why this is a
# precondition in the ROOT instead. Dropping a module's count to zero ORPHANS its
# resources, and orphans are destroyed without consulting their lifecycle rules —
# the same trap the legacy-StatefulSet cutover guard above exists for. A guard
# that only fires while the resource is still in the configuration does not fire
# on the one operation that removes it.
data "kubernetes_resources" "object_store_pvc" {
  api_version    = "v1"
  kind           = "PersistentVolumeClaim"
  namespace      = var.namespace
  field_selector = "metadata.name=dc-object-store-data"
}

resource "terraform_data" "backup_removal_guard" {
  # A missing namespace returns ZERO objects rather than erroring, which is what
  # makes this safe on a fresh install: there is no namespace yet, the guard
  # passes, and nothing is protected because nothing exists.
  input = length(data.kubernetes_resources.object_store_pvc.objects)

  lifecycle {
    precondition {
      condition = (
        length(data.kubernetes_resources.object_store_pvc.objects) == 0 ||
        (local.backups_on && var.backup_destination == "in-cluster") ||
        var.allow_backup_destination_removal
      )
      error_message = <<-EOT
        This cluster has an in-cluster backup destination holding real backups,
        and this configuration removes it.

        The object store's PersistentVolumeClaim (dc-object-store-data in
        ${var.namespace}) is provisioned only while database backups are on AND
        backup_destination is "in-cluster". This apply satisfies neither, so the
        claim would be destroyed — and on a StorageClass whose reclaimPolicy is
        Delete, which is the default nearly everywhere, its contents go with it.

        That is every base backup and every archived WAL segment for BOTH
        databases: the entire recovery window, for the control plane and the event
        history alike.

        Terraform's prevent_destroy does not stop this and cannot: dropping the
        module's count to zero ORPHANS its resources, and orphans are destroyed
        without consulting their lifecycle rules.

        The usual ways to arrive here, none of which look destructive:

          enable_database_backups = false
          backup_destination      = "external"
          dcctl install --compact          (turns backups off)

        If the backups are already safe elsewhere, or you do not want them:

          allow_backup_destination_removal = true

        Setting it asserts you have handled the backups. Nothing checks that for
        you, and nothing can — this configuration cannot tell a copied archive
        from an abandoned one.
      EOT
    }
  }
}

# 🔴 A PLAN-TIME REFUSAL, not an apply-time one, and not a variable validation.
#
# The condition spans two variables. A precondition on a terraform_data keeps
# the shape this root already uses for the legacy-StatefulSet cutover guard.
#
# What it refuses is the configuration that CANNOT work and does not say so: an
# external destination with no endpoint. barman-cloud with an empty endpointURL
# does not fail to start — it talks to the real AWS S3, where the bucket does not
# exist and the credentials are a local MinIO's, so every archive attempt fails
# against a service the operator never intended to contact.
resource "terraform_data" "backup_destination_guard" {
  count = local.backups_on ? 1 : 0

  input = var.backup_destination

  lifecycle {
    precondition {
      condition     = var.backup_destination != "external" || var.backup_endpoint_url != ""
      error_message = <<-EOT
        backup_destination = "external" needs backup_endpoint_url, and it is empty.

        An empty endpoint is not "no endpoint" to barman-cloud — it is the default
        AWS S3 endpoint. Archiving would be attempted against real AWS with a
        bucket that does not exist there, and it would fail on every WAL segment
        without stalling a single write. Nothing would crash and nothing would be
        backed up.

        Set backup_endpoint_url to your S3-compatible endpoint, or set
        backup_destination = "in-cluster" to provision one here.
      EOT
    }

    precondition {
      condition     = var.backup_destination != "in-cluster" || var.backup_endpoint_url == ""
      error_message = <<-EOT
        backup_endpoint_url is set while backup_destination = "in-cluster".

        The in-cluster endpoint is an output of the object-store module this
        configuration provisions, so an override here would be silently ignored —
        leaving a configuration that names one destination and archives to
        another. Pick one: drop backup_endpoint_url, or set
        backup_destination = "external".
      EOT
    }
  }
}

# The relational store's WAL allowance must fit its volume. pg_wal sits on the data volume, and
# max_wal_size is only a soft target, so an allowance close to the volume's size is a full disk
# waiting for a burst. A quarter is the same bound the event store's size presets hold themselves
# to. The condition spans two variables, so it is a precondition here (see the guard below for
# why not a `validation`). A volume in a unit this cannot read is not judged.
# The ternary is deliberate: `||` evaluates both sides on OpenTofu 1.9, and a null size would fail it.
locals {
  postgres_storage_parts = try(regex("^([0-9]+)(Mi|Gi|Ti)$", var.postgres_storage), null)
  postgres_storage_mib = local.postgres_storage_parts == null ? null : (
    tonumber(local.postgres_storage_parts[0]) * lookup({ Mi = 1, Gi = 1024, Ti = 1048576 }, local.postgres_storage_parts[1])
  )
}

resource "terraform_data" "postgres_wal_guard" {
  count = var.postgres_max_wal_size_mib > 0 ? 1 : 0

  input = var.postgres_max_wal_size_mib

  lifecycle {
    precondition {
      condition     = local.postgres_storage_mib == null ? true : var.postgres_max_wal_size_mib * 4 <= local.postgres_storage_mib
      error_message = "postgres_max_wal_size_mib is more than a quarter of postgres_storage. pg_wal sits on the data volume and max_wal_size is a soft target, so the allowance has to leave the volume room to peak. Lower postgres_max_wal_size_mib, or raise postgres_storage (a volume can be grown where its storage class allows expansion, or sized larger when the store is first created)."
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
  count = local.rdb_restore == null ? 0 : 1

  # Sensitive, so a plan does not print the restore source: see database_restored_from.
  input = sensitive(var.restore_rdb_from)

  lifecycle {
    precondition {
      condition     = local.backups_on
      error_message = <<-EOT
        A restore was requested while database backups are off.

        There is no ObjectStore to read from: enable_database_backups is false,
        or enable_cnpg is. Nothing would be recovered, and the cluster would come
        up EMPTY rather than failing — which during a rebuild looks exactly like
        a restore that found no data to bring back.

        Set enable_database_backups = true (and enable_cnpg = true) with the
        bucket and endpoint the backup was written to.
      EOT
    }

    # 🔴 The wedge, refused before it can happen. Verified in CloudNativePG's
    # own recovery documentation: a cluster that archives into a non-empty
    # archive is stopped by a safety check and sits in `Setting up primary` with
    # the pod logging that the archive is not empty. It does not fail the apply
    # and it does not resume without editing the Cluster in place.
    precondition {
      condition     = var.backup_server_name_rdb != "" && var.backup_server_name_rdb != var.restore_rdb_from
      error_message = <<-EOT
        Restoring the relational store needs backup_server_name_rdb set to a
        path of its OWN, different from restore_rdb_from.

        A recovered cluster keeps archiving. CloudNativePG refuses to archive
        into an archive that already has data in it, so a restored store pointed
        back at the path it recovered from comes up and then HANGS in `Setting up
        primary` — not an apply failure, a wedged database, discovered while
        restoring.

        Unset is the same collision: it means "use the cluster's own name".

        Set backup_server_name_rdb to something like "${var.restore_rdb_from}-restored".
      EOT
    }
  }
}

# 🔴 THE TWO STORES MUST NOT SHARE A BUCKET, and after the split this root is the
# only place that can still say so.
#
# It creates BOTH buckets — the relational store's, and the event store's, which
# an instance root archives into without being able to see this one. Their
# serverNames are the only thing that would keep two archives apart inside one
# bucket, and a shared bucket also collapses two independent restore domains into
# one retention policy.
#
# 🔑 It is a check rather than a derivation because the names are supplied: dcctl
# writes both, and hack/dr-rig.sh sets them by hand. dcctl checks the same thing
# in backupcreds.go, and the doubling is deliberate for the usual reason — that
# one fires before a bootstrap starts, this one fires for whoever runs tofu
# directly.
resource "terraform_data" "bucket_separation_guard" {
  count = local.backups_on ? 1 : 0

  input = "${var.backup_bucket_rdb}|${var.backup_bucket_tsdb}"

  lifecycle {
    precondition {
      condition     = var.backup_bucket_rdb != var.backup_bucket_tsdb
      error_message = <<-EOT
        backup_bucket_rdb and backup_bucket_tsdb are the same bucket.

        Two stores sharing one bucket are not two restore domains, and their
        serverNames are the only thing keeping their archives apart. Give each
        store its own bucket.
      EOT
    }
  }
}

# Relational Postgres — the control-plane RDB (users, devices, relationships, …),
# as a CloudNativePG Cluster (ADR-020 A2.3).
#
# The Cluster object is `dc-rdb`; clients keep reaching it at `dc-postgresql`,
# which CNPG creates as a MANAGED alias Service whose selector it maintains. The
# two names must differ because CNPG reserves `<cluster>-rw`/`-ro`/`-r` for
# itself. Measured: the alias's selector is byte-identical to `dc-rdb-rw`'s, and
# it followed a primary failover in 3 seconds.
#
# 🔴 NOT gated on var.enable_cnpg. That flag means "do not INSTALL the operator",
# and its documented use is a cluster that already runs one — where the CRDs
# exist and this Cluster is exactly as creatable. Gating the store on it would
# turn "the operator is already here" into "the platform has no relational
# database", which is a much larger surprise than the flag advertises.
module "cnpg_rdb" {
  source = "../modules/cnpg-cluster"

  namespace          = var.namespace
  name               = "dc-rdb"
  alias_service_name = "dc-postgresql"
  image              = var.postgres_image
  database           = var.postgres_database
  username           = var.postgres_username
  storage            = var.postgres_storage
  storage_class      = var.postgres_storage_class

  # Where this store's instances may run (dcctl install --database-node-selector /
  # --database-toleration). Both stores take the same pair: the setting is the
  # cluster's, and an instance's event store follows the install record.
  node_selector = var.database_node_selector
  tolerations   = var.database_tolerations

  # 3 under --ha, 1 otherwise, unless pinned explicitly. Both halves of the
  # topology come from ONE value; see the postgres_instances variable for why 2
  # is refused rather than merely discouraged.
  instances = var.postgres_instances != 0 ? var.postgres_instances : (var.ha ? 3 : 1)

  # 🔴 max_connections IS SIZED FROM THE SERVICE POOLS, and leaving it at the
  # Postgres default of 100 was an ADR-020 A2.7b defect rather than a tuning
  # preference. Measured on the HA rig.
  #
  # Every rdb-backed service opens its own pool, capped by
  # defaultMaxOpenConnections = 20 (backend/core/rdb/postgres.go); no service
  # overrides it. There is no pgbouncer, and all of them resolve `dc-postgresql`,
  # whose selector is byte-identical to `dc-rdb-rw` — so every pool lands on the
  # SAME primary and they all draw from one budget:
  #
  #   default profile  8 services x 20 = 160
  #   full profile     10 services x 20 = 200   (adds ai-inference, outbound-connectors)
  #
  # against `max_connections - superuser_reserved_connections` = 100 - 3 = 97.
  # The default profile oversubscribes the primary 1.65x (160/97), full 2.06x (200/97). Confirmed by
  # opening connections as the application role until refusal: number 94 failed with
  # `FATAL: remaining connection slots are reserved for roles with the SUPERUSER
  # attribute`.
  #
  # 🔑 WHY NOTHING CAUGHT IT. Pools open LAZILY, so an idle deployment holds a
  # handful of connections and the rig sits green until real concurrent load
  # arrives. Worse, the failure is invisible to every alert we have — measured
  # while holding 98 of 100 slots:
  #
  #   - the Cluster still reports Ready=True / "Cluster in healthy state", so
  #     CNPGClusterNotReady cannot see it;
  #   - `cnpg_backends_total` and `cnpg_pg_settings_setting` DISAPPEAR, because the
  #     exporter authenticates as cnpg_metrics_exporter, which is not a superuser
  #     and is refused by the same reservation. A utilization-ratio alert would go
  #     ABSENT rather than fire.
  #
  # Only the operator's own superuser connections survive, which is exactly why the
  # Cluster keeps reporting healthy while every application service is locked out.
  # The detector that does work is `cnpg_collector_up == 0`; see
  # prometheusrule-database-control-plane.yaml, which alerts on it.
  #
  # 🔴 SIZE IT FROM THE ROLLOUT, NOT FROM THE STEADY STATE — this is where the
  # obvious number is wrong, and 300 (the first value here) was wrong for exactly
  # this reason.
  #
  # `rollingUpdate` ships maxUnavailable:0 / maxSurge:1 (values.yaml), so a new pod
  # must pass readiness BEFORE the old one is removed. Both hold full pools at once,
  # and a plain `helm upgrade` therefore roughly DOUBLES the pod count of every
  # RollingUpdate area. Nine of the ten rdb consumers surge; only event-processing
  # is Recreate (it is a single writer). And values.yaml recommends `replicas >= 2`
  # in production, which is the configuration we tell people to run:
  #
  #                                    pods                      x20    vs 597
  #   default, replicas 1, upgrading   6x2 + 1 = 13              260    ok
  #   full,    replicas 1, upgrading   9x2 + 1 = 19              380    ok
  #   default, replicas 2, upgrading   6x3 + 1 = 19              380    ok
  #   full,    replicas 2, upgrading   9x3 + 1 = 28              560    ok
  #
  # At 300 the last three of those exceed the budget, so the fix would have been
  # undone by a routine upgrade of the profile we ship, with the silent
  # Ready-but-locked-out symptom described above. 700 covers the recommended
  # production configuration mid-rollout with margin for the operator, the exporter,
  # dcctl bootstrap/migrations and drdrill. The next break point is replicas 3 on the
  # full profile (9x4 + 1 = 37 pods = 740); re-derive before going there.
  #
  # 🔴 THAT IS ONE INSTANCE'S DEMAND, AND THE STORE IS SHARED BY EVERY INSTANCE ON THE
  # CLUSTER. Each instance's login carries a CONNECTION LIMIT sized the same way (its
  # relational areas x 20 x 2), and dcctl admits a new instance only while the limits
  # already granted plus its own fit under this value — so the default (700 = 2 x 320 + 20) admits two
  # default-profile instances, and `dcctl install --max-connections` is the knob.
  #
  # 🔑 RAISE THIS BEFORE RAISING `replicas` OR THE POOL CAP, and note that changing
  # it is applied by CNPG as a rolling restart, not a reload: the standbys first,
  # then the primary -- by switchover above one instance, in place at one (see
  # primaryUpdateMethod in the cnpg-cluster chart). The ~2.5 min once measured on
  # the rig predates the chart's shutdown timing, when every stop spent 180s waiting
  # for clients that never disconnect; it has not been re-measured.
  #
  # 🔑 THE FOOTPRINT COST IS SMALL, AND IT WAS MEASURED RATHER THAN ASSUMED, because
  # `--compact` exists for small nodes and the instances request only 256Mi with no
  # limit. Postgres sizes some shared memory from max_connections, so this is a real
  # question. `SHOW shared_memory_size`, same rig, same shared_buffers (128MB):
  #
  #   max_connections   100 -> 145MB    300 -> 154MB    600 -> 169MB
  #
  # 24MB for 500 extra slots. The important part is that max_connections is a
  # CEILING, not an allocation: a slot nothing connects to costs nothing beyond
  # that, and the actual number of backends is bounded by the deployed pools
  # (560 worst case above), not by this value. Raising it does not raise
  # steady-state memory; it removes a cliff.
  #
  # wal_compression is left at off here ON PURPOSE. The event store compresses its
  # log because its WAL was measured to be mostly full-page images of randomly
  # placed index leaves. This store's WAL composition was never measured, and its
  # write shape is different and unmeasured. Measure its
  # full-page-image share (pg_waldump --stats) before turning it on.
  parameters = {
    max_connections = tostring(var.postgres_max_connections)
  }

  # The checkpoint allowance, set only when asked for (0 leaves Postgres's own 1GB). A
  # reload, not a restart. See var.postgres_max_wal_size_mib.
  max_wal_size = var.postgres_max_wal_size_mib > 0 ? format("%dMB", var.postgres_max_wal_size_mib) : ""

  # A profiling RUN switch (off by default); see modules/cnpg-cluster var.statement_stats.
  statement_stats = var.postgres_statement_stats

  # `required` durability for this store specifically: it holds the audit
  # journal and the control plane, RPO=0 is the point, and a write stall is a
  # loud recoverable failure rather than silent loss. The event store takes
  # `preferred` in A2.4 — that asymmetry is a decision, not an oversight.
  #
  # The module turns this off by construction below three instances, so a
  # non-HA install does not inherit a setting that would wedge it.
  synchronous     = true
  data_durability = "required"

  # WAL archiving + a daily base backup to this store's own bucket. Null when
  # backups are off, which the module reads as "no backups for this store" and
  # reports through its backup_destination output rather than leaving the caller
  # to re-derive it from the flags.
  backup = local.rdb_backup

  # Null on every normal install. Non-null recovers this store from the archive
  # instead of initialising it, and only takes effect on a Cluster that does not
  # yet exist — see the restore variables and terraform_data.restore_guard.
  restore = local.rdb_restore

  # The operator must exist before a Cluster referencing its CRDs is applied.
  # depends_on on the module (not merely writing it later) is what makes this
  # ordering rather than hope: the cnpg helm_release waits for its own rollout,
  # so depending on it is depending on the CRDs being established.
  #
  # When enable_cnpg is false this is an empty list and orders nothing — correct,
  # because that flag asserts the operator is already present.
  depends_on = [module.namespace, module.cnpg]
}

# CloudNativePG — the operator that owns both database stores (ADR-020 A2).
# Installs the operator + CRDs and, when backups are enabled, the Barman Cloud
# plugin. The Clusters themselves are the two modules above.
# Installed on non-HA installs too (decision D4) — backup is not an HA
# feature, and one storage shape means HA is an `instances` count rather than a
# migration.
module "cnpg" {
  source = "../modules/cnpg"
  count  = var.enable_cnpg ? 1 : 0

  namespace              = var.cnpg_namespace
  operator_chart_version = var.cnpg_chart_version
  plugin_chart_version   = var.cnpg_plugin_chart_version
  enable_backup_plugin   = var.enable_database_backups

  # 🔴 The CNPG control plane follows the instance's HA posture because it is IN
  # the database failover path, not merely adjacent to it. A single-replica
  # operator or backup plugin that dies with a node blocks promotion for every
  # Cluster in the instance until it is rescheduled — measured at 10m50s against
  # 1m51s when it survived. Replicating the databases and leaving the thing that
  # promotes them un-replicated is the false-HA shape one level up.
  ha = var.ha

  # enable_pod_monitor is deliberately NOT passed, so it stays off. It was briefly
  # wired to var.enable_monitoring; that is wrong twice over — a variable read
  # orders nothing, so the release races kube-prometheus-stack's CRDs on a fresh
  # apply, and enable_monitoring=false means "the cluster already HAS the operator",
  # which is the case where scraping would have worked. See the variable's own docs.

  # The plugin's chart renders an Issuer and two Certificates, so cert-manager's
  # CRDs must be present AND its webhook serving before this runs. Ordering alone
  # is not enough when cert-manager is installed in this same apply, which is why
  # this depends on the module rather than merely being written after it — the
  # cert-manager helm_release waits for its own rollout (including the chart's
  # startupapicheck), so depending on it is depending on readiness.
  #
  # When enable_cert_manager is false the dependency is an empty list and this
  # ordering does nothing. That case is handled at the caller: dcctl turns
  # enable_database_backups off on the one path that drops cert-manager.
  depends_on = [module.cert_manager]
}

# NGINX ingress controller — the L7 entry point fronting the GraphQL/HTTP surface
# (ADR-002). The Ingress resource itself is rendered by the Helm chart.
module "ingress_nginx" {
  source = "../modules/ingress-nginx"
  count  = var.enable_ingress_nginx ? 1 : 0

  namespace     = var.ingress_nginx_namespace
  chart_version = var.ingress_nginx_chart_version
  ingress_class = var.ingress_class
  use_host_port = var.ingress_use_host_port
  aws_nlb       = var.ingress_nginx_aws_nlb
  replicas      = var.ingress_nginx_replicas > 0 ? var.ingress_nginx_replicas : (var.ha ? 2 : 1)
}

# cert-manager — issues/renews the ingress TLS certificates (ADR-002). The Issuer
# is rendered by the Helm chart once these CRDs exist.
module "cert_manager" {
  source = "../modules/cert-manager"
  count  = var.enable_cert_manager ? 1 : 0

  namespace     = var.cert_manager_namespace
  chart_version = var.cert_manager_chart_version

  # The Gateway API shim, which issues a Certificate for a Gateway listener.
  #
  # 🔴 THE CRDs MUST EXIST FIRST. With the shim on and the CRDs absent cert-manager exits
  # and crash-loops (two restarts measured, CrashLoopBackOff up to five minutes, and a
  # helm --wait on the release fails meanwhile). depends_on is what orders it: this module
  # waits for the CRD release to finish.
  enable_gateway_api = local.gateway_api_usable

  depends_on = [module.gateway_api_crds]
}

# The Gateway API CRDs (G15). Installed, or -- when the cluster already has a set at
# v1.5.1 or newer -- accepted and never written; an older set is refused at plan time.
# Before cert-manager and Traefik, both of which fail without them.
locals {
  # Whether the cluster has a Gateway API set the new stack can run against. With our own
  # module off the CRDs are the operator's and are trusted; with it on, the module says. A
  # set it cannot use SKIPS Traefik and cert-manager's shim (with a warning from the module)
  # rather than failing the root, which would block every other cluster prerequisite.
  gateway_api_usable = var.enable_gateway_api_crds ? module.gateway_api_crds[0].usable : false
  traefik_on         = var.enable_traefik && (var.enable_gateway_api_crds ? module.gateway_api_crds[0].usable : true)
}

module "gateway_api_crds" {
  source = "../modules/gateway-api-crds"
  count  = var.enable_gateway_api_crds ? 1 : 0

  accept_unversioned_crds = var.gateway_api_accept_unversioned_crds
}

# Traefik -- the Gateway API controller that replaces ingress-nginx (G15). Installed NEXT
# TO ingress-nginx in this release; the instance chart's Gateway and the move off the
# legacy Ingress come later.
module "traefik" {
  source = "../modules/traefik"
  count  = local.traefik_on ? 1 : 0

  namespace        = var.traefik_namespace
  chart_version    = var.traefik_chart_version
  image_registry   = var.traefik_image_registry
  image_repository = var.traefik_image_repository

  use_host_port       = var.traefik_use_host_port
  service_type        = var.traefik_service_type
  aws_nlb             = var.traefik_aws_nlb
  mqtt_entrypoint     = var.traefik_mqtt_entrypoint
  replicas            = var.traefik_replicas > 0 ? var.traefik_replicas : (var.ha ? 2 : 1)
  trusted_proxy_cidrs = var.traefik_trusted_proxy_cidrs
  max_artifact_bytes  = var.traefik_max_artifact_bytes
  gateway_allow_list  = var.traefik_gateway_allow_list
  access_log_enabled  = var.traefik_access_log_enabled

  # Without the CRDs the Gateway provider's informers error until they appear.
  depends_on = [module.gateway_api_crds]
}

# Removing ingress-nginx while an Ingress of its class remains. Dropping the module block
# DESTROYS the controller and leaves every Ingress it served in place and unserved, so each
# host they carry answers nothing. Same shape as the guards above: it lives in the root, so
# a raw apply cannot bypass it, and the escape is a variable that names what is being given up.
#
# Fires only when this cluster HAS the controller this root installs (its Helm release
# record is in its namespace) and the module is being turned off. A cluster that never had it,
# or whose operator brought their own under a release of another name, passes.
data "kubernetes_resources" "ingress_nginx_release" {
  api_version    = "v1"
  kind           = "Secret"
  namespace      = var.ingress_nginx_namespace
  label_selector = "owner=helm,name=ingress-nginx"
}

data "kubernetes_resources" "ingresses_of_the_nginx_class" {
  api_version = "networking.k8s.io/v1"
  kind        = "Ingress"
}

# An Ingress that names no class is served by whichever IngressClass is the cluster default, so
# when ingress-nginx's class is the default those Ingresses are its too.
data "kubernetes_resources" "ingress_classes" {
  api_version = "networking.k8s.io/v1"
  kind        = "IngressClass"
}

locals {
  # A release record of this name proves nothing about who installed it (the upstream quick start uses
  # the same release name and namespace), so dcctl, which reads this root's state, says when the
  # controller on the cluster is not the one this root installed.
  ingress_nginx_installed = length(data.kubernetes_resources.ingress_nginx_release.objects) > 0 && !var.ingress_nginx_is_foreign
  nginx_is_default_class = anytrue([
    for c in data.kubernetes_resources.ingress_classes.objects :
    try(c.spec.controller, "") == "k8s.io/ingress-nginx" &&
    try(c.metadata.annotations["ingressclass.kubernetes.io/is-default-class"], "") == "true"
  ])
  ingresses_on_nginx = [
    for o in data.kubernetes_resources.ingresses_of_the_nginx_class.objects :
    "${o.metadata.namespace}/${o.metadata.name}"
    if(try(o.spec.ingressClassName, "") == var.ingress_class ||
      try(o.metadata.annotations["kubernetes.io/ingress.class"], "") == var.ingress_class ||
      (local.nginx_is_default_class &&
        try(o.spec.ingressClassName, "") == "" &&
    try(o.metadata.annotations["kubernetes.io/ingress.class"], "") == "")) &&
    # cert-manager's HTTP-01 solver Ingress lives for one challenge and is nobody's host: it does
    # not hold the removal up (and the controller going away ends the challenge, which retries).
    try(o.metadata.labels["acme.cert-manager.io/http01-solver"], "") != "true" &&
    # Grafana's own Ingress is this root's, and moves to Traefik in the same apply: but only
    # while this root manages monitoring, and only the one this release (the module's default
    # name) created. Anyone else's Ingress in that namespace still blocks the removal.
    !(var.enable_monitoring &&
      o.metadata.namespace == var.monitoring_namespace &&
      try(o.metadata.labels["app.kubernetes.io/name"], "") == "grafana" &&
    try(o.metadata.labels["app.kubernetes.io/instance"], "") == "kube-prometheus-stack")
  ]
}

resource "terraform_data" "ingress_nginx_removal_guard" {
  input = [var.enable_ingress_nginx, local.ingresses_on_nginx]

  lifecycle {
    precondition {
      condition     = var.enable_ingress_nginx || !local.ingress_nginx_installed || length(local.ingresses_on_nginx) == 0 || var.allow_ingress_nginx_removal
      error_message = <<-EOT
        This apply would REMOVE ingress-nginx, and ${length(local.ingresses_on_nginx)} Ingress object(s) of its class
        (${var.ingress_class}) still exist:

          ${join("\n          ", local.ingresses_on_nginx)}

        Removing the controller leaves them in place, unserved: every host they carry stops
        answering and nothing reports a fault. Move them to the Gateway API front end first
        (dcctl upgrade <instance> --drop-legacy-ingress, after the DNS for the host points at
        the new controller), and apply again once none is left.

        To remove the controller anyway, set allow_ingress_nginx_removal = true.
      EOT
    }
  }
}

# ingress-nginx is only kept so an install that already runs it can be moved off it and then remove
# it. Turning it on where this root has never installed it would add a controller that no instance
# of this release is served through. Same probe as the removal guard above: the Helm release record
# in the controller's namespace. OpenTofu configuration cannot inspect its own prior state, so a
# manual plan can also pass with a same-named foreign release. dcctl checks its effective state
# in the active workspace before it can pass enable_ingress_nginx=true.
resource "terraform_data" "ingress_nginx_first_enable_guard" {
  input = [var.enable_ingress_nginx, local.ingress_nginx_installed]

  lifecycle {
    precondition {
      condition     = !var.enable_ingress_nginx || local.ingress_nginx_installed
      error_message = <<-EOT
        enable_ingress_nginx = true would install ingress-nginx on a cluster that has no
        ingress-nginx release in namespace ${var.ingress_nginx_namespace}. This release no longer installs it: instances are
        served through Traefik and the Gateway API. Leave enable_ingress_nginx = false (the default). An existing
        installation keeps its controller as it is, until it is removed with allow_ingress_nginx_removal = true.
      EOT
    }
  }
}

# Two controllers cannot both hold a node's host ports. Refused here, at PLAN time, rather
# than discovered as a Pending pod and an apply that times out.
resource "terraform_data" "host_port_exclusive" {
  input = [var.enable_ingress_nginx && var.ingress_use_host_port, var.enable_traefik && var.traefik_use_host_port]

  lifecycle {
    precondition {
      condition     = !(var.enable_ingress_nginx && var.ingress_use_host_port && var.enable_traefik && var.traefik_use_host_port)
      error_message = "ingress-nginx (ingress_use_host_port) and Traefik (traefik_use_host_port) cannot both bind the node's host 80/443. Leave traefik_use_host_port false while ingress-nginx is installed: Traefik is then reachable on its NodePort, and the swap to host ports is a separate step."
    }
  }
}

# Observability — kube-prometheus-stack (Prometheus Operator + Prometheus +
# Grafana + Alertmanager). Installs the ServiceMonitor/PrometheusRule CRDs the
# instance chart's metrics.enabled rendering depends on, ahead of the Helm step.
# Default-on (like Postgres/Timescale); set enable_monitoring=false to skip.
module "monitoring" {
  source = "../modules/monitoring"
  count  = var.enable_monitoring ? 1 : 0

  namespace     = var.monitoring_namespace
  chart_version = var.monitoring_chart_version
  slim          = var.monitoring_slim

  unscraped_control_plane = var.monitoring_unscraped_control_plane

  # Export the CloudNativePG Clusters' own status conditions through
  # kube-state-metrics (ADR-020 A1.5). Read from enable_cnpg rather than offered as
  # a preference: with no CNPG CRDs there is nothing to watch, and the alerts that
  # consume these series would load, select nothing and never fire.
  cnpg_cluster_metrics = var.enable_cnpg

  prometheus_retention = var.monitoring_prometheus_retention
  prometheus_storage   = var.monitoring_prometheus_storage
  storage_class        = var.monitoring_storage_class

  # Grafana SSO (ADR-047): operator-tier-only OAuth against user-management + the
  # /grafana ingress. Off unless the bring-up mints a client secret and supplies URLs.
  grafana_oauth_enabled       = var.monitoring_grafana_oauth_enabled
  grafana_oauth_client_id     = var.monitoring_grafana_oauth_client_id
  grafana_oauth_client_secret = var.monitoring_grafana_oauth_client_secret
  grafana_oauth_auth_url      = var.monitoring_grafana_oauth_auth_url
  grafana_oauth_token_url     = var.monitoring_grafana_oauth_token_url
  grafana_oauth_api_url       = var.monitoring_grafana_oauth_api_url
  grafana_root_url            = var.monitoring_grafana_root_url
  grafana_ingress_host        = var.monitoring_grafana_ingress_host
  # The /grafana Ingress follows whichever controller is serving: ingress-nginx while it is
  # installed, Traefik once it is gone. Traefik serves plain Ingress objects of its own class.
  ingress_class = var.enable_ingress_nginx ? var.ingress_class : (local.traefik_on ? module.traefik[0].ingress_class : var.ingress_class)

  # When SSO is on, the monitoring stack ships a /grafana Ingress, which the
  # ingress-nginx admission webhook must validate. Both installs otherwise run in
  # parallel, so the webhook can still be unreachable (connection refused) when the
  # Grafana ingress is created. Serialize monitoring after ingress-nginx — whose
  # helm_release waits for the controller (and thus its admission endpoint) to be
  # ready. The app services avoid this naturally: their ingresses are created in the
  # later helm step, after this apply completes.
  depends_on = [module.ingress_nginx]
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

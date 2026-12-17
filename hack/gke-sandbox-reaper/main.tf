# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# GKE SANDBOX REAPER — the cleanup that cannot be forgotten.
#
# Every GKE cluster in the throwaway sandbox project is deleted by a scheduled job, not by the
# person or probe that created it, once its `ttl` label (epoch seconds) has passed, or when it carries
# no valid one. A ttl granting more than max_ttl_seconds (default 8 hours) past the cluster's creation
# is not valid; no cluster is deleted for its age alone (see reaper.py for the full rule). Probes still tear
# down their own clusters straight after measuring; this is the backstop for a crashed probe, a
# lost terminal, or an agent that ended its turn.
#
#   Cloud Scheduler (every 30 min, OAuth as the reaper SA)
#     -> Cloud Run Admin API jobs.run
#       -> Cloud Run job, running AS the reaper SA, stock pinned Python, program text = reaper.py
#         -> container.googleapis.com list + delete, in var.project only
#
# Identity: one KEYLESS service account, created outside this root by the maintainer, holding
# roles/container.clusterAdmin on the sandbox project. This root grants it exactly one more thing:
# roles/run.invoker on THIS job (so the scheduler, acting as it, may start it). No key is ever
# created; the job gets its token from the metadata server, the scheduler from its service agent.
#
# Apply with short-lived user credentials (never a key file), state kept local and uncommitted:
#   export GOOGLE_OAUTH_ACCESS_TOKEN="$(gcloud auth print-access-token)"
#   tofu init && tofu apply -var project=dc-console-sandbox
# Prove it after any change with the negative control in prove.sh: an already-expired cluster
# must be deleted by a SCHEDULED tick (never a manual run), and a valid one must survive it.
# `python3 reaper.py --self-test` checks the decision table offline, and fails its own planted
# keep-everything and delete-everything defects.
#
# The fleet-s0 premise harness (hack/fleet-s0, FLEET_S0_REAPER=sandbox) refuses to create a
# cluster unless this schedule is ENABLED, aimed at this project, and has recently fired and
# succeeded; every cluster it creates carries a ttl label.

variable "project" {
  description = "The throwaway sandbox project. Every cluster in it is in scope."
  type        = string
}

variable "region" {
  description = "Region of the Cloud Run job and the Scheduler job."
  type        = string
  default     = "us-central1"
}

variable "reaper_service_account" {
  description = "Account id (the part before @) of the pre-existing keyless reaper service account."
  type        = string
  default     = "gke-reaper"
}

variable "schedule" {
  description = "Cron cadence of the sweep, UTC."
  type        = string
  default     = "*/30 * * * *"
}

variable "max_ttl_seconds" {
  description = "Longest life a ttl label may grant, counted from the cluster's creation; a ttl beyond it is invalid and the cluster is deleted."
  type        = number
  default     = 28800
  validation {
    condition     = var.max_ttl_seconds >= 3600 && var.max_ttl_seconds <= 28800
    error_message = "max_ttl_seconds must be between 1 and 8 hours."
  }
}

locals {
  reaper_email = "${var.reaper_service_account}@${var.project}.iam.gserviceaccount.com"
  # Stock image, pinned by digest: no registry of ours, no build step, nothing to drift.
  image = "docker.io/library/python:3.13-slim@sha256:168d3a5d10f2152f8e8d77b6843ac82c22a846cfefeef7afdf9aa630404e82a7"
}

data "google_service_account" "reaper" {
  project    = var.project
  account_id = var.reaper_service_account
}

resource "google_cloud_run_v2_job" "reaper" {
  project             = var.project
  location            = var.region
  name                = "gke-reaper"
  deletion_protection = false
  labels              = { purpose = "gke-reaper" }

  template {
    task_count = 1
    template {
      service_account = data.google_service_account.reaper.email
      max_retries     = 1
      timeout         = "300s"
      containers {
        image   = local.image
        command = ["python3", "-c"]
        args    = [file("${path.module}/reaper.py")]
        env {
          name  = "REAPER_PROJECT"
          value = var.project
        }
        env {
          name  = "REAPER_MAX_TTL_SECONDS"
          value = tostring(var.max_ttl_seconds)
        }
        resources {
          limits = { cpu = "1", memory = "512Mi" }
        }
      }
    }
  }
}

# The scheduler acts as the reaper SA, so the reaper SA must be allowed to start THIS job and nothing
# else: a resource-level grant, not a project role.
resource "google_cloud_run_v2_job_iam_member" "reaper_runs_itself" {
  project  = var.project
  location = var.region
  name     = google_cloud_run_v2_job.reaper.name
  role     = "roles/run.invoker"
  member   = "serviceAccount:${data.google_service_account.reaper.email}"
}

resource "google_cloud_scheduler_job" "reaper" {
  project     = var.project
  region      = var.region
  name        = "gke-reaper"
  description = "Deletes every GKE cluster in ${var.project} whose ttl label is missing, invalid, past, or grants more than ${var.max_ttl_seconds}s."
  schedule    = var.schedule
  time_zone   = "Etc/UTC"
  paused      = false

  attempt_deadline = "180s"
  retry_config {
    retry_count = 3
  }

  http_target {
    http_method = "POST"
    uri         = "https://run.googleapis.com/v2/projects/${var.project}/locations/${var.region}/jobs/${google_cloud_run_v2_job.reaper.name}:run"
    oauth_token {
      service_account_email = data.google_service_account.reaper.email
      scope                 = "https://www.googleapis.com/auth/cloud-platform"
    }
  }

  depends_on = [google_cloud_run_v2_job_iam_member.reaper_runs_itself]
}

output "reaper_email" {
  value = local.reaper_email
}

output "scheduler_job" {
  value = google_cloud_scheduler_job.reaper.id
}

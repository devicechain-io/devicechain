# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

terraform {
  required_version = ">= 1.10"

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.4.0"
    }
  }
}

provider "google" {
  project = var.project
  region  = var.region
}

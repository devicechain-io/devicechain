# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

mock_provider "kubernetes" {
  mock_data "kubernetes_resources" {
    defaults = { objects = [] }
  }
}
mock_provider "helm" {}

variables {
  enable_gateway_api_crds = false
}

run "gateway_controller_is_installed_after_cutover" {
  command = plan

  assert {
    condition     = length(module.traefik) == 1
    error_message = "The default cluster root must install Traefik."
  }
}

run "apply_is_refused_while_the_legacy_release_exists" {
  command         = plan
  expect_failures = [terraform_data.gateway_cutover_required]

  override_data {
    target = data.kubernetes_resources.legacy_ingress_release
    values = { objects = [{ metadata = { name = "sh.helm.release.v1.ingress-nginx.v1" } }] }
  }
}

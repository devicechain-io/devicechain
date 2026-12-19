# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# A release the cluster root did not install, with the name and namespace the upstream quick start
# uses, is not this root's to guard. dcctl says so (ingress_nginx_is_foreign) when the root's state
# does not track the release, and neither guard may then turn it into a failed apply. Runs against
# mocked providers; no cluster is needed. Copied into a throwaway copy of the root by
# hack/check-tofu-module-tests.sh, never run in place.

mock_provider "kubernetes" {
  mock_data "kubernetes_resources" {
    defaults = { objects = [] }
  }
}
mock_provider "helm" {}

variables {
  enable_gateway_api_crds  = false
  enable_ingress_nginx     = false
  ingress_nginx_is_foreign = true
}

# A cluster whose operator installed ingress-nginx by the quick start: a release record of the
# name this root uses, and an Ingress of its class.
override_data {
  target = data.kubernetes_resources.ingress_nginx_release
  values = { objects = [{ metadata = { name = "sh.helm.release.v1.ingress-nginx.v1" } }] }
}

override_data {
  target = data.kubernetes_resources.ingresses_of_the_nginx_class
  values = {
    objects = [
      { metadata = { name = "theirs", namespace = "apps", annotations = {} }, spec = { ingressClassName = "nginx" } },
    ]
  }
}

run "a_foreign_release_of_the_same_name_is_not_guarded_as_ours" {
  command = plan
}

run "a_foreign_release_is_still_guarded_when_it_is_not_declared_foreign" {
  command = plan
  variables {
    ingress_nginx_is_foreign = false
  }
  expect_failures = [terraform_data.ingress_nginx_removal_guard]
}

run "a_release_declared_foreign_cannot_be_enabled" {
  command = plan
  variables {
    enable_ingress_nginx = true
  }
  expect_failures = [terraform_data.ingress_nginx_first_enable_guard]
}

# The root sees Kubernetes release records but cannot inspect its own prior state. With an
# empty state and a same-named record, a manual plan cannot establish that the release is foreign.
run "a_manual_plan_cannot_tell_a_same_named_release_is_foreign" {
  command = plan
  variables {
    ingress_nginx_is_foreign = false
    enable_ingress_nginx     = true
  }

  assert {
    condition     = length(module.ingress_nginx) == 1
    error_message = "A manual plan has only the release record as evidence"
  }
}

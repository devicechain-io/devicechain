# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# The guard refuses an area-bound area on a broker without authentication, and lets every other
# combination through. No providers. Run it with hack/check-tofu-module-tests.sh.

run "an_area_bound_area_without_broker_auth_is_refused" {
  command = plan

  variables {
    area_bound_areas_enabled = ["automation"]
    nats_enable_auth         = false
  }

  expect_failures = [terraform_data.guard]
}

run "an_area_bound_area_with_broker_auth_is_accepted" {
  command = plan

  variables {
    area_bound_areas_enabled = ["automation"]
    nats_enable_auth         = true
  }

  assert {
    condition     = terraform_data.guard.input == tolist(["automation"])
    error_message = "the guard must plan with the area it was given"
  }
}

run "no_area_bound_area_needs_no_broker_auth" {
  command = plan

  variables {
    area_bound_areas_enabled = []
    nats_enable_auth         = false
  }

  assert {
    condition     = length(terraform_data.guard.input) == 0
    error_message = "with no area-bound area the guard must pass whatever the broker does"
  }
}

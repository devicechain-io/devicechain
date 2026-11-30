# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# An area-bound functional area (automation) holds no broker login: what keeps it off the broker
# is the broker refusing a connection that presents none. A broker without authentication accepts
# that connection, so the area is refused before anything is applied. dcctl refuses the same run
# itself; this keeps the rule on a root applied by hand. A module of its own so its rule has a
# `tofu test` (tests/), which the install roots do not run.

variable "area_bound_areas_enabled" {
  description = "The area-bound functional areas the instance deploys."
  type        = list(string)
}

variable "nats_enable_auth" {
  description = "Whether the broker authenticates its clients."
  type        = bool
}

resource "terraform_data" "guard" {
  input = var.area_bound_areas_enabled

  lifecycle {
    precondition {
      condition     = length(var.area_bound_areas_enabled) == 0 || var.nats_enable_auth
      error_message = <<-EOT
        area_bound_areas_enabled names ${join(", ", var.area_bound_areas_enabled)}, but
        nats_enable_auth is false. An area-bound area holds no broker login and relies on the
        broker refusing any connection that presents none; a broker without authentication
        accepts it. Enable broker authentication (dcctl bootstrap does), or leave the area
        disabled.
      EOT
    }
  }
}

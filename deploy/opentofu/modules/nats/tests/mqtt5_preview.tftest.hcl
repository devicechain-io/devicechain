# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

mock_provider "helm" {}
mock_provider "kubernetes" {}

variables {
  namespace             = "dci-test"
  server_image_tag      = "v0.0.0-test"
  enable_tls            = false
  enable_auth           = true
  callout_issuer_public = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
  login_password_bcrypts = {
    "dc-broker-admin-g1" = "$2a$10$brokeradminbrokeradminbUABCDEFGHIJKLMNOPQRSTUVWXYZ012"
  }
  # The one addition since that release: every broker projects its pod UID. It is cut out
  # of the rendered bytes, so any other difference still changes the hash.
  pod_uid_patch = "  - \"op\": \"add\"\n    \"path\": \"/env/-\"\n    \"value\":\n      \"name\": \"DC_BROKER_POD_UID\"\n      \"valueFrom\":\n        \"fieldRef\":\n          \"fieldPath\": \"metadata.uid\"\n"
  service_users = <<-EOT
    {"APP": {
      "dc_service": {"publish": {"deny": ["*.*.devices.*.events"]}},
      "dc-broker-admin-g1": {"publish": {"allow": ["$JS.API.>"]}}
    }}
  EOT
}

run "fresh_off_has_no_preview_accounts" {
  command = plan

  # Hash the raw values handed to the broker chart. The reference bytes were rendered
  # by the v1.13.0-rc.4 module with the same inputs, except the broker-admin fixture hash, which was lengthened to a
  # complete bcrypt hash (the module now refuses a malformed one); the validation does not touch the rendered bytes.
  assert {
    condition     = sha256(replace(helm_release.nats.values[0], var.pod_uid_patch, "")) == "fdca9b20e259595a91e8a7d9342a22e636d5d7ff0587b077d76892ad1c47d585"
    error_message = "The broker chart values with Preview off differ from v1.13.0-rc.4."
  }

  assert {
    condition     = jsonencode(keys(yamldecode(helm_release.nats.values[0]).config.merge.accounts)) == jsonencode(["APP", "SYS"])
    error_message = "A fresh broker with Preview off must render only its existing accounts."
  }
}

run "upgrade_off_keeps_shared_app_grant" {
  command = plan

  variables {
    service_password_bcrypt = "$2a$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
  }

  assert {
    condition     = sha256(replace(helm_release.nats.values[0], var.pod_uid_patch, "")) == "b408e2a291e0c0e4946cc5232044fe9e158d111d8b21a9bc11dc43972b6b92b2"
    error_message = "The broker chart values for a shared-login upgrade with Preview off differ from v1.13.0-rc.4."
  }

  assert {
    condition     = jsonencode(keys(yamldecode(helm_release.nats.values[0]).config.merge.accounts)) == jsonencode(["APP", "SYS"])
    error_message = "A v1.12 broker upgrade with Preview off must render only its existing accounts."
  }

  assert {
    condition     = yamldecode(helm_release.nats.values[0]).config.merge.accounts.APP.users[0].permissions.publish.deny == ["*.*.devices.*.events"]
    error_message = "The overlapping dc_service user must keep its existing deny list."
  }
}

run "publisher_observer_only_with_credential" {
  command = plan

  variables {
    observer_password_bcrypt = "$2a$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
    service_users            = <<-EOT
      {
        "APP": {"dc-broker-admin-g1": {"publish": {"allow": ["$JS.API.>"]}}},
        "SYS": {"dc_observer": {"publish": {"allow": ["report"]}, "subscribe": {"allow": ["_INBOX_dc_observer.>"]}}}
      }
    EOT
  }

  assert {
    condition = (
      one(local.auth_merge_content.accounts.SYS.users).user == "dc_observer" &&
      one(local.auth_merge_content.accounts.SYS.users).permissions.publish.allow == ["report"] &&
      one(local.auth_merge_content.accounts.SYS.users).permissions.subscribe.allow == ["_INBOX_dc_observer.>"] &&
      one(local.auth_merge_content.accounts.SYS.users).allowed_connection_types == ["STANDARD"] &&
      contains(local.auth_merge_content.authorization.auth_callout.auth_users, "dc_observer")
    )
    error_message = "The observer must use its own restricted SYS login and bypass the device callout."
  }
}

run "reject_unrestricted_observer" {
  command = plan

  variables {
    observer_password_bcrypt = "$2a$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
  }

  expect_failures = [helm_release.nats]
}

run "preview_uses_separate_accounts" {
  command = plan

  variables {
    mqtt_capable_users = []
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2a$04$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-preview-worker-g1"   = "$2a$31$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
    service_users = <<-EOT
      {"APP":{"dc-broker-admin-g1":{"publish":{"allow":["$JS.API.>"]}}},
       "MQTT5_PREVIEW":{
        "dc-mqtt5-preview-listener-g1":{"publish":{"allow":["$DC.inst.mqtt5q.events.*.devices.*.events"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-listener.>"]}},
        "dc-mqtt5-preview-worker-g1":{"publish":{"allow":["$JS.API.CONSUMER.MSG.NEXT.inst_mqtt5q-events-g1.d"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-worker.>"]}}},
       "MQTT5_OPS":{"dc-mqtt5-ops-g1":{"publish":{"allow":["$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"]},"subscribe":{"allow":["_INBOX_mqtt5-ops.>"]}}}}
    EOT
  }

  assert {
    condition = [
      for u in yamldecode(helm_release.nats.values[0]).config.merge.accounts.MQTT5_PREVIEW.users : u.user
    ] == ["dc-mqtt5-preview-listener-g1", "dc-mqtt5-preview-worker-g1"]
    error_message = "The Preview account must hold exactly its two runtime users."
  }

  assert {
    condition = alltrue([
      for u in yamldecode(helm_release.nats.values[0]).config.merge.accounts.MQTT5_PREVIEW.users :
      u.allowed_connection_types == ["STANDARD"] && contains(yamldecode(helm_release.nats.values[0]).config.merge.authorization.auth_callout.auth_users, u.user)
    ])
    error_message = "Both runtime logins must use standard NATS and bypass device authorization."
  }

  assert {
    condition     = !can(yamldecode(helm_release.nats.values[0]).config.merge.accounts.APP.imports)
    error_message = "APP must have no Preview imports."
  }

  assert {
    condition     = yamldecode(helm_release.nats.values[0]).config.merge.accounts.MQTT5_PREVIEW.exports[0].accounts == ["MQTT5_OPS"]
    error_message = "Only Ops may import the named Preview service."
  }

  assert {
    condition     = yamldecode(helm_release.nats.values[0]).config.merge.accounts.MQTT5_OPS.imports[0].service.subject == "$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"
    error_message = "Ops must import the exact generated service."
  }

  assert {
    condition     = yamldecode(helm_release.nats.values[0]).config.merge.accounts.MQTT5_OPS.imports[0].to == "$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"
    error_message = "Ops must reach the imported service through its own API prefix."
  }
}

run "missing_preview_permissions_are_refused" {
  command = plan

  variables {
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2a$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-preview-worker-g1"   = "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
  }

  expect_failures = [helm_release.nats]
}

# A present but EMPTY block ({}) is unrestricted to nats-server: refused like a missing one.
run "empty_preview_permissions_are_refused" {
  command = plan

  variables {
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2a$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-preview-worker-g1"   = "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
    service_users = <<-EOT
      {"APP":{"dc-broker-admin-g1":{"publish":{"allow":["$JS.API.>"]}}},
       "MQTT5_PREVIEW":{
        "dc-mqtt5-preview-listener-g1":{},
        "dc-mqtt5-preview-worker-g1":{"publish":{"allow":["$JS.API.CONSUMER.MSG.NEXT.inst_mqtt5q-events-g1.d"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-worker.>"]}}},
       "MQTT5_OPS":{"dc-mqtt5-ops-g1":{"publish":{"allow":["$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"]},"subscribe":{"allow":["_INBOX_mqtt5-ops.>"]}}}}
    EOT
  }

  expect_failures = [helm_release.nats]
}

# A block with no subscribe list leaves subscribe unrestricted: refused.
run "one_sided_preview_permissions_are_refused" {
  command = plan

  variables {
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2a$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-preview-worker-g1"   = "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
    service_users = <<-EOT
      {"APP":{"dc-broker-admin-g1":{"publish":{"allow":["$JS.API.>"]}}},
       "MQTT5_PREVIEW":{
        "dc-mqtt5-preview-listener-g1":{"publish":{"allow":["$DC.inst.mqtt5q.events.*.devices.*.events"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-listener.>"]}},
        "dc-mqtt5-preview-worker-g1":{"publish":{"allow":["$JS.API.CONSUMER.MSG.NEXT.inst_mqtt5q-events-g1.d"]}}},
       "MQTT5_OPS":{"dc-mqtt5-ops-g1":{"publish":{"allow":["$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"]},"subscribe":{"allow":["_INBOX_mqtt5-ops.>"]}}}}
    EOT
  }

  expect_failures = [helm_release.nats]
}

# A block with no publish list leaves publish unrestricted: refused.
run "publish_less_preview_permissions_are_refused" {
  command = plan

  variables {
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2a$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-preview-worker-g1"   = "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
    service_users = <<-EOT
      {"APP":{"dc-broker-admin-g1":{"publish":{"allow":["$JS.API.>"]}}},
       "MQTT5_PREVIEW":{
        "dc-mqtt5-preview-listener-g1":{"subscribe":{"allow":["_INBOX_mqtt5-preview-listener.>"]}},
        "dc-mqtt5-preview-worker-g1":{"publish":{"allow":["$JS.API.CONSUMER.MSG.NEXT.inst_mqtt5q-events-g1.d"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-worker.>"]}}},
       "MQTT5_OPS":{"dc-mqtt5-ops-g1":{"publish":{"allow":["$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"]},"subscribe":{"allow":["_INBOX_mqtt5-ops.>"]}}}}
    EOT
  }

  expect_failures = [helm_release.nats]
}

# "$2a$listener" is not a bcrypt hash to nats-server, which would compare it as a PLAINTEXT password: refused.
run "malformed_preview_hash_is_refused" {
  command = plan

  variables {
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2a$listener"
        "dc-mqtt5-preview-worker-g1"   = "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
    service_users = <<-EOT
      {"APP":{"dc-broker-admin-g1":{"publish":{"allow":["$JS.API.>"]}}},
       "MQTT5_PREVIEW":{
        "dc-mqtt5-preview-listener-g1":{"publish":{"allow":["$DC.inst.mqtt5q.events.*.devices.*.events"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-listener.>"]}},
        "dc-mqtt5-preview-worker-g1":{"publish":{"allow":["$JS.API.CONSUMER.MSG.NEXT.inst_mqtt5q-events-g1.d"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-worker.>"]}}},
       "MQTT5_OPS":{"dc-mqtt5-ops-g1":{"publish":{"allow":["$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"]},"subscribe":{"allow":["_INBOX_mqtt5-ops.>"]}}}}
    EOT
  }

  expect_failures = [helm_release.nats]
}

# A $2a$NN$ prefix with a truncated body is not a complete hash: refused.
run "short_preview_hash_is_refused" {
  command = plan

  variables {
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2a$10$tooshort"
        "dc-mqtt5-preview-worker-g1"   = "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
    service_users = <<-EOT
      {"APP":{"dc-broker-admin-g1":{"publish":{"allow":["$JS.API.>"]}}},
       "MQTT5_PREVIEW":{
        "dc-mqtt5-preview-listener-g1":{"publish":{"allow":["$DC.inst.mqtt5q.events.*.devices.*.events"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-listener.>"]}},
        "dc-mqtt5-preview-worker-g1":{"publish":{"allow":["$JS.API.CONSUMER.MSG.NEXT.inst_mqtt5q-events-g1.d"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-worker.>"]}}},
       "MQTT5_OPS":{"dc-mqtt5-ops-g1":{"publish":{"allow":["$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"]},"subscribe":{"allow":["_INBOX_mqtt5-ops.>"]}}}}
    EOT
  }

  expect_failures = [helm_release.nats]
}

# A complete $2x$ hash is one nats-server takes, but dcctl cannot read it back from the deployed broker
# (brokerHashPair: a, b, y), so the next upgrade would fail: refused at render.
run "x_variant_preview_hash_is_refused" {
  command = plan

  variables {
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2x$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-preview-worker-g1"   = "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
    service_users = <<-EOT
      {"APP":{"dc-broker-admin-g1":{"publish":{"allow":["$JS.API.>"]}}},
       "MQTT5_PREVIEW":{
        "dc-mqtt5-preview-listener-g1":{"publish":{"allow":["$DC.inst.mqtt5q.events.*.devices.*.events"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-listener.>"]}},
        "dc-mqtt5-preview-worker-g1":{"publish":{"allow":["$JS.API.CONSUMER.MSG.NEXT.inst_mqtt5q-events-g1.d"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-worker.>"]}}},
       "MQTT5_OPS":{"dc-mqtt5-ops-g1":{"publish":{"allow":["$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"]},"subscribe":{"allow":["_INBOX_mqtt5-ops.>"]}}}}
    EOT
  }

  expect_failures = [helm_release.nats]
}

run "preview_hash_cost_03_is_refused" {
  command = plan

  variables {
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2a$03$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-preview-worker-g1"   = "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
    service_users = <<-EOT
      {"APP":{"dc-broker-admin-g1":{"publish":{"allow":["$JS.API.>"]}}},
       "MQTT5_PREVIEW":{
        "dc-mqtt5-preview-listener-g1":{"publish":{"allow":["$DC.inst.mqtt5q.events.*.devices.*.events"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-listener.>"]}},
        "dc-mqtt5-preview-worker-g1":{"publish":{"allow":["$JS.API.CONSUMER.MSG.NEXT.inst_mqtt5q-events-g1.d"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-worker.>"]}}},
       "MQTT5_OPS":{"dc-mqtt5-ops-g1":{"publish":{"allow":["$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"]},"subscribe":{"allow":["_INBOX_mqtt5-ops.>"]}}}}
    EOT
  }

  expect_failures = [helm_release.nats]
}

run "preview_hash_cost_32_is_refused" {
  command = plan

  variables {
    mqtt5_preview = {
      passwords = {
        "dc-mqtt5-preview-listener-g1" = "$2a$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-preview-worker-g1"   = "$2a$32$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
        "dc-mqtt5-ops-g1"              = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
      }
      admin_subjects = ["$JS.API.STREAM.INFO.inst_mqtt5q-events-g1"]
    }
    service_users = <<-EOT
      {"APP":{"dc-broker-admin-g1":{"publish":{"allow":["$JS.API.>"]}}},
       "MQTT5_PREVIEW":{
        "dc-mqtt5-preview-listener-g1":{"publish":{"allow":["$DC.inst.mqtt5q.events.*.devices.*.events"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-listener.>"]}},
        "dc-mqtt5-preview-worker-g1":{"publish":{"allow":["$JS.API.CONSUMER.MSG.NEXT.inst_mqtt5q-events-g1.d"]},"subscribe":{"allow":["_INBOX_mqtt5-preview-worker.>"]}}},
       "MQTT5_OPS":{"dc-mqtt5-ops-g1":{"publish":{"allow":["$MQTT5.API.STREAM.INFO.inst_mqtt5q-events-g1"]},"subscribe":{"allow":["_INBOX_mqtt5-ops.>"]}}}}
    EOT
  }

  expect_failures = [helm_release.nats]
}

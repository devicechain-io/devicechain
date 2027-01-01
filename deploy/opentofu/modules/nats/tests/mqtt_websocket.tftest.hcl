# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

mock_provider "helm" {}
mock_provider "kubernetes" {}

variables {
  namespace               = "dci-test"
  server_image_tag        = "v0.0.0-test"
  enable_tls              = false
  enable_auth             = true
  ha                      = false
  mqtt_capable_users      = ["dc_service"]
  callout_issuer_public   = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
  service_password_bcrypt = "$2a$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
  service_users           = "{\"APP\":{\"dc_service\":{\"publish\":{\"deny\":[\"x\"]}}}}"
}

run "off_by_default" {
  command = plan

  assert {
    condition     = !can(yamldecode(helm_release.nats.values[0]).config.merge.websocket)
    error_message = "The default broker must omit the websocket listener."
  }

  assert {
    condition     = length(kubernetes_service_v1.mqtt_websocket) == 0 && length(kubernetes_network_policy_v1.mqtt_websocket) == 0
    error_message = "Preview off must add no Service or ingress policy."
  }
}

run "authenticated_listener" {
  command = plan

  variables {
    mqtt_websocket        = true
    mqtt_websocket_origin = "https://devices.example.org"
  }

  assert {
    condition = yamldecode(helm_release.nats.values[0]).config.merge.websocket == {
      port              = 8083
      no_tls            = true
      allowed_origins   = ["https://devices.example.org"]
      handshake_timeout = "5s"
    }
    error_message = "The internal listener must enforce the exact HTTPS origin and bound the upgrade."
  }

  assert {
    condition     = yamldecode(helm_release.nats.values[0]).config.merge.accounts.APP.users[0].allowed_connection_types == ["STANDARD", "MQTT"]
    error_message = "The static MQTT login must keep its existing transports."
  }

  assert {
    condition = (
      kubernetes_service_v1.mqtt_websocket[0].spec[0].type == "ClusterIP" &&
      kubernetes_service_v1.mqtt_websocket[0].spec[0].port[0].port == 8083 &&
      kubernetes_service_v1.mqtt_websocket[0].spec[0].port[0].target_port == "8083" &&
      kubernetes_service_v1.mqtt_websocket[0].spec[0].selector == kubernetes_network_policy_v1.mqtt_websocket[0].spec[0].pod_selector[0].match_labels
    )
    error_message = "Only a ClusterIP may target the protected broker pods on 8083."
  }

  assert {
    condition = (
      length(kubernetes_network_policy_v1.mqtt_websocket[0].spec[0].ingress) == 2 &&
      alltrue([for rule in kubernetes_network_policy_v1.mqtt_websocket[0].spec[0].ingress :
        length(rule.ports) > 0 && (length(rule.from) == 0 ?
          toset([for p in rule.ports : p.port]) == toset(["1883", "4222", "6222", "7777", "7778", "8222"]) :
          length(rule.ports) == 1 && one(rule.ports).port == "8083" &&
          one(rule.from).namespace_selector[0].match_labels["kubernetes.io/metadata.name"] == "traefik" &&
          one(rule.from).pod_selector[0].match_labels["app.kubernetes.io/name"] == "traefik" &&
          one(rule.from).pod_selector[0].match_labels["app.kubernetes.io/instance"] == "traefik-traefik"
        )
      ])
    )
    error_message = "Only the Gateway controller pods may reach 8083. Preserve existing broker traffic."
  }
}

run "auth_required" {
  command = plan

  variables {
    mqtt_websocket          = true
    mqtt_websocket_origin   = "https://devices.example.org"
    enable_auth             = false
    callout_issuer_public   = ""
    service_password_bcrypt = ""
  }

  expect_failures = [helm_release.nats]
}

run "unrestricted_static_users_refused" {
  command = plan

  variables {
    mqtt_websocket        = true
    mqtt_websocket_origin = "https://devices.example.org"
    mqtt_capable_users    = null
  }

  expect_failures = [helm_release.nats]
}

run "missing_origin_refused" {
  command = plan

  variables {
    mqtt_websocket = true
  }

  expect_failures = [helm_release.nats]
}

run "wildcard_origin_refused" {
  command = plan

  variables {
    mqtt_websocket        = true
    mqtt_websocket_origin = "https://*.example.org"
  }

  expect_failures = [helm_release.nats]
}

---
section: whats-new
---

## en

- **An alert before the MQTT session bucket fills.** The `dc_mqtt_session_discriminators` key-value bucket records the suffixed client ids each device has used, and its entries do not expire. When it is full, every device connecting with a client id it has not used before is refused, on every tenant. device-management now reports how full the bucket is as `devicechain_devicemanagement_callout_session_index_fill_ratio` (0 to 1, against its byte ceiling), and counts the samples that could not read it on `devicechain_devicemanagement_callout_session_index_sample_failures_total`. The new `DeviceMqttSessionIndexNearFull` alert fires when the bucket has been over 80% full for 15 minutes. To make room, raise `instance.config.infrastructure.nats.kvStateMaxBytes`.

## es

- **Una alerta antes de que se llene el bucket de sesiones MQTT.** El bucket clave-valor `dc_mqtt_session_discriminators` registra los client ids con sufijo que ha usado cada dispositivo, y sus entradas no caducan. Cuando está lleno, se rechaza a todo dispositivo que se conecte con un client id que no había usado antes, en todos los tenants. device-management informa ahora de cuánto está lleno el bucket en `devicechain_devicemanagement_callout_session_index_fill_ratio` (de 0 a 1, respecto a su límite de bytes), y cuenta las muestras que no pudieron leerlo en `devicechain_devicemanagement_callout_session_index_sample_failures_total`. La nueva alerta `DeviceMqttSessionIndexNearFull` se dispara cuando el bucket lleva 15 minutos por encima del 80 % de su capacidad. Para hacer sitio, aumente `instance.config.infrastructure.nats.kvStateMaxBytes`.

## zh-CN

- **MQTT 会话 bucket 写满之前发出告警。** 键值 bucket `dc_mqtt_session_discriminators` 记录每台设备用过的带后缀 client id，其中的条目不会过期。它写满后，所有租户中使用之前未用过的 client id 连接的设备都会被拒绝。device-management 现在以 `devicechain_devicemanagement_callout_session_index_fill_ratio`（0 到 1，相对于其字节上限）报告该 bucket 的填充程度，并以 `devicechain_devicemanagement_callout_session_index_sample_failures_total` 统计无法读取它的采样次数。新告警 `DeviceMqttSessionIndexNearFull` 会在该 bucket 填充超过 80% 并持续 15 分钟时触发。要腾出空间，请调大 `instance.config.infrastructure.nats.kvStateMaxBytes`。

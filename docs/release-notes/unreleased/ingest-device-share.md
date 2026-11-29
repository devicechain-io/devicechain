---
section: before-upgrade
---

## en

- **One device can no longer use up its tenant's whole ingest ceiling.** On the platform MQTT and NATS broker, each device is now limited to a share of its tenant's ceiling, half of it by default, so one device sending far faster than the rest no longer causes its tenant's other devices to be shed. Traffic above a device's share is dropped and counted on `total_msg_device_share_limited`. A fleet of ordinary devices is unaffected. A tenant whose traffic comes mostly from one or two devices may now be shed sooner. To keep the previous behaviour, set `ingestRateLimit.deviceShare: 1` in the `event-sources` configuration. Set the key only once every `event-sources` pod runs this release, because an earlier release does not recognize it and refuses to start. See [One device's share of the ceiling](../concepts/governance.md#device-share).

## es

- **Un dispositivo ya no puede agotar todo el límite de ingesta de su inquilino.** En el broker MQTT y NATS de la plataforma, cada dispositivo queda ahora limitado a una parte del límite de su inquilino, la mitad por defecto, de modo que un dispositivo que envía mucho más rápido que los demás ya no provoca que se descarte el tráfico de los otros dispositivos del inquilino. El tráfico que supera la parte de un dispositivo se descarta y se cuenta en `total_msg_device_share_limited`. Una flota de dispositivos normales no se ve afectada. Un inquilino cuyo tráfico procede sobre todo de uno o dos dispositivos puede ver descartes antes. Para conservar el comportamiento anterior, configura `ingestRateLimit.deviceShare: 1` en la configuración de `event-sources`. Configura la clave solo cuando todos los pods de `event-sources` ejecuten esta versión, porque una versión anterior no la reconoce y se niega a arrancar. Consulta [La parte de un dispositivo en el límite](../concepts/governance.md#device-share).

## zh-CN

- **单个设备不再能耗尽其租户的全部接入限额。** 在平台的 MQTT 和 NATS 代理上，每个设备现在被限制在其租户限额的一个份额内（默认为一半），因此一个发送速度远超其他设备的设备不再导致该租户其他设备的流量被削减。超出设备份额的流量会被丢弃，并计入 `total_msg_device_share_limited`。普通设备组成的设备群不受影响。流量主要来自一两个设备的租户，可能会更早被削减。如需保留以前的行为，请在 `event-sources` 配置中设置 `ingestRateLimit.deviceShare: 1`。请仅在所有 `event-sources` pod 都运行此版本后再设置该键，因为早期版本无法识别它并会拒绝启动。参见[单个设备在限额中的份额](../concepts/governance.md#device-share)。

---
section: whats-new
---

## en

- **MQTT over WebSocket (Preview)** lets browsers and devices publish readings at `wss://HOST/mqtt` using a device access token or password. The feature is off by default. On an instance with an HTTPS Gateway and a full DNS name, run `dcctl upgrade <provider> <instance> --mqtt-websocket` to enable it. The device’s **Send data** panel then shows the address under **MQTT**.

## es

- **MQTT sobre WebSocket (vista previa)** permite que los navegadores y dispositivos publiquen lecturas en `wss://HOST/mqtt` con un token de acceso o una contraseña del dispositivo. La función está desactivada de forma predeterminada. Si la instancia tiene una puerta de enlace HTTPS y un nombre DNS completo, ejecuta `dcctl upgrade <provider> <instance> --mqtt-websocket` para activarla. La dirección aparecerá en **Enviar datos** del dispositivo al elegir **MQTT**.

## zh-CN

- **通过 WebSocket 连接 MQTT（预览）** 支持浏览器和设备使用设备访问令牌或密码向 `wss://HOST/mqtt` 发布读数。此功能默认关闭。如果实例已有 HTTPS 网关和完整的 DNS 名称，运行 `dcctl upgrade <provider> <instance> --mqtt-websocket` 即可启用。启用后，在设备页面的**发送数据**中选择 **MQTT** 即可查看地址。

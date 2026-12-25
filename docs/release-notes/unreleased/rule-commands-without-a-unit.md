---
section: whats-new
order: 131
---

## en

- **Rule commands keep working when a reading names no physical unit.** A rule that fires from ordinary MQTT readings, a group of devices or a silence that no reading started still sends its command: to the original device, and to a replacement only when the rule was triggered at least a minute after the replacement took over command delivery. For a silence, the time that counts is when the reading that started it was received, not when the rule fired. After a replacement, a reading that the old device sent with QoS 2, or that your own broker held back, can still start a rule for the new device.

## es

- **Los comandos de las reglas siguen funcionando cuando una lectura no identifica ninguna unidad física.** Una regla que se activa con lecturas MQTT ordinarias, con un grupo de dispositivos o con un silencio que ninguna lectura inició sigue enviando su comando: al dispositivo original, y a un reemplazo solo cuando la regla se activó al menos un minuto después de que el reemplazo asumiera la entrega de comandos. Para un silencio, el momento que cuenta es cuando se recibió la lectura que lo inició, no cuando se activó la regla. Tras una sustitución, una lectura que la unidad anterior envió con QoS 2, o que tu propio broker retuvo, todavía puede activar una regla para la unidad nueva.

## zh-CN

- **当读数未指明物理设备时，规则命令仍然有效。** 由普通 MQTT 读数、设备组，或并非由任何读数开始的静默所触发的规则仍会发送命令：发给原设备；对于替换设备，仅当规则的触发时间比替换设备接管命令下发至少晚一分钟时才发送。对于静默，以开启该静默的读数的接收时间为准，而不是规则触发的时间。更换之后，旧设备以 QoS 2 发送的读数，或被您自己的代理（broker）滞留的读数，仍可能为新设备触发规则。

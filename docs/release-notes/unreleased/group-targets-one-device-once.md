---
section: whats-new
---

## en

- **A device in a static group is a command target once.** `resolveDeviceGroupTargets` returned a
  device once for every membership relationship that named it, so a device added to the same
  static group twice, under two relationship tokens, appeared twice in the group's targets. It now
  appears once, with the device's own token. Dynamic groups were not affected.

## es

- **Un dispositivo de un grupo estático es destino de comandos una sola vez.**
  `resolveDeviceGroupTargets` devolvía un dispositivo una vez por cada relación de pertenencia que
  lo nombraba, de modo que un dispositivo añadido dos veces al mismo grupo estático, con dos tokens
  de relación, aparecía dos veces entre los destinos del grupo. Ahora aparece una sola vez, con el
  token propio del dispositivo. Los grupos dinámicos no estaban afectados.

## zh-CN

- **静态组中的设备只作为一次命令目标。** `resolveDeviceGroupTargets` 过去会为每一条指向某设备的成员关系
  各返回一次该设备，因此以两个关系令牌两次加入同一静态组的设备，会在该组的目标中出现两次。现在它只出现一次，
  并使用设备自身的令牌。动态组不受影响。

---
section: before-upgrade
---

## en

- **Device event timestamps.** Before upgrading, reduce `maxEventFutureSkewSeconds` if it exceeds 9,223,372,036 seconds. Larger values can overflow and disable the limit on future timestamps. Device management now rejects them at startup. Omit the setting to use the 300-second default.

## es

- **Marcas de tiempo de los eventos de dispositivos.** Antes de actualizar, reduzca `maxEventFutureSkewSeconds` si supera los 9.223.372.036 segundos. Los valores mayores pueden provocar un desbordamiento y desactivar el límite para las marcas de tiempo futuras. El servicio de gestión de dispositivos ahora los rechaza al iniciarse. Omita el ajuste para usar el valor predeterminado de 300 segundos.

## zh-CN

- **设备事件时间戳。** 如果 `maxEventFutureSkewSeconds` 超过 9,223,372,036 秒，请在升级前调低该值。过大的值可能导致溢出，使未来时间戳的限制失效。设备管理服务现在会在启动时拒绝此类值。省略该设置即可使用默认值 300 秒。

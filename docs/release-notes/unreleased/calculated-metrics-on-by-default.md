---
section: before-upgrade
order: 8
---

## en

- **Calculated metrics are on by default.** A tier that does not set **Calculated metrics per
  profile** (`calculatedMetricsPerProfile`) now allows 8 per profile instead of none. A tier set to
  `0` stays off, and a tier with its own number keeps it. Nothing is computed or stored until
  someone publishes a profile with a formula; each calculated metric then stores one more
  measurement for every reading it applies to, so size the event store for it. To keep them off,
  set the value to `0` on the tier before you upgrade.

## es

- **Las métricas calculadas están activadas por defecto.** Un nivel que no define **Métricas
  calculadas por perfil** (`calculatedMetricsPerProfile`) permite ahora 8 por perfil en lugar de
  ninguna. Un nivel con `0` sigue desactivado, y uno con su propio número lo conserva. No se calcula
  ni se almacena nada hasta que alguien publica un perfil con una fórmula; entonces cada métrica
  calculada almacena una medición más por cada lectura a la que se aplica, así que dimensiona el
  almacén de eventos. Para mantenerlas desactivadas, pon el valor `0` en el nivel antes de actualizar.

## zh-CN

- **计算指标默认开启。** 未设置**每个配置文件的计算指标数**（`calculatedMetricsPerProfile`）的套餐等级，现在允许每个
  配置文件发布 8 个，而不是 0 个。设为 `0` 的套餐等级保持关闭，已设置具体数量的套餐等级保持原值。在有人发布含公式的
  配置文件之前，不会计算或存储任何内容；之后每个计算指标会为其适用的每次读数多存储一项测量值，请据此规划事件存储容量。
  若要保持关闭，请在升级前将该套餐等级的值设为 `0`。

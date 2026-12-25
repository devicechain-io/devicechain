---
section: whats-new
---

## en

- **Formulas over time (Preview).** A calculated metric can read the recent past of the same device
  with `window.avg`, `window.min`, `window.max`, `window.change` and `window.last`, for example
  `temp - window.avg(temp, "10m")`, and can combine metrics a device sends in separate messages. The
  Console checks such a formula against typed values and against recorded readings. Its values are
  worked out when the reading arrives, are used by charts and detection rules, and cannot be
  backfilled. A late reading counts from then on; values already given are not corrected. Publish such
  a formula only after the upgrade of every service has finished: an `event-processing` pod of the
  previous version computes no such values, drops the recent past, and gives the stored ones to rules
  as readings of their own. Do not upgrade with `--skip-infrastructure`: `event-processing` needs a
  broker permission this release adds. Without it these values are used by rules but not stored. The
  recent past of one tenant's devices may take up 8 MiB; the event-processing setting
  `maxWindowBytesPerTenant` raises it. See
  [Time functions](../user-guide/calculated-metrics.md#time-functions).

## es

- **Fórmulas sobre el tiempo (vista previa).** Una métrica calculada puede leer el pasado reciente del
  mismo dispositivo con `window.avg`, `window.min`, `window.max`, `window.change` y `window.last`, por
  ejemplo `temp - window.avg(temp, "10m")`, y puede combinar métricas que un dispositivo envía en
  mensajes separados. La consola comprueba esa fórmula con valores escritos a mano y con lecturas
  registradas. Sus valores se obtienen cuando llega la lectura, se usan en gráficos y reglas de
  detección, y no se pueden rellenar. Una lectura tardía cuenta desde ese momento; los valores ya dados
  no se corrigen. Publica una fórmula así solo cuando haya terminado la actualización de todos los
  servicios: un pod de `event-processing` de la versión anterior no calcula esos valores, descarta el
  pasado reciente y entrega los almacenados a las reglas como lecturas propias. No actualices con
  `--skip-infrastructure`: `event-processing` necesita un permiso del broker que añade esta versión. Sin
  él, las reglas usan estos valores pero no se almacenan. El pasado reciente de los dispositivos de un
  inquilino puede ocupar 8 MiB; el ajuste `maxWindowBytesPerTenant` de event-processing lo sube. Consulta
  [Funciones de tiempo](../user-guide/calculated-metrics.md#time-functions).

## zh-CN

- **基于时间的公式（预览）。** 计算指标可以用 `window.avg`、`window.min`、`window.max`、`window.change` 和
  `window.last` 读取同一设备最近一段时间的数据，例如 `temp - window.avg(temp, "10m")`，还可以组合设备分开发送的指标。
  控制台可以用手工输入的值和已记录的上报检查这样的公式。它的值在上报到达时计算，可用于图表和检测规则，但无法回填。
  迟到的上报从到达时起计入，已经给出的值不会被更正。请在所有服务升级完成之后再发布这样的公式：旧版本的
  `event-processing` pod 不计算这样的值，会丢弃最近一段时间的数据，并把已存储的值当作单独的读数交给规则。不要使用
  `--skip-infrastructure` 升级：`event-processing` 需要本版本新增的一项消息代理权限。没有它，规则会使用这些值，但它们不会被存储。
  一个租户的设备最近一段时间的数据最多可占用 8 MiB；event-processing 的 `maxWindowBytesPerTenant` 设置可以提高该值。参见
  [时间函数](../user-guide/calculated-metrics.md#time-functions)。

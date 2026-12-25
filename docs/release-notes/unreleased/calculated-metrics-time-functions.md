---
section: whats-new
---

## en

- **Formulas over time (Preview).** A calculated metric can read the recent past of the same device
  with `window.avg`, `window.min`, `window.max`, `window.change` and `window.last`, for example
  `temp - window.avg(temp, "10m")`, and can combine metrics a device sends in separate messages. The
  Console checks such a formula against typed values and against recorded readings. Its values appear
  a few seconds after the reading, work in charts and detection rules like any other, and cannot be
  backfilled. Before publishing one, finish the upgrade of every service, and do not upgrade with
  `--skip-infrastructure`: `event-processing` needs a broker permission this release adds, and
  without it these values are dropped. See
  [Time functions](../user-guide/calculated-metrics.md#time-functions).

## es

- **Fórmulas sobre el tiempo (vista previa).** Una métrica calculada puede leer el pasado reciente del
  mismo dispositivo con `window.avg`, `window.min`, `window.max`, `window.change` y `window.last`, por
  ejemplo `temp - window.avg(temp, "10m")`, y puede combinar métricas que un dispositivo envía en
  mensajes separados. La consola comprueba esa fórmula con valores escritos a mano y con lecturas
  registradas. Sus valores aparecen unos segundos después de la lectura, funcionan en gráficos y
  reglas de detección como cualquier otro, y no se pueden rellenar. Antes de publicar una, termina la
  actualización de todos los servicios y no actualices con `--skip-infrastructure`:
  `event-processing` necesita un permiso del broker que añade esta versión, y sin él estos valores se
  descartan. Consulta
  [Funciones de tiempo](../user-guide/calculated-metrics.md#time-functions).

## zh-CN

- **基于时间的公式（预览）。** 计算指标可以用 `window.avg`、`window.min`、`window.max`、`window.change` 和
  `window.last` 读取同一设备最近一段时间的数据，例如 `temp - window.avg(temp, "10m")`，还可以组合设备分开发送的指标。
  控制台可以用手工输入的值和已记录的上报检查这样的公式。它的值会在上报之后几秒出现，在图表和检测规则中与其他值一样使用，
  但无法回填。发布这样的公式之前，请先完成所有服务的升级，并且不要使用 `--skip-infrastructure` 升级：
  `event-processing` 需要本版本新增的一项消息代理权限，没有它，这些值会被丢弃。参见
  [时间函数](../user-guide/calculated-metrics.md#time-functions)。

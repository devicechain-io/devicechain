---
section: whats-new
---

## en

- **Formulas over time (Preview).** A calculated metric can read the recent past of the same device
  with `window.avg`, `window.min`, `window.max`, `window.change` and `window.last`, for example
  `temp - window.avg(temp, "10m")`, and can combine metrics a device sends in separate messages. The
  Console checks such a formula against typed values and against recorded readings. Its values are
  stored within about 15 seconds of the reading, work in charts and detection rules, and cannot be
  backfilled. A rule that reads one is evaluated about 5 seconds after the reading. Publish such a
  formula only after the upgrade of every service has finished: an `event-processing` pod of the
  previous version that takes over during the upgrade drops the recent past, and the windows start
  again empty. Do not upgrade with `--skip-infrastructure`: `event-processing` needs a broker
  permission this release adds, and without it these values are not stored. See
  [Time functions](../user-guide/calculated-metrics.md#time-functions).

## es

- **Fórmulas sobre el tiempo (vista previa).** Una métrica calculada puede leer el pasado reciente del
  mismo dispositivo con `window.avg`, `window.min`, `window.max`, `window.change` y `window.last`, por
  ejemplo `temp - window.avg(temp, "10m")`, y puede combinar métricas que un dispositivo envía en
  mensajes separados. La consola comprueba esa fórmula con valores escritos a mano y con lecturas
  registradas. Sus valores se almacenan en unos 15 segundos tras la lectura, funcionan en gráficos y
  reglas de detección, y no se pueden rellenar. Una regla que lee uno se evalúa unos 5 segundos después
  de la lectura. Publica una fórmula así solo cuando haya terminado la actualización de todos los
  servicios: un pod de `event-processing` de la versión anterior que tome el relevo durante la
  actualización descarta el pasado reciente, y las ventanas empiezan de nuevo vacías. No actualices con
  `--skip-infrastructure`: `event-processing` necesita un permiso del broker que añade esta versión, y
  sin él estos valores no se almacenan. Consulta
  [Funciones de tiempo](../user-guide/calculated-metrics.md#time-functions).

## zh-CN

- **基于时间的公式（预览）。** 计算指标可以用 `window.avg`、`window.min`、`window.max`、`window.change` 和
  `window.last` 读取同一设备最近一段时间的数据，例如 `temp - window.avg(temp, "10m")`，还可以组合设备分开发送的指标。
  控制台可以用手工输入的值和已记录的上报检查这样的公式。它的值会在上报之后约 15 秒内存储，可用于图表和检测规则，但无法回填。
  读取这类值的规则会在上报之后约 5 秒求值。请在所有服务升级完成之后再发布这样的公式：升级期间如果由旧版本的
  `event-processing` pod 接管，它会丢弃最近一段时间的数据，窗口将重新从空开始。不要使用 `--skip-infrastructure` 升级：
  `event-processing` 需要本版本新增的一项消息代理权限，没有它，这些值不会被存储。参见
  [时间函数](../user-guide/calculated-metrics.md#time-functions)。

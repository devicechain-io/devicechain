---
section: whats-new
---

## en

- **Rule detection no longer skips its handover wait after a stale release.** A replica taking over rule detection skips its handover wait only when the previous owner released the partition explicitly. That check was read before the takeover was written, so a replica that took the partition in between and then lost contact with the broker without releasing it could be mistaken for a clean release, and the new owner could start reading state that replica was still writing. The release is now checked as part of the takeover itself: the takeover counts as clean only if it replaces that exact release, and any change in between makes the new owner wait. Nothing changes during a rolling upgrade: replicas on the previous release write and read the same ownership entries. The `lease_acquisitions_total` handover label follows the same verdict.

## es

- **La detección de reglas ya no omite su espera de traspaso tras una liberación obsoleta.** Una réplica que asume la detección de reglas solo omite su espera de traspaso cuando el propietario anterior liberó la partición de forma explícita. Esa comprobación se leía antes de escribir la toma de control, de modo que una réplica que tomara la partición entretanto y luego perdiera el contacto con el broker sin liberarla podía confundirse con una liberación limpia, y el nuevo propietario podía empezar a leer el estado que esa réplica aún estaba escribiendo. Ahora la liberación se comprueba como parte de la propia toma de control: solo cuenta como limpia si sustituye exactamente esa liberación, y cualquier cambio intermedio hace esperar al nuevo propietario. Nada cambia durante una actualización progresiva: las réplicas de la versión anterior escriben y leen las mismas entradas de propiedad. La etiqueta de traspaso de `lease_acquisitions_total` sigue el mismo veredicto.

## zh-CN

- **规则检测不再因过时的释放记录而跳过交接等待。** 接管规则检测的副本只有在前一个所有者显式释放分区时才会跳过交接等待。此前该检查在写入接管之前读取，因此如果另一个副本在此期间接管了分区、随后与 broker 失联且未释放，就可能被误判为干净释放，新所有者便可能开始读取该副本仍在写入的状态。现在释放检查是接管操作本身的一部分：只有当接管恰好替换了那条释放记录时才算干净，期间发生任何变化都会让新所有者等待。滚动升级期间没有任何变化：运行上一版本的副本读写的是相同的所有权条目。`lease_acquisitions_total` 的 handover 标签遵循同一判定。

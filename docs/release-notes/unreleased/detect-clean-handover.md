---
section: whats-new
---

## en

- **Rule detection no longer skips its handover wait after a stale release.** A replica taking over rule detection skips its handover wait only when the previous owner released the partition explicitly. That check was read before the takeover was written, so a replica that took the partition in between and then lost contact with the broker without releasing it could be mistaken for a clean release, and the new owner could start reading state that replica was still writing. The release is now checked as part of the takeover itself: the takeover counts as clean only if it replaces that exact release, and any change in between makes the new owner wait. Nothing changes during a rolling upgrade: replicas on the previous release write and read the same ownership entries. The `lease_acquisitions_total` handover label follows the same verdict.

- **A rule-detection replica stopped partway through its handover wait no longer skips it for its successor.** If a replica took over rule detection after an unclean handover and is stopped before it has finished waiting out the previous owner, it no longer releases the partition: it leaves its ownership entry to expire, so the next owner waits as well instead of being handed a clean handover about an owner that may still be writing. This only affects a replica stopped within 20 seconds of an unclean handover; its successor then takes up to one lease TTL longer to take over. `lease_releases_total` counts these as `result="withheld"`. Replicas on the previous release treat the expired entry as an unclean handover and wait too.

## es

- **La detección de reglas ya no omite su espera de traspaso tras una liberación obsoleta.** Una réplica que asume la detección de reglas solo omite su espera de traspaso cuando el propietario anterior liberó la partición de forma explícita. Esa comprobación se leía antes de escribir la toma de control, de modo que una réplica que tomara la partición entretanto y luego perdiera el contacto con el broker sin liberarla podía confundirse con una liberación limpia, y el nuevo propietario podía empezar a leer el estado que esa réplica aún estaba escribiendo. Ahora la liberación se comprueba como parte de la propia toma de control: solo cuenta como limpia si sustituye exactamente esa liberación, y cualquier cambio intermedio hace esperar al nuevo propietario. Nada cambia durante una actualización progresiva: las réplicas de la versión anterior escriben y leen las mismas entradas de propiedad. La etiqueta de traspaso de `lease_acquisitions_total` sigue el mismo veredicto.

- **Una réplica de detección de reglas que se detiene en mitad de su espera de traspaso ya no la omite para su sucesor.** Si una réplica asumió la detección tras un traspaso no limpio y se detiene antes de terminar de esperar al propietario anterior, ya no libera la partición: deja que su entrada de propiedad expire, de modo que el siguiente propietario también espera en lugar de recibir un traspaso limpio sobre un propietario que quizá siga escribiendo. Esto solo afecta a una réplica detenida en los primeros 20 segundos tras un traspaso no limpio; su sucesor tarda hasta un TTL del lease más en tomar el relevo. `lease_releases_total` cuenta estos casos como `result="withheld"`. Las réplicas de la versión anterior tratan la entrada expirada como un traspaso no limpio y también esperan.

## zh-CN

- **规则检测不再因过时的释放记录而跳过交接等待。** 接管规则检测的副本只有在前一个所有者显式释放分区时才会跳过交接等待。此前该检查在写入接管之前读取，因此如果另一个副本在此期间接管了分区、随后与 broker 失联且未释放，就可能被误判为干净释放，新所有者便可能开始读取该副本仍在写入的状态。现在释放检查是接管操作本身的一部分：只有当接管恰好替换了那条释放记录时才算干净，期间发生任何变化都会让新所有者等待。滚动升级期间没有任何变化：运行上一版本的副本读写的是相同的所有权条目。`lease_acquisitions_total` 的 handover 标签遵循同一判定。

- **在交接等待中途停止的规则检测副本，不再替继任者跳过这段等待。** 如果某个副本在不干净的交接后接管了检测、并在等完前一个所有者之前就停止，它不再释放分区，而是让自己的所有权条目自然过期，这样下一个所有者同样会等待，而不会对一个可能仍在写入的所有者得到干净交接的判定。这只影响在不干净交接后 20 秒内被停止的副本；其继任者接管最多会多等一个租约 TTL。`lease_releases_total` 以 `result="withheld"` 计数这类情况。运行上一版本的副本会把过期的条目视为不干净交接，同样会等待。

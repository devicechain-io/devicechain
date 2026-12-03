---
section: whats-new
---

## en

- **Control holds: what a hold would have refused is now counted.** After a desired-configuration change to a device commits (a shared attribute set or removed, a configuration restore or copy, a facet import, a bulk-change line), device-management works out what control admission would have said about it and counts the answer. Nothing is refused, delayed or changed by this: the change has already committed and returned before it is judged.
  - `dc_control_admission_total{path,class,outcome}` counts the changes by path (`set`, `unset`, `restore`, `copy`, `import`, `fleet`), origin class and outcome (`admitted`, `manual_over_hold`, `would_refuse`, `unavailable`). `dc_control_admission_dropped_total{reason}` counts observations given up on when the bounded queue or buffer was full.
  - For a tenant that has held a claim, the same counts are kept per hold and per hour, written every 30 seconds. They are approximate: counts not yet written are lost if a pod stops abruptly, a write that is retried after an unclear failure can be added twice, and a pod of the earlier release counts nothing during the rolling upgrade.
  - `unavailable` means the answer could not be worked out, for example while a held group version's resolved membership is missing. It never means admitted.

## es

- **Retenciones de control: ahora se cuenta lo que una retención habría rechazado.** Después de confirmarse un cambio en la configuración deseada de un dispositivo (un atributo compartido establecido o eliminado, una restauración o copia de configuración, una importación de facetas, una línea de cambio masivo), device-management calcula qué habría dicho la admisión de control y cuenta la respuesta. Esto no rechaza, retrasa ni modifica nada: el cambio ya se ha confirmado y devuelto antes de evaluarse.
  - `dc_control_admission_total{path,class,outcome}` cuenta los cambios por ruta (`set`, `unset`, `restore`, `copy`, `import`, `fleet`), clase de origen y resultado (`admitted`, `manual_over_hold`, `would_refuse`, `unavailable`). `dc_control_admission_dropped_total{reason}` cuenta las observaciones descartadas cuando la cola o el búfer acotados estaban llenos.
  - Para un inquilino que ha tenido una reclamación, los mismos recuentos se guardan por retención y por hora, y se escriben cada 30 segundos. Son aproximados: los recuentos aún no escritos se pierden si un pod se detiene bruscamente, una escritura que se reintenta tras un fallo incierto puede sumarse dos veces, y un pod de la versión anterior no cuenta nada durante la actualización gradual.
  - `unavailable` significa que no se pudo calcular la respuesta, por ejemplo mientras falta la pertenencia resuelta de una versión de grupo retenida. Nunca significa admitido.

## zh-CN

- **控制保持：现在会统计保持本应拒绝的操作。** 在对设备期望配置的变更提交之后（设置或移除共享属性、恢复或复制配置、导入分面值、批量变更的一行），device-management 会计算控制准入本应给出的结论并进行计数。这不会拒绝、延迟或更改任何操作：变更在被评估之前已经提交并返回。
  - `dc_control_admission_total{path,class,outcome}` 按路径（`set`、`unset`、`restore`、`copy`、`import`、`fleet`）、来源类别和结果（`admitted`、`manual_over_hold`、`would_refuse`、`unavailable`）统计变更。`dc_control_admission_dropped_total{reason}` 统计因有界队列或缓冲区已满而放弃的观察。
  - 对于曾经持有过声明的租户，同样的计数会按保持、按小时保存，每 30 秒写入一次。这些计数是近似值：如果 Pod 突然停止，尚未写入的计数会丢失；在结果不明确的失败之后重试的写入可能被累加两次；在滚动升级期间，旧版本的 Pod 不做任何计数。
  - `unavailable` 表示无法得出结论，例如被保持的组版本的已解析成员关系缺失时。它绝不表示已准入。

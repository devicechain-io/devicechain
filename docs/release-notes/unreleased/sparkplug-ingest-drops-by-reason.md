---
section: whats-new
---

## en

- **Sparkplug ingest says why it dropped a message.** A new counter, `ingest_drops_total{reason}`, splits `ingest_failures_total` by cause: `backpressure`, `retry_exhausted`, `queue_full`, `shutdown` and `no_publisher`. `ingest_failures_total` is unchanged and still counts every drop. A new `SparkplugIngestBackpressureDropping` warning fires when messages are discarded under backpressure for 15 minutes, which means a reader of the inbound-events stream is behind while everything else is healthy. The by-reason series are exported at zero from start, so no dashboard or rule needs to change.

## es

- **La ingesta Sparkplug indica por qué descartó un mensaje.** Un contador nuevo, `ingest_drops_total{reason}`, desglosa `ingest_failures_total` por causa: `backpressure`, `retry_exhausted`, `queue_full`, `shutdown` y `no_publisher`. `ingest_failures_total` no cambia y sigue contando cada descarte. Una nueva alerta de advertencia, `SparkplugIngestBackpressureDropping`, se activa cuando se descartan mensajes por contrapresión durante 15 minutos, lo que indica que un lector del stream inbound-events va retrasado mientras todo lo demás está sano. Las series por motivo se exportan en cero desde el inicio, por lo que ningún panel ni regla necesita cambios.

## zh-CN

- **Sparkplug 摄取会说明丢弃消息的原因。** 新增计数器 `ingest_drops_total{reason}`，按原因拆分 `ingest_failures_total`：`backpressure`、`retry_exhausted`、`queue_full`、`shutdown` 和 `no_publisher`。`ingest_failures_total` 保持不变，仍统计每一次丢弃。新增的 `SparkplugIngestBackpressureDropping` 警告会在背压导致消息被丢弃持续 15 分钟时触发，这意味着 inbound-events 流的某个读取方落后，而其他一切正常。按原因拆分的序列自启动起即以 0 导出，因此无需修改任何仪表板或规则。

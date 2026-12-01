---
section: whats-new
---

## en

- **Bounded kubeconfig credential discovery.** Installs now reject non-regular kubeconfig files and stop waiting after 15 seconds or cancellation if credential discovery stalls. An unresolved read fails the install with guidance to set `KUBECONFIG` to a readable regular file on a responsive filesystem. Empty or missing kubeconfigs retain their previous behavior.

## es

- **Lectura acotada de credenciales de kubeconfig.** Las instalaciones ahora rechazan archivos kubeconfig que no sean regulares y dejan de esperar tras 15 segundos o al cancelar si la lectura de credenciales se bloquea. Una lectura sin resolver detiene la instalación e indica que se debe configurar `KUBECONFIG` con un archivo regular legible en un sistema de archivos que responda. Los archivos kubeconfig vacíos o ausentes conservan su comportamiento anterior.

## zh-CN

- **为 kubeconfig 凭据读取设置时限。** 安装现在会拒绝非普通文件的 kubeconfig；如果凭据读取阻塞，将在 15 秒后或取消时停止等待。未完成的读取会导致安装失败，并提示将 `KUBECONFIG` 设置为位于正常响应的文件系统上的可读普通文件。空或缺失的 kubeconfig 保持原有行为。

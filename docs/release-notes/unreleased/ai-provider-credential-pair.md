---
section: before-upgrade
---

## en

- **AI provider credentials.** Wait until all AI inference pods have been upgraded before creating a provider with a key or changing a provider's endpoint or key, even one at a time. In v1.18, another operator could edit a new provider before its key was saved, and a rule draft or provider test could send a new key to the previous endpoint during an edit. Updated pods save a new provider and its key in one transaction and read the pair together. Model selection and key lookup share a five-second limit. If a slow database exceeds that limit, the draft or test fails without contacting the provider or automatically retrying the read.

## es

- **Credenciales de proveedores de IA.** Espere a que se actualicen todos los pods de inferencia de IA antes de crear un proveedor con clave o de cambiar la dirección o la clave de un proveedor, incluso por separado. En la versión 1.18, otro operador podía editar un proveedor nuevo antes de que se guardara su clave. Durante una modificación, la generación de un borrador de regla o la prueba de un proveedor podía enviar la nueva clave a la dirección anterior. Los pods actualizados guardan el nuevo proveedor y su clave en una sola transacción y leen ambos datos juntos. La selección del modelo y la consulta de la clave tienen un límite conjunto de cinco segundos. Si la base de datos tarda más, la generación del borrador o la prueba falla sin contactar al proveedor ni volver a intentar la lectura automáticamente.

## zh-CN

- **AI 提供商凭据。** 请等所有 AI 推理 Pod 升级完成后，再创建带密钥的提供商，或更改提供商的端点或密钥（即使一次只改其中一项）。在 v1.18 中，其他运维人员可能在密钥保存前编辑新建的提供商。更改端点和密钥期间，生成规则草稿或测试提供商的请求可能会将新密钥发送到原端点。新版 Pod 在同一事务中保存新提供商及其密钥，并一起读取两者。选择模型和读取密钥共用五秒的时限。如果数据库响应过慢导致超时，生成草稿或测试提供商的操作就会失败，系统不会调用提供商，也不会自动重试读取。

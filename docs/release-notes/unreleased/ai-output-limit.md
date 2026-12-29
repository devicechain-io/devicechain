---
section: before-upgrade
order: 12
---

## en

- **AI answers may be longer.** This matters only if you run the AI service. The default limit for one answer rises from 2,048 to 8,192 tokens, because a model that thinks first spends the same allowance on it. If your own model server accepts fewer, set `functionalAreas.ai-inference.config.maxOutputTokens` in your values file and pass it with `dcctl upgrade --values`.

## es

- **Las respuestas de la IA pueden ser más largas.** Esto solo importa si usas el servicio de IA. El límite predeterminado de una respuesta sube de 2048 a 8192 tokens, porque un modelo que razona antes de responder gasta en ello la misma cuota. Si tu propio servidor de modelos acepta menos, configura `functionalAreas.ai-inference.config.maxOutputTokens` en tu archivo de valores y pásalo con `dcctl upgrade --values`.

## zh-CN

- **AI 的回答可以更长。** 仅当你运行 AI 服务时才需要关注。单次回答的默认上限从 2,048 个 token 提高到 8,192 个，因为先思考再回答的模型也会占用同一额度。如果你自己的模型服务器接受的上限更低，请在 values 文件中设置 `functionalAreas.ai-inference.config.maxOutputTokens`，并通过 `dcctl upgrade --values` 传入。

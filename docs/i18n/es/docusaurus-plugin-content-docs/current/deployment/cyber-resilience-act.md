---
sidebar_position: 15
title: Ley de Ciberresiliencia
---

# Ley de Ciberresiliencia {#cyber-resilience-act}

La Ley de Ciberresiliencia (CRA, por sus siglas en inglés) es el [Reglamento (UE) 2024/2847](https://eur-lex.europa.eu/eli/reg/2024/2847/oj/eng).
Fija requisitos de seguridad para el hardware y el software que se venden en la Unión Europea. Esta página
resume lo que pide, lo que aporta este proyecto y lo que debes hacer tú si vendes un
producto que contiene DeviceChain.

:::warning Esto no es asesoramiento jurídico
Esta página es un resumen de un proyecto de software, contrastado con las fuentes oficiales el 1 de enero de 2027. Lo que
decide es el texto legal. Pregunta a un abogado cómo se aplica la ley a tu producto.
:::

## Fechas {#dates}

| Fecha | Qué se aplica |
| --- | --- |
| 10 de diciembre de 2024 | El reglamento entró en vigor. |
| 11 de junio de 2026 | Las normas para los organismos que evalúan productos (capítulo IV). |
| 11 de septiembre de 2026 | La obligación de notificar de los fabricantes (artículo 14). También abarca los productos introducidos en el mercado antes. |
| 11 de diciembre de 2027 | Todas las demás normas, incluidas las obligaciones de notificación de los administradores de software de código abierto. |

Un producto introducido en el mercado antes del 11 de diciembre de 2027 solo queda sujeto a los demás requisitos si se
modifica sustancialmente a partir de esa fecha (artículo 69). Las fechas están en el artículo 71. La Comisión
las enumera en su [resumen](https://digital-strategy.ec.europa.eu/en/policies/cra-summary) y en su página sobre la
[notificación](https://digital-strategy.ec.europa.eu/en/policies/cra-reporting).

## Quién tiene qué obligaciones {#roles}

La ley asigna obligaciones distintas a cada función:

- Un **fabricante** introduce un producto en el mercado de la UE con su propio nombre o marca, como actividad
  comercial. Tiene el conjunto completo de obligaciones (artículos 13 y 14).
- Un **administrador de software de código abierto** es una persona jurídica, distinta del fabricante, que presta apoyo duradero al
  desarrollo de software de código abierto destinado a un uso comercial. Tiene obligaciones más ligeras (artículo 24): una política de
  seguridad documentada, cooperación con las autoridades y notificación de vulnerabilidades explotadas e incidentes graves
  en la medida en que participe. No puede colocar el marcado CE (considerando 19).
- Quien solo **aporta** código a software de código abierto que no está bajo su responsabilidad no tiene obligaciones según la CRA (considerando 18).

El software de código abierto solo queda cubierto cuando se comercializa, es decir, cuando se suministra en el curso de una actividad comercial.
Publicarlo sin obtener dinero de él no es una actividad de ese tipo (considerando 18). Consulta la página de la Comisión sobre el
[código abierto](https://digital-strategy.ec.europa.eu/en/policies/cra-open-source) y sus
[orientaciones](https://eur-lex.europa.eu/legal-content/EN/TXT/?uri=OJ%3AC_202606013) con ejemplos.

Los servicios puramente en la nube suelen corresponder a otra ley, la Directiva NIS 2 (UE) 2022/2555. Un servicio en la nube que
tu propio producto necesita para funcionar puede formar parte de ese producto (considerandos 11 y 12).

### Situación de DeviceChain {#project-position}

DeviceChain se publica con la licencia Apache 2.0 y no se vende. No tiene marcado CE ni declaración UE de conformidad. Esta página no afirma nada
sobre la función jurídica de nadie. No trates DeviceChain como un componente que otra persona ya haya
evaluado por ti.

## Qué debe hacer un fabricante {#manufacturer}

En resumen, los artículos 13 y 14 y los anexos I y II piden a un fabricante que:

1. Evalúe los riesgos de seguridad del producto y mantenga la evaluación al día.
2. Diseñe y construya el producto según los requisitos del anexo I, parte I. Algunos ejemplos son una configuración segura
   por defecto, protección contra el acceso no autorizado, cifrado cuando proceda, actualizaciones de seguridad y una forma de borrar los datos.
3. Actúe con la diligencia debida con los componentes de terceros, incluido el software de código abierto.
4. Gestione las vulnerabilidades como pide el anexo I, parte II: un SBOM, correcciones sin demora, pruebas periódicas y una política de
   divulgación coordinada.
5. Fije un periodo de soporte. Es de al menos cinco años, salvo que se prevea usar el producto durante menos tiempo.
6. Redacte la documentación técnica, haga evaluar la conformidad, firme la declaración UE de conformidad y coloque el marcado CE.
7. Dé a los usuarios la información del anexo II, incluidos el contacto para vulnerabilidades y el fin del periodo de soporte.
8. Notifique las vulnerabilidades explotadas activamente y los incidentes graves: una alerta temprana en 24 horas, una notificación en
   72 horas y después un informe final.

Algunos tipos de producto, enumerados en los anexos III y IV, necesitan una evaluación más estricta. Comprueba si el tuyo es uno de ellos.

## Qué aporta este proyecto {#project-provides}

Estos elementos pueden apoyar tu propio trabajo. Ninguno lo sustituye.

| Tema | Qué puedes tomar del proyecto |
| --- | --- |
| SBOM | Un archivo SPDX firmado para cada imagen, con [límites conocidos](./supply-chain-evidence.md#limits). |
| Origen del software | Firmas y procedencia de la compilación. Consulta [Evidencias de la cadena de suministro](./supply-chain-evidence.md). |
| Política de divulgación y contacto | La [política de seguridad](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md) y un contacto legible por máquina. |
| Gestión de vulnerabilidades | Objetivos para respuestas y correcciones. Son objetivos, no garantías. Consulta [Proceso de seguridad](./security-process.md). |
| Notificaciones a las autoridades | El procedimiento propio del proyecto. Consulta [Obligaciones de notificación](./security-process.md#cra). Cubre el software que publica el proyecto, no tu producto. |
| Actualizaciones de seguridad | Versiones de parche, gratuitas, dentro de la [ventana de soporte](./versioning-policy.md#support-window). |
| Propiedades de seguridad | El [Modelo de seguridad](../concepts/security-model.md), con sus carencias conocidas. |
| Configuración segura | [Endurecimiento de producción](./production-hardening.md). |
| Borrado de datos | [Eliminación de inquilinos](./tenant-deletion.md). |
| Actualizaciones para dispositivos | [Actualizaciones over-the-air](../concepts/over-the-air-updates.md), firmadas por defecto. |

## Qué debe hacer un integrador {#integrator}

Si vendes con tu propio nombre un producto o una solución empaquetada que contiene DeviceChain, cuenta con ser su
fabricante. Prevé al menos estos puntos:

- **El periodo de soporte es tuyo.** DeviceChain da soporte a su última versión menor y a la anterior durante un
  tiempo limitado. Es mucho menos que cinco años. Tienes que seguir actualizando, o mantener tú mismo la
  versión que distribuyes.
- **Evalúa DeviceChain como un componente.** Lee sus carencias conocidas, pruébalo en tu entorno y registra el resultado.
- **Cubre el producto entero.** Tu SBOM y tu evaluación de riesgos también necesitan tus dispositivos, tus aplicaciones y los
  componentes de terceros que se instalan con DeviceChain.
- **Establece tu propio contacto y tus notificaciones.** Tus usuarios te informan a ti. Tú notificas a las autoridades mediante la
  [plataforma única de notificación](https://www.enisa.europa.eu/topics/product-security/vulnerability-services/eu-incident-response-and-cyber-crisis-management/cra-single-reporting-platform-srp/frequently-asked-questions).
- **Informa de las vulnerabilidades de los componentes a quienes los mantienen.** El artículo 13(6) lo exige, y pide que compartas la corrección si
  has hecho una. Para DeviceChain, usa la vía privada de la política de seguridad.
- **Sigue los avisos.** Vigila los
  [avisos de seguridad](https://github.com/devicechain-io/devicechain/security/advisories) y las versiones, y traslada las
  correcciones a tus clientes.
- **Ten cuidado con los cambios.** Una modificación sustancial de un producto que ya está en el mercado puede convertirte en su fabricante (artículos 21 y 22).

Si solo operas DeviceChain para tu propia organización y no lo suministras a otros, con eso no lo introduces en el mercado. Aun así, otras leyes, como
las leyes nacionales que aplican NIS 2, pueden afectarte.

## Relacionado {#related}

- [Proceso de seguridad](./security-process.md)
- [Evidencias de la cadena de suministro](./supply-chain-evidence.md)
- [Cuestionario de seguridad](./security-questionnaire.md)

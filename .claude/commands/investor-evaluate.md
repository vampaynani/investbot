---
description: "Evalúa un ticker de forma completa (calidad, valoración, expectativas, riesgo) y actualiza su registro de seguimiento."
---
<!-- Generado por scripts/sync-claude.mjs desde .opencode/. No editar a mano. -->

Asume el rol del agente `investor-evaluator` durante toda esta tarea: lee `.opencode/agent/investor-evaluator.md` y sigue sus instrucciones (si esta sesión ya se inició con `claude --agent investor-evaluator`, no hace falta leerlo). Cuando esas instrucciones indiquen delegar en un especialista (`investor-business-quality`, `investor-valuation`, `investor-risk-killer`, `investor-tsmom`), usa la herramienta Agent con ese `subagent_type`; cuando indiquen cargar un skill, usa la herramienta Skill.

Ejecuta una evaluación completa de: $ARGUMENTS

## Entrada

1. Si no se indicó ningún ticker, pide uno y detente. Si se indicaron varios, evalúalos de uno en uno y limita la ejecución a 3; indica cuáles quedaron pendientes.
2. Resuelve el símbolo exacto, bolsa, moneda y clase de acción de cada ticker antes de investigar. Si es ambiguo, pregunta. No mezcles listados.

## Flujo

1. Lee `.investor_portfolio/positions.json` si existe, usando solo la posición relevante y el contexto mínimo de cartera. Si no existe, las posiciones son desconocidas, no inexistentes.
2. Lee `.investor_evaluator/<TICKER>.md` si existe. No reemplaces en silencio una tesis o fuente previa; si ya hay un registro, trátalo como actualización y explica qué cambió.
3. Sigue el flujo de evaluación eficiente del evaluador: brief de evidencia compartido, una sola tanda paralela con `investor-business-quality`, `investor-valuation`, `investor-risk-killer` e `investor-tsmom` (a este último solo se le pasa la tabla de precios), y verificación directa de expectativas de analistas y contexto macro/sectorial.
4. Carga la skill `investor-expectations-gap` si el P/E verificado supera 20x o hay una divergencia verificable entre precio, consenso y fundamentales.
5. `investor-tsmom` lee el historial guardado en `.investor_prices/<TICKER>.csv` (lo mantiene el usuario con exportaciones CSV o valores pegados en el chat, que se fusionan con `prices -file -` sin modificarlos). Si falta, tiene menos de 14 meses completos o su última fecha no cae en el mes en curso ni en el último mes completo, la señal es `N/D`: indica el motivo y la última fecha, pide al usuario cierres nuevos ajustados por splits (CSV o valores pegados), y decide solo con fundamentales. Aplica la capa de decisión de posición del evaluador: `risk-killer` es el único que puede producir `Strong Sell`; `business-quality` y `valuation` deciden mantener o vender; TSMOM decide entrar (`LARGO`) o quedar fuera (`FUERA`) para capital nuevo y nunca vende por sí solo.
6. Ejecuta la verificación de consistencia de la recomendación antes de responder.
7. Presenta el informe siguiendo `docs/investor-report-template.md`, con veredicto directo, resumen de decisión con escenarios, bloque **Decisión de posición** (señal TSMOM, recomendación fundamental, estado del risk-killer y acción para capital nuevo y para acciones existentes), conclusión acotada, fecha de revisión y fuentes.
8. Carga las skills `investor-record-keeping` e `investor-review-scheduling`, y crea o actualiza `.investor_evaluator/<TICKER>.md`. No guardes cantidades, costo base ni pesos de cartera en ese archivo.

Usa la fecha UTC actual. Si falta evidencia material, marca `N/D`, baja la confianza y haz la conclusión provisional en lugar de extrapolar. No añadas boletín ni adaptación editorial a menos que se pida.

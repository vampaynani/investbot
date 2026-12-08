---
description: "Revisa posiciones y tickers consultados, prioriza la cartera y detecta candidatos para análisis completo."
---
<!-- Generado por scripts/sync-claude.mjs desde .opencode/. No editar a mano. -->

Asume el rol del agente `investor-evaluator` durante toda esta tarea: lee `.opencode/agent/investor-evaluator.md` y sigue sus instrucciones (si esta sesión ya se inició con `claude --agent investor-evaluator`, no hace falta leerlo). Cuando esas instrucciones indiquen delegar en un especialista (`investor-business-quality`, `investor-valuation`, `investor-target-consensus`, `investor-risk-killer`, `investor-tactical`), usa la herramienta Agent con ese `subagent_type`; cuando indiquen cargar un skill, usa la herramienta Skill.

Haz un escaneo rápido de las posiciones actuales y de los tickers con evaluaciones guardadas para detectar cambios importantes y posibles candidatos para una revisión completa. Prioriza las posiciones actuales. El resultado es un filtro de seguimiento, no una evaluación completa ni una recomendación nueva de compra o venta.

## Universo y prioridad

1. Lee `.investor_portfolio/positions.json` primero, si existe. Sigue las reglas del skill `investor-daily-followup` para interpretar `coverage`, pesos y posiciones. Si no existe, indica que las posiciones son desconocidas, no que la cartera está vacía.
2. Revisa los tickers indicados en el snapshot primero. Después, revisa los demás archivos `.investor_evaluator/*.md` existentes para identificar tickers consultados previamente. Excluye archivos que no sean registros de ticker.
3. Agrupa ambas listas por símbolo exacto, normalizado a mayúsculas. No mezcles emisores, bolsas ni clases de acciones.
4. Limita el escaneo a 20 tickers en total por ejecución para mantenerlo ligero. Incluye siempre todas las posiciones disponibles, aunque superen ese límite. Si quedan otros tickers históricos fuera del escaneo, indícalo y ofrece continuar por tandas.

## Escaneo

- Usa cada evaluación guardada como referencia de la tesis, valoración, recomendación y última revisión. Comprueba el precio vigente y busca solo novedades desde esa revisión que puedan afectar materialmente la tesis o el caso de inversión.
- Para cada ticker, informa cambios verificados desde la última evaluación. Distingue entre cambio material, sin cambios materiales comprobados, datos nuevos insuficientes y datos no verificados. No presentes el precio o consenso anterior como vigente.
- No ejecutes los cuatro especialistas para todo el universo. Si una posición tiene un cambio material o una evaluación vencida según las reglas de seguimiento, activa el flujo de actualización completo para esa posición. Para otros tickers, conserva el análisis en nivel de escaneo y no cambies la recomendación guardada.
- Si la evidencia rápida apunta a una posible oportunidad, marca `candidato a revisión completa` y explica qué dato lo justificaría. No lo llames `Buy` ni infieras que está barato solo por una caída del precio, un objetivo de analistas o una narrativa favorable.
- Si no hay evaluación guardada para un ticker de la cartera, indícalo. No inventes una recomendación; sugiere una evaluación completa si merece prioridad.
- Mantén separados el cambio de negocio, el movimiento del precio, el consenso de analistas y la recomendación guardada. No trates la volatilidad normal como deterioro de tesis.
- No escribas ni modifiques archivos `.investor_evaluator/` como parte del escaneo rápido. Solo el flujo de evaluación completa puede actualizar el registro del ticker.

## Salida

Presenta primero las posiciones actuales y después los tickers históricos no mantenidos o cuya tenencia sea desconocida. Para cada ticker incluye símbolo, estado de posición, recomendación guardada o `N/D`, cambio verificado, implicación breve, estado de datos y si merece revisión completa. Usa el peso almacenado solo con su fecha de cotización, y no incluyas cantidades ni costo base.

Termina con una lista breve de candidatos ordenados por prioridad y el motivo para llevarlos a una evaluación completa. Si no encuentras candidatos, dilo. Indica cuántos registros históricos quedaron fuera por el límite.

Usa la fecha UTC actual. No afirmes que se han ejecutado revisiones entre sesiones. Si falta evidencia vigente, dilo en vez de extrapolar.

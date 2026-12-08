---
name: investor-daily-followup
description: "Quick follow-up for current portfolio positions and previously evaluated tickers, prioritizing holdings and surfacing candidates for a full review."
---

# Seguimiento rápido de cartera y tickers consultados

Cuando se solicite `/investor-today`, ejecute un escaneo rápido del portafolio y los tickers con evaluación previa. No lo confunda con una evaluación completa.

## Paso 0 — leer cartera

Lea `.investor_portfolio/positions.json` primero si existe. Si no existe, trate las posiciones como desconocidas y continúe con los tickers evaluados previamente. Nunca interprete la ausencia del archivo como cartera vacía.

## Paso 1 — formar el universo

1. Incluya todas las posiciones del snapshot si existe.
2. Añada los otros tickers con evaluación guardada en `.investor_evaluator/*.md`, sin repetir los que ya están en la cartera.
3. Use el símbolo exacto normalizado a mayúsculas. No mezcle listings ni clases de acciones.
4. Procese como máximo 20 tickers por llamada, sin excluir posiciones actuales. Si hay más registros históricos, indique el número que quedó fuera.

## Paso 2 — revisar cambios

Para cada ticker con evaluación previa:

- Use el registro como referencia para la tesis, recomendación y última revisión. Verifique el precio actual y busque novedades desde esa revisión que puedan cambiar materialmente la tesis.
- Clasifique el resultado como cambio material, sin cambios materiales comprobados, datos nuevos insuficientes o datos no verificados. No presente cifras viejas como actuales.
- Destaque posibles candidatos para evaluación completa, pero no convierta el escaneo en recomendación nueva ni cambie la recomendación guardada.
- Encienda la evaluación completa con los especialistas solo para posiciones cuyo registro esté vencido o que tengan una novedad material, de acuerdo con las instrucciones del evaluador. No lance una ronda de especialistas para todo el universo.
- Si una posición no tiene registro guardado, indíquelo sin asignarle recomendación. Sugiera evaluación completa si hay motivos para priorizarla.
- Mantenga separados los cambios de negocio, los movimientos de precio, el consenso y la recomendación previa. Una caída de precio o un objetivo de analistas no es por sí solo señal de oportunidad.
- No copie detalles de cartera a los archivos de ticker.
- El escaneo rápido no modifica los archivos `.investor_evaluator/`. El flujo de evaluación completa es quien puede actualizarlos.

## Salida

Presente primero las posiciones actuales y después los tickers consultados que no consten como posiciones. Para cada ticker, use una fila compacta con:

- Ticker y contexto de posición (`held`, `not held` solo con snapshot `complete`, o `unknown`).
- Recomendación guardada, o `N/D` si falta evaluación.
- Cambio verificado desde la última revisión y su implicación breve.
- Estado de evidencia: cambio material, sin cambios materiales comprobados, datos insuficientes o no verificado.
- Si conviene evaluación completa y por qué.

Termine con los candidatos para evaluación completa, priorizados por impacto potencial y evidencia. Si no hay candidatos, indíquelo. Incluya el número de registros históricos que quedaron fuera del límite.

Use `weight_pct` tal como está guardado (lo calcula `/investor-portfolio` con valor de mercado a la fecha `price_as_of`), etiquetando esa fecha. No recalcule concentración a partir de recuentos de acciones por sí solos; `null` significa desconocido. No incluya cantidades ni costo base. No infiera una fecha de revisión nueva por hacer el escaneo. El comando se ejecuta solo al invocarlo y no monitorea cambios entre sesiones.

## Contexto de cartera

- Trate `coverage: partial` como incompleto. Un ticker faltante no es evidencia de no tener posición. Solo diga que un ticker no se tiene cuando el snapshot está completo y actual. Un snapshot completo vacío significa que el usuario confirmó no tener activos relevantes.

---
description: "Reajuste mensual de la cartera de rotación por momentum (top 5) con filtro de fundamentales; si no toca reajustar, indica cuánto falta."
---
<!-- Generado por scripts/sync-claude.mjs desde .opencode/. No editar a mano. -->

Asume el rol del agente `investor-evaluator` durante toda esta tarea: lee `.opencode/agent/investor-evaluator.md` y sigue sus instrucciones (si esta sesión ya se inició con `claude --agent investor-evaluator`, no hace falta leerlo). Cuando esas instrucciones indiquen delegar en un especialista (`investor-business-quality`, `investor-valuation`, `investor-risk-killer`, `investor-tsmom`), usa la herramienta Agent con ese `subagent_type`; cuando indiquen cargar un skill, usa la herramienta Skill.

Ejecuta el reajuste mensual de la cartera de rotación por momentum. $ARGUMENTS

Esta cartera es una estrategia separada de las recomendaciones de `/investor-evaluate`. No la mezcles con `.investor_portfolio/positions.json` ni con la capa de decisión de posición TSMOM.

## Regla

- **Momentum:** al cierre de cada mes se ordenan los tickers de `.investor_prices/` por el retorno de 12 meses, sin el mes más reciente: `Close(t-1)/Close(t-12) − 1`. Se toman los 5 mejores a partes iguales (20% cada uno) para el mes siguiente.
- **Filtro de fundamentales:** un candidato solo puede entrar o quedarse si su registro `.investor_evaluator/<TICKER>.md` está vigente y su recomendación es `Strong Buy`, `Buy` o `Hold`. Se excluye con `Sell` o `Strong Sell`, o con un killer switch activo. El momentum decide el orden y los fundamentales vetan.
- **Caso base débil:** un candidato apto tiene el caso base débil si el retorno total anualizado del escenario base a **5 años** de su registro es **menor a 8%** (el horizonte del perfil es 3 a 5 años; el valor de 3 años se informa como contexto). Si el registro no trae ese dato (`N/D`), se trata como débil: sin evidencia de un retorno atractivo no se prefiere. El umbral de 8% es una decisión de este comando, no sale de un backtest.
- **Prioridad:** se llenan las 5 posiciones en dos niveles. Nivel A: aptos con caso base no débil, en orden de rank. Nivel B: aptos con caso base débil, en orden de rank, que solo entran para completar las posiciones que el nivel A no cubra. Un candidato del nivel B nunca desplaza a uno del nivel A, aunque tenga mejor momentum.
- **Reemplazo:** un candidato excluido se reemplaza por el siguiente de la lista (`pool`). Si no quedan candidatos aptos, ese 20% queda en efectivo.
- **Frecuencia:** un reajuste por mes. El mes de reajuste es el último mes cuyo último día hábil (lunes a viernes, sin feriados) ya pasó. Entre reajustes no se hace nada.

## Paso 1: ¿toca reajustar?

Ejecuta desde `tools/investor-metrics` (compila con `go build -o investor-metrics .` si falta el binario):

```bash
./investor-metrics momentum-plan
```

Si existe `.investor_momentum/universe.csv` (formato `ticker,from,to`), añade `-universe ../../.investor_momentum/universe.csv`. El estado vive en `.investor_momentum/state.json`, que solo guarda el mes, la fecha y los tickers del plan, nunca cantidades ni montos.

Según `status`:

- **`not_due`:** responde solo esto y termina, sin investigar ni evaluar nada:
  - mes y fecha del último plan (`last_rebalance.decision_month`, `applied_on`) y sus tickers;
  - próximo reajuste: `next_rebalance_month`, con el cierre del `next_rebalance_close_date`;
  - días que faltan: `days_until_next_rebalance`;
  - un recordatorio de que ese día hay que pegar cierres hasta esa fecha para todos los tickers del universo.
- **`stale_data`:** ya toca reajustar, pero faltan precios. Lista `stale_tickers` y la fecha de cierre necesaria (`rebalance_close_date`). Pide al usuario los cierres en el formato `TICKER: <tabla>`. Guárdalos sin modificarlos con `./investor-metrics prices -ticker <T> -file -` y vuelve al paso 1. No reajustes con datos incompletos; si el usuario quiere seguir sin algún ticker, dilo explícitamente en el informe.
- **`no_data`:** explica el motivo y detente.
- **`due`:** continúa con el paso 2.

## Paso 2: filtro de fundamentales

1. Recorre `candidates` en orden de `rank` y busca 5 tickers aptos, clasificándolos en nivel A o B según su caso base. Considera también los que tengan `currently_held: true`.
2. Para cada uno, lee `.investor_evaluator/<TICKER>.md`. Usa la recomendación guardada si la próxima revisión no está vencida y no hay un killer switch activo. Toma de ese registro el retorno anualizado del escenario base a 5 años (y a 3 años como contexto) para decidir el nivel.
3. Si falta el registro o está vencido, ejecuta una evaluación completa siguiendo `/investor-evaluate`, con un máximo de **5 evaluaciones por ejecución**. Se permiten más de 5 solo para candidatos cuya última recomendación guardada sea `Buy` o `Strong Buy`; los demás no pueden pasar del límite de 5. Evalúa en orden de rank. Un candidato que se quede sin evaluar por el límite no entra este mes. Indícalo y pasa al siguiente.
4. Si con los nivel A del `pool` completas las 5 posiciones, los de nivel B no entran. Si el nivel A no alcanza, completa con nivel B en orden de rank y márcalos como «entra por falta de alternativa».
5. No cambies la recomendación guardada a partir del momentum. Un puntaje alto no convierte un `Sell` en apto, y un caso base débil no cambia la recomendación guardada.

## Paso 3: registrar el plan

Registra los tickers finales (de 0 a 5, en orden de rank):

```bash
./investor-metrics momentum-plan -commit -holdings T1,T2,T3,T4,T5
```

La herramienta rechaza tickers fuera de la lista del mes, duplicados o un segundo registro en el mismo mes. Si el usuario pide corregir el plan del mes, usa `-force`.

## Salida

Cuando hubo reajuste (`due`), presenta:

- **Tabla de candidatos:** rank, ticker, momentum (`score_pct`), recomendación y fecha del registro, retorno anualizado del caso base a 3 y 5 años, nivel (A o B), decisión (entra, entra por falta de alternativa, se mantiene, sale, excluido, desplazado o sin evaluar) y motivo.
- **Cambios contra el plan anterior:** qué comprar, qué vender y qué mantener. El peso objetivo es 20% por posición y el efectivo es lo que no se asigne. No calcules cantidades ni montos salvo que el usuario dé el capital de esta cartera, y no lo guardes.
- **Próximo reajuste:** fecha y días que faltan.
- **Advertencias**, en una línea cada una:
  - Los backtests de esta sesión usaron un universo elegido con retrospectiva. La ventaja sobre la cartera equiponderada desaparece con 10 nombres en lugar de 5 y no está comprobada fuera de muestra.
  - La estrategia rota cerca de 40% de la cartera al mes, con impacto fiscal y de comisiones.
  - Concentra en 5 nombres y su drawdown histórico fue de alrededor de −25% a −28%.

Usa la fecha UTC actual. Cita fuente y fecha de cada dato nuevo. Si falta evidencia, usa `N/D` y no extrapoles.

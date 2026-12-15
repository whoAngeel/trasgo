# Disponibilidad del worker

La disponibilidad deseada del worker (`Enabled` o `Paused`) es independiente de
su ciclo de vida como proceso. Un worker pausado sigue conectado al
coordinador, mantiene los heartbeats y conserva los leases de los jobs que ya
estaban en ejecución. La pausa es siempre gradual: nunca interrumpe un job en
curso.

## Estado deseado y estado efectivo

- **Estado deseado**: `Enabled` o `Paused`. Lo mantiene `internal/availability`
  y lo sincroniza `availability.Sync` a partir del modo persistido que entrega
  el coordinador en los heartbeats. También puede fijarse al arrancar con
  `WORKER_START_PAUSED` cuando no hay modo persistido.
- **Estado efectivo**: el valor que se informa al coordinador en el registro y
  en cada heartbeat:
  - hay un job en ejecución → `BUSY`, incluso si el estado deseado es `Paused`;
  - no hay job en ejecución y el estado deseado es `Paused` → `PAUSED`;
  - no hay job en ejecución y el estado deseado es `Enabled` → `IDLE`.

## Sincronización con el coordinador

El worker aplica el modo deseado recibido en los `HeartbeatAck` del stream
`Connect`:

- **Precedencia**: el modo persistido en `worker_control` (estado `SET`) tiene
  precedencia sobre `WORKER_START_PAUSED`. Si no hay fila (`NOT_SET`), se aplica
  `WORKER_START_PAUSED`. Si la consulta falla (`UNAVAILABLE`) o el coordinador
  es antiguo (`UNSPECIFIED`), no se inicia el consumo en la sincronización
  inicial; el error hace que la sesión se cierre y el bucle de reconexión
  reintente. Después de la sincronización inicial, un ack que no confirma el
  modo deseado (`UNAVAILABLE`, `UNSPECIFIED` o una revisión inconsistente)
  retiene al worker: pausa controlada sin nuevas adquisiciones, sin cambiar el
  modo ni la revisión aplicados, hasta que un ack posterior lo confirme con
  una revisión mayor válida o la misma revisión con el mismo modo. Una
  revisión menor no libera la retención. `NOT_SET` solo aplica
  `WORKER_START_PAUSED` (y libera) si el worker nunca aplicó una revisión
  persistida; si ya aplicó una, no modifica la intención ni libera. Ver `docs/worker-control.md`.
- **Orden de arranque**: tras abrir el stream, el worker envía un único
  heartbeat inmediato y espera el primer `HeartbeatAck`. La sincronización
  inicial se ejecuta antes de arrancar el envío periódico de heartbeats y antes
  de `consumer.Run`; por eso no hay `Fetch` ni `AcquireJob` antes de conocer el
  modo aplicable.
- **Revisión**: una revisión menor que la aplicada se ignora sin error; la
  misma revisión con el mismo modo es idempotente; la misma revisión con otro
  modo produce `ErrInconsistentRevision`, retiene al worker y conserva el modo y
  la revisión aplicados; una
  revisión mayor actualiza el modo (`Pause`/`Resume`) y registra la revisión.
- **Latencia**: no hay push ni sondeo adicional. El modo se entrega y aplica
  como máximo en el siguiente heartbeat, hasta un intervalo de heartbeat.
- **Desconexión**: mientras el stream está caído el worker conserva su último
  modo aplicado. El consumo se detiene de todos modos porque el contexto del
  stream cancela el consumer; a diferencia de una pausa, esto cancela el job
  activo, que queda sin confirmar para su reentrega. Al reconectar se repite la sincronización
  inicial antes de consumir, de modo que un modo cambiado en el repositorio
  durante la desconexión se aplica antes del primer `Fetch`.
- **Reporte**: cada heartbeat incluye `state` (estado efectivo) y
  `applied_mode`/`applied_revision` tomados de `Sync.Applied()`. El coordinador
  los expone en el objeto `availability` de `GET /api/v1/workers/:id` y
  `GET /api/v1/workers`; `current` es `false` si el worker está `offline` o no
  hubo reporte.

## Pausa

`Pause()` solo cambia el estado deseado a `Paused`. Sus garantías son:

- Una vez que `Pause()` retorna, no se inician nuevas adquisiciones
  (`AcquireJob`) salvo una cuya comprobación previa a la adquisición ya haya
  pasado. Esa comprobación es el punto de linealización de la pausa: si la
  pausa llega después, la adquisición y su ejecución continúan normalmente.
- Un job ya adquirido o en ejecución nunca se interrumpe: las renovaciones de
  lease y de entrega, el progreso, `CompleteJob`/`FailJob` y `DoubleAck`
  continúan sin cambios. Después del ack, la siguiente iteración del bucle
  queda bloqueada en espera hasta que el worker se reanude.
- El bucle del consumer no hace `Fetch` mientras está pausado.
- Si el bucle interno de reintentos de adquisición está esperando entre
  reintentos ante errores `Unavailable` cuando llega la pausa, puede completar
  el intento: la comprobación se ejecuta una sola vez, antes del primer RPC.

## Reanudación

`Resume()` cambia el estado deseado a `Enabled` y despierta inmediatamente al
consumer bloqueado. No hay sondeo ni espera basada en temporizadores: la espera
usa un canal que se cierra con cada cambio de estado. El coordinador tarda
hasta un heartbeat en ver el estado efectivo actualizado (`IDLE`) después de la
reanudación; hasta entonces puede responder `RETRY_LATER` a una adquisición,
que el consumer devuelve al broker sin consumir el intento.

## Entregas recibidas mientras el worker está pausado

Si el broker entrega un mensaje mientras el worker está pausado (por ejemplo,
porque un `Fetch` ya estaba en vuelo o terminó justo después de la pausa), el
consumer lo decodifica, comprueba el modo justo antes de `AcquireJob` y, si está
pausado, devuelve la entrega con un NAK simple (`Nak()`, sin retraso). No se
llama a `AcquireJob`, de modo que no se consume ningún intento del job y el
mensaje queda disponible de inmediato para otros workers. El worker pausado no
hará un nuevo `Fetch`, por lo que no volverá a tomar ese mensaje mientras siga
pausado.

## Heartbeats y conexión

La conexión gRPC, el stream y los heartbeats siguen activos mientras el worker
está pausado. Los heartbeats informan el estado efectivo descrito arriba: un
worker pausado y sin trabajo informa `PAUSED`, y si está terminando un job
informa `BUSY`. El heartbeat también transporta el modo aplicado
(`applied_mode=PAUSED` mientras termina el job), por lo que la API REST muestra
`state=busy` junto con `availability.applied_mode=paused`.

## `WORKER_START_PAUSED`

Variable de entorno opcional para fijar el estado deseado cuando el coordinador
informa que no existe un modo persistido para el worker (`NOT_SET`):

- sin definir o `false`: el worker arranca `Enabled` en ausencia de modo
  persistido;
- `true`: el worker arranca `Paused` en ausencia de modo persistido;
- cualquier otro valor produce un error de arranque.

Se parsea con el mismo parser booleano del runtime (`parseBoolEnv`, sin
distinguir mayúsculas y espacios exteriores). El registro inicial informa
`PAUSED` cuando el worker arranca pausado. Si existe un modo persistido, ese
modo tiene precedencia y se aplica en la sincronización inicial.

## Limitaciones actuales

- No hay push inmediato: un cambio persistido se entrega como máximo en el
  siguiente heartbeat y la latencia depende del intervalo de heartbeat.
- La pausa no es inmediata: no cancela jobs en curso ni detiene un `Fetch` que
  ya está bloqueado esperando mensajes. Si la pausa llega durante un `Fetch`
  largo, se aplica en la comprobación previa a la adquisición o, si no hay
  mensaje, en la siguiente iteración del bucle.
- Un mensaje devuelto con NAK mientras el worker está pausado queda disponible
  para el broker. Con `MaxAckPending=1`, JetStream lo reentrega al siguiente
  worker que haga `Fetch`, aunque sea el mismo worker si se reanuda antes que
  cualquier otro.
- Si se restaura una base SQLite con revisiones menores que la última aplicada
  por el worker, esas revisiones se ignoran hasta que se escriba una revisión
  mayor; el worker no reinicia su revisión aplicada al reconectar.
- No se implementa `ReleaseJob` ni se modifica la topología de JetStream.

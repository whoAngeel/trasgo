# Disponibilidad del worker

La disponibilidad deseada del worker (`Enabled` o `Paused`) es independiente de
su ciclo de vida como proceso. Un worker pausado sigue conectado al
coordinador, mantiene los heartbeats y conserva los leases de los jobs que ya
estaban en ejecución. La pausa es siempre gradual: nunca interrumpe un job en
curso.

## Estado deseado y estado efectivo

- **Estado deseado**: `Enabled` o `Paused`. Lo mantiene `internal/availability`
  y por ahora solo se fija al arrancar.
- **Estado efectivo**: el valor que se informa al coordinador en el registro y
  en cada heartbeat:
  - hay un job en ejecución → `BUSY`, incluso si el estado deseado es `Paused`;
  - no hay job en ejecución y el estado deseado es `Paused` → `PAUSED`;
  - no hay job en ejecución y el estado deseado es `Enabled` → `IDLE`.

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
usa un canal que se cierra con cada cambio de estado.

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
informa `BUSY`.

## `WORKER_START_PAUSED`

Variable de entorno opcional para fijar el estado deseado al arrancar:

- sin definir o `false`: el worker arranca `Enabled` (comportamiento por
  defecto, idéntico al anterior a esta funcionalidad);
- `true`: el worker arranca `Paused`;
- cualquier otro valor produce un error de arranque.

Se parsea con el mismo parser booleano del runtime (`parseBoolEnv`, sin
distinguir mayúsculas y espacios exteriores). El registro inicial informa
`PAUSED` cuando el worker arranca pausado.

## Limitaciones actuales

- No existe una interfaz remota para llamar a `Pause()` o `Resume()` en
  tiempo de ejecución. Solo están el modo inicial (`WORKER_START_PAUSED`) y la
  API probada de `internal/availability`.
- La pausa no es inmediata: no cancela jobs en curso ni detiene un `Fetch` que
  ya está bloqueado esperando mensajes. Si la pausa llega durante un `Fetch`
  largo, se aplica en la comprobación previa a la adquisición o, si no hay
  mensaje, en la siguiente iteración del bucle.
- Un mensaje devuelto con NAK mientras el worker está pausado queda disponible
  para el broker. Con `MaxAckPending=1`, JetStream lo reentrega al siguiente
  worker que haga `Fetch`, aunque sea el mismo worker si se reanuda antes que
  cualquier otro.
- No se implementa `ReleaseJob` ni se modifica la topología de JetStream.

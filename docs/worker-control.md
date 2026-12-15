# Control de disponibilidad deseada del worker

El modo deseado de cada worker (`enabled` o `paused`) se persiste por worker en
SQLite y se expone mediante la API REST protegida. El coordinador entrega ese
modo al worker en las respuestas de heartbeat del stream Connect existente y el
worker lo aplica con su controlador de disponibilidad local.

## Modo deseado y estado efectivo

- **Modo deseado**: `enabled` o `paused`. Es la preferencia registrada por el
  operador y la que persiste el coordinador en la tabla `worker_control`.
  Solo cambia cuando se llama a `PUT /api/v1/workers/:id/availability`.
- **Estado efectivo**: lo que el worker informa al coordinador en el registro y
  en cada heartbeat (`IDLE`, `BUSY`, `PAUSED`). No se persiste en esta tabla.
  Un worker pausado sigue conectado, mantiene sus heartbeats y termina los jobs
  que ya estaban en ejecución.
- **Disponibilidad aplicada**: el modo y la revisión que el worker confirma en
  sus heartbeats (`applied_mode`, `applied_revision`). El coordinador la guarda
  en memoria y la muestra en la API REST.

## Endpoints

Ambos endpoints están dentro de `/api/v1`, por lo que requieren el mismo token
bearer que el resto de la API. Todas las respuestas de error tienen la forma
`{"error":"mensaje"}`.

### Consultar el modo deseado

```bash
curl -s \
  -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/v1/workers/desktop-01/availability
```

- `200 OK`:
  ```json
  {
    "worker_id": "desktop-01",
    "desired_mode": "paused",
    "revision": 2,
    "updated_at": "2026-12-14T10:00:00Z"
  }
  ```
- `400 Bad Request` con `{"error":"invalid worker_id"}` si el identificador no
  es válido.
- `404 Not Found` con `{"error":"desired mode not set"}` si el worker nunca
  tuvo un modo deseado registrado. No existe un valor por defecto implícito.
- `503 Service Unavailable` con `{"error":"worker control unavailable"}` si la
  API se inició sin el repositorio de control de workers.

### Fijar el modo deseado

```bash
curl -s -X PUT \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"desired_mode":"paused"}' \
  http://localhost:8080/api/v1/workers/desktop-01/availability
```

El cuerpo debe ser exactamente un objeto JSON con el campo `desired_mode`, sin
campos desconocidos y con un tamaño máximo de 1 KiB.

- `200 OK` con los mismos campos que `GET` más `"changed"`:
  ```json
  {
    "worker_id": "desktop-01",
    "desired_mode": "paused",
    "revision": 2,
    "updated_at": "2026-12-14T10:00:00Z",
    "changed": true
  }
  ```
- `400 Bad Request` con `{"error":"invalid worker_id"}` si el identificador no
  es válido, o con `{"error":"desired_mode must be enabled or paused"}` si el
  cuerpo o el modo no son válidos.
- `503 Service Unavailable` si la API se inició sin el repositorio de control de
  workers.

La respuesta confirma únicamente que el modo quedó persistido en el
coordinador; no confirma que el worker lo esté aplicando. La entrega ocurre en
el siguiente heartbeat y puede tardar hasta un intervalo de heartbeat.

## Entrega por heartbeat

En cada `HeartbeatResponse` del stream `Connect` el coordinador incluye:

- `desired_status`:
  - `DESIRED_STATUS_SET`: existe una fila en `worker_control`; `desired_mode` y
    `desired_revision` llevan el modo y la revisión persistidos.
  - `DESIRED_STATUS_NOT_SET`: no existe fila para el worker. El worker aplica
    `WORKER_START_PAUSED` al sincronizar el inicio de la sesión.
  - `DESIRED_STATUS_UNAVAILABLE`: la consulta falló (por ejemplo, un error de
    SQLite) o el coordinador no tiene repositorio configurado. Nunca se trata
    como `NOT_SET`.
  - `DESIRED_STATUS_UNSPECIFIED`: coordinador antiguo que no informa el modo
    deseado.
- `desired_mode`: `DESIRED_MODE_ENABLED` o `DESIRED_MODE_PAUSED` cuando el
  estado es `SET`.
- `desired_revision`: revisión persistida cuando el estado es `SET`.

El worker informa en `HeartbeatRequest` su `applied_mode` y
`applied_revision`. El coordinador registra esos valores en memoria junto con
la hora del reporte y registra en el log cada cambio de disponibilidad aplicada
(`worker availability applied worker=... mode=... revision=...`). El lookup usa
la identidad del certificado mTLS cuando existe; en modo de desarrollo sin TLS
usa el `worker_id` del stream. La consulta tiene un timeout corto y nunca crea
filas.

## Precedencia y estado al arranque

1. Si el coordinador informa `SET`, el worker aplica el modo persistido, aunque
   sea distinto de `WORKER_START_PAUSED`.
2. Si informa `NOT_SET`, el worker aplica el modo indicado por
   `WORKER_START_PAUSED` (`true` equivale a `paused`, ausente o `false` a
   `enabled`).
3. Si informa `UNAVAILABLE` o `UNSPECIFIED`, el worker no inicia el consumo y
   la sesión termina con error; el bucle de reconexión reintenta y repite la
   sincronización.
4. Si informa `NOT_SET` cuando el worker ya aplicó una revisión persistida,
   conserva el modo de esa revisión: `WORKER_START_PAUSED` solo se usa si el
   worker nunca aplicó una revisión.

## Retención durante la operación

Después de la sincronización inicial, cada `HeartbeatAck` vuelve a evaluarse.
Si un ack no confirma el modo deseado (`UNAVAILABLE`, `UNSPECIFIED`, un estado
o modo desconocido, o la misma revisión con otro modo), el worker queda
retenido:

- el controlador se pausa de forma controlada: no hay nuevos `Fetch` ni
  `AcquireJob`, y un job en curso termina y confirma normalmente;
- el modo y la revisión aplicados no cambian, de modo que una sincronización
  fallida no altera la última revisión aplicada;
- el stream sigue abierto; el heartbeat informa `state` `PAUSED` (o `BUSY`
  mientras termina el job) junto con el modo aplicado sin cambios.

Solo una confirmación libera la retención y restaura el modo aplicado: un
`SET` con una revisión mayor válida, o con la misma revisión aplicada y el
mismo modo. Una revisión menor se ignora y mantiene la retención. `NOT_SET`
libera la retención solo si el worker nunca aplicó una revisión persistida;
si ya aplicó una, `NOT_SET` contradice la intención conocida: no la modifica
ni libera la retención.
El log registra la retención y la liberación una vez por transición.

La sincronización inicial ocurre antes de iniciar el consumo: el worker envía
un heartbeat inmediatamente, espera el primer `HeartbeatAck` y aplica el modo
antes de iniciar el bucle periódico de heartbeats y el consumer. Si la consulta
del coordinador falla o el worker no conoce el estado deseado, no se hace
`Fetch` ni `AcquireJob`.

## Latencia

El modo deseado se entrega solo en las respuestas de heartbeat; no existe push
ni sondeo adicional. Un cambio hecho con `PUT` puede tardar hasta un intervalo
de heartbeat en aplicarse en el worker (incluido el tiempo necesario para que
el worker emita el siguiente heartbeat). La pausa es gradual: un job en curso
termina normalmente antes de que el worker deje de adquirir nuevos jobs.

## Semántica de revisión

- La primera escritura de un worker crea la fila con `revision` igual a 1 y
  `changed` igual a `true`.
- Repetir el modo ya almacenado es idempotente: `revision`, `updated_at` y el
  modo no cambian, y `changed` es `false`.
- Cada cambio real de modo incrementa `revision` en 1, de forma monotónica y
  sin incrementos perdidos aunque haya escrituras concurrentes.
- En el worker, una revisión menor que la ya aplicada se ignora sin error; la
  misma revisión con el mismo modo es idempotente; la misma revisión con un
  modo distinto es un error (`ErrInconsistentRevision`) y conserva el modo
  aplicado; una revisión mayor actualiza el modo y la revisión aplicada.

## Desconexión y reconexión

Si se pierde el stream, el worker conserva en memoria el último modo aplicado.
El consumo se detiene de todos modos porque la cancelación del stream cancela
el contexto del consumer, incluidas las renovaciones y la ejecución en curso.

Detener el stream no es una pausa controlada. La pausa (o la retención) deja
terminar el job en curso, que se completa y confirma. La caída del stream, en
cambio, cancela el job activo: el proceso de ejecución se interrumpe, no se
llama a `CompleteJob` ni a `FailJob` y la entrega queda sin confirmar, de modo
que JetStream la reentrega o el reaper recupera el job al vencer el lease.
Al reconectar se repite la sincronización inicial antes de volver a consumir,
con el mismo estado de revisión aplicada: un cambio hecho en el repositorio
mientras el worker estaba desconectado se aplica antes del primer `Fetch`.

## Observabilidad en la API REST

`GET /api/v1/workers/:id` y `GET /api/v1/workers` conservan el campo `state`
con el estado efectivo e incluyen un objeto `availability`:

```json
{
  "state": "busy",
  "availability": {
    "applied_mode": "paused",
    "applied_revision": 2,
    "reported_at": "2026-12-14T10:00:00Z",
    "current": true
  }
}
```

- `applied_mode`: `"enabled"`, `"paused"` o `null` si el worker nunca informó
  disponibilidad.
- `applied_revision`: última revisión aplicada informada por el worker (`0` si
  nunca se informó una revisión).
- `reported_at`: instante del último reporte en formato RFC3339, o `null`.
- `current`: `true` cuando hay un reporte y el estado efectivo no es
  `offline`; `false` si el worker está `offline` o no hay reporte. Un worker
  `offline` conserva los campos aplicados como datos obsoletos pero
  explícitamente no vigentes.

Mientras un worker pausado termina un job en curso, su estado efectivo es
`busy` y `availability.applied_mode` es `paused`.

## Workers desconocidos u offline

Se puede fijar o consultar el modo deseado de cualquier identificador válido,
aunque el worker no esté registrado o esté offline. La operación no registra al
worker, no lo autentica y no consulta el registro en memoria. Los
identificadores válidos cumplen `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` (sin `/`,
compatibles con la regla de identidad del certificado gRPC). El modo queda
pendiente y se entrega cuando el worker se conecte.

## Limitaciones

- No hay push inmediato ni canal separado: la entrega depende del siguiente
  heartbeat, por lo que la latencia está acotada por el intervalo de heartbeat.
- No se guarda historial de cambios ni se persisten heartbeats, disponibilidad
  aplicada o estados efectivos; esos datos viven en memoria del coordinador y
  se pierden al reiniciarlo hasta el siguiente heartbeat.
- Si se restaura una base SQLite con revisiones menores que las ya aplicadas
  por un worker, el worker ignorará esas revisiones hasta que el coordinador
  escriba una revisión mayor. No hay resincronización forzada ni forma de
  reiniciar la revisión sin cambiar el modo o recrear la fila.
- No se implementa `ReleaseJob` ni se interrumpe un job en curso al pausar.
- Una revisión inconsistente o un coordinador que no responde el modo deseado
  retienen al worker sin límite de tiempo: no consume hasta que un ack confirme
  el modo (por ejemplo, tras escribir una revisión mayor con `PUT`).
- El modo deseado se guarda por identificador de worker sin comprobar que el
  worker exista en el registro, por lo que pueden quedar filas de workers que
  nunca se conecten.

# Control de disponibilidad deseada del worker

El modo deseado de cada worker (`enabled` o `paused`) se persiste por worker en
SQLite y se expone mediante la API REST protegida. Esta etapa solo guarda la
preferencia del operador: no envía nada al worker ni modifica su estado
efectivo.

## Modo deseado y estado efectivo

- **Modo deseado**: `enabled` o `paused`. Es la preferencia registrada por el
  operador y la que persiste el coordinador en la tabla `worker_control`.
  Solo cambia cuando se llama a `PUT /api/v1/workers/:id/availability`.
- **Estado efectivo**: lo que el worker informa al coordinador en el registro y
  en cada heartbeat (`IDLE`, `BUSY`, `PAUSED`). No se persiste en esta tabla.
  Un worker pausado sigue conectado, mantiene sus heartbeats y termina los jobs
  que ya estaban en ejecución.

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
coordinador; no confirma que el worker lo esté aplicando.

## Semántica de revisión

- La primera escritura de un worker crea la fila con `revision` igual a 1 y
  `changed` igual a `true`.
- Repetir el modo ya almacenado es idempotente: `revision`, `updated_at` y el
  modo no cambian, y `changed` es `false`.
- Cada cambio real de modo incrementa `revision` en 1, de forma monotónica y
  sin incrementos perdidos aunque haya escrituras concurrentes.

## Workers desconocidos u offline

Se puede fijar o consultar el modo deseado de cualquier identificador válido,
aunque el worker no esté registrado o esté offline. La operación no registra al
worker, no lo autentica y no consulta el registro en memoria. Los
identificadores válidos cumplen `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` (sin `/`,
compatibles con la regla de identidad del certificado gRPC).

## Limitaciones

- El worker todavía no lee este modo: un `PUT` solo persiste la preferencia en
  el coordinador. La entrega al worker queda para una etapa posterior.
- No se guarda historial de cambios ni se persisten heartbeats o estados
  efectivos.
- No se envía nada al worker por gRPC ni por NATS en esta etapa; el modo
  efectivo que informa el worker no cambia como consecuencia de la API.
- El modo deseado se guarda por identificador de worker sin comprobar que el
  worker exista en el registro, por lo que pueden quedar filas de workers que
  nunca se conecten.

# Contrato de la API de monitorización

Contrato de la superficie de consulta y eventos para el dashboard operativo.
La tarea 1 implementa el acceso de solo lectura y las proyecciones seguras de
los `GET` existentes. Los endpoints `/api/v1/monitor/*` quedan definidos aquí
para la tarea 2; el flujo SSE está implementado en la tarea 3.

## Credenciales y autorización

La API mantiene `COORDINATOR_API_TOKEN` como credencial de lectura y escritura.
Opcionalmente, `COORDINATOR_API_READ_TOKEN` (o el alias
`COORDINATOR_API_READONLY_TOKEN`) configura una credencial distinta de solo
lectura.

| Credencial | `GET`/`HEAD` | `POST`/`PUT`/otros |
| --- | --- | --- |
| `COORDINATOR_API_TOKEN` | Permitido, proyección completa de siempre | Permitido |
| `COORDINATOR_API_READ_TOKEN` | Permitido, proyección segura | `403 {"error":"forbidden"}` |

- El token de escritura sigue siendo obligatorio por defecto. El token de
  lectura es opcional y no sustituye al de escritura.
- El token de lectura debe tener al menos 64 caracteres, sin espacios ni
  caracteres de control, y no puede ser igual al de escritura.
- `COORDINATOR_API_INSECURE=true` es contradictorio con cualquiera de los dos
  tokens. Sin tokens, el arranque sigue fallando.
- Credenciales ausentes, incorrectas o mal formadas devuelven `401` con
  `WWW-Authenticate: Bearer realm="trasgo"` y `{"error":"unauthorized"}`.
- El rechazo de escritura con el token de lectura ocurre antes del handler: no
  crea jobs, no sube documentos y no modifica disponibilidad.
- `GET /health` sigue siendo público y solo responde `{"status":"ok"}`.

## Superficie de consulta

### Existente en tarea 1

Con el token de lectura solo se permiten `GET` y `HEAD` sobre `/api/v1`.
Las respuestas usan proyecciones que no exponen parámetros de jobs, resultados,
contenido de documentos, credenciales ni detalles internos:

- `GET /api/v1/jobs` y `GET /api/v1/jobs/:id`: lista/detalle con `id`, `type`,
  `state`, `worker_id`, `document_id`, `progress`, `attempts`, `created_at`,
  `updated_at`, `started_at` y `finished_at`. Se omiten `input`, `result` y
  `error`. El filtro existente `?state=` se conserva.
- `GET /api/v1/documents/:id`: metadatos operativos `id`, `content_type`,
  `size_bytes`, `width`, `height`, `state`, `created_at` y `updated_at`. Se
  omiten `original_name`, `sha256` y `error`, además del objeto almacenado.
- `GET /api/v1/workers`, `GET /api/v1/workers/:id` y
  `GET /api/v1/workers/:id/availability`: estado efectivo, última comunicación
  y disponibilidad aplicada, sin credenciales.
- `GET /health`: comprobación pública de que el coordinador responde.

El token de escritura conserva sin cambios sus respuestas y sus operaciones de
escritura.

### Definida para tarea 2

Todos los endpoints nuevos requieren el token de lectura y comparten las reglas
de proyección segura. Los errores usan mensajes fijos y breves; nunca incluyen
rutas internas, SQL, credenciales, URLs con secretos ni trazas.

- `GET /api/v1/monitor/health`: `{checked_at, cursor, coordinator: {available,
  version?}, dependencies: {nats, sqlite, object_storage}}`. Cada dependencia
  tiene `{status: "ok"|"degraded"|"unavailable", checked_at, error?}`, se
  comprueba con timeout y sin efectos de escritura. Un timeout es
  `unavailable`; no bloquea la respuesta del coordinador. `/health` no se
  presenta como salud de las dependencias.
- `GET /api/v1/monitor/overview`: `{checked_at, cursor, coordinator,
  dependencies, workers: {idle, busy, paused, offline, stale}, jobs: {pending,
  assigned, running, completed, failed, canceled}}`.
- `GET /api/v1/monitor/workers` y `GET /api/v1/monitor/workers/:id`:
  proyección operativa de workers con estado efectivo, última comunicación,
  disponibilidad aplicada y marcas de datos no disponibles o desactualizados.
  La lista responde `{items: [MonitorWorker], cursor}`. Los estados en memoria
  ausentes tras un reinicio se representan como no disponibles hasta que el
  worker vuelva a reportarse.
- `GET /api/v1/monitor/jobs`: lista paginada por cursor con filtros `state`,
  `type` y búsqueda `q` por identificador. Parámetros: `cursor` opcional y
  `limit` acotado (50 por defecto, máximo 100). Respuesta: `{items:
  [MonitorJob], next_cursor?, cursor}`. Un cursor inválido devuelve `400`; el
  orden es estable y el cursor no se reutiliza para desplazar filas tras
  cambios.
- `GET /api/v1/monitor/jobs/:id`: `MonitorJob` con los campos operativos del
  job, incluido `attempts` y un `last_error` saneado y acotado. No incluye
  `input`, `result`, historial por intento ni contenido de documentos.

`MonitorJob` contiene `id`, `type`, `state`, `worker_id`, `document_id`,
`progress`, `attempts`, `last_error?`, `created_at`, `updated_at`,
`started_at?` y `finished_at?`. `cursor` es el identificador de secuencia de
eventos del coordinador en el instante de la instantánea.

## Eventos SSE (tarea 3)

- Endpoint: `GET /api/v1/monitor/events` con token de lectura (o el token de
  escritura, que conserva el acceso `GET`). Las conexiones SSE no heredan los
  timeouts cortos de escritura/lectura del servidor REST.
- Cabeceras: `Content-Type: text/event-stream`, `Cache-Control: no-cache`,
  `X-Accel-Buffering: no` y volcado inmediato tras cada evento, sin
  almacenamiento intermedio que retrase eventos.
- Formato: eventos SSE con `id`, `event` y una sola línea `data` JSON. El `id`
  es el cursor opaco del evento; su parte de secuencia es monótona dentro del
  proceso. El formato concreto del cursor es `v1.<instancia>.<secuencia>`,
  donde `<instancia>` identifica el proceso del coordinador. El cliente no
  debe interpretarlo ni construirlo; únicamente reenviarlo tal cual.
- Tipos:
  - `job.updated`: `{job: MonitorJob}`. `MonitorJob` incluye `last_error`
    opcional, saneado (URLs, rutas y valores con aspecto de credencial
    redactados; una sola línea) y acotado a 200 caracteres. Se publica en
    altas y mutaciones exitosas de jobs: creación, adquisición/renovación de
    lease, inicio, progreso, finalización/fallo y recuperación de leases
    expirados.
  - `worker.updated`: proyección operativa del worker con los mismos campos
    que `GET /api/v1/workers/:id` (`id`, `hostname`, `gpu_model`,
    `vram_bytes`, `capabilities`, `state` efectivo, `registered_at`,
    `last_seen` y `availability`). Se publica al registrar al worker, en cada
    heartbeat (incluida la disponibilidad aplicada) y cuando el estado
    efectivo cambia a `offline` por vencer el TTL en el coordinador.
  - `availability.updated`: `{worker_id, desired_mode, revision, updated_at}`.
    Se publica solo cuando un `PUT` modifica realmente la disponibilidad
    deseada; repetir el modo actual no emite evento.
  - `health.updated`: `{checked_at, coordinator, dependencies}`. Se publica
    cuando una comprobación de salud observada por el coordinador cambia el
    estado o error de coordinador/NATS/SQLite/almacenamiento de objetos. La
    primera instantánea observada solo establece la línea base porque el
    cliente ya la obtiene por REST.
  - `resync`: `{reason: "cursor_expired"|"stream_restarted"|"gap"}`. Lleva como
    `id` el cursor vigente del coordinador. Indica que el cliente debe
    descartar lo que no pueda verificar y obtener una instantánea nueva; tras
    escribirlo el coordinador cierra el flujo para que no se presente como
    vigente.
- Recuperación coherente: el cliente obtiene una instantánea REST que incluye
  `cursor` y abre el flujo con `?after=<cursor>` (o, si no hay query, con la
  cabecera `Last-Event-ID`). El coordinador conserva un búfer acotado en
  memoria (256 eventos recientes por defecto) y entrega en orden todos los
  eventos posteriores al cursor antes de continuar en vivo, sin ventana de
  pérdida entre ambos tramos.
  - Sin cursor, el flujo empieza en el instante de conexión y solo entrega
    eventos nuevos; el cliente debe obtener una instantánea antes.
  - Un cursor con formato inválido, de otra instancia o posterior al último
    evento responde `resync` con razón `stream_restarted`.
  - Un cursor de este proceso cuyos eventos posteriores ya salieron del búfer
    responde `resync` con razón `cursor_expired`.
  - Si un cliente conectado queda rezagado y el búfer descarta eventos que aún
    no recibió, recibe `resync` con razón `gap`.
  - El `cursor` de una instantánea se captura antes de leer los datos de la
    instantánea, de modo que cualquier evento publicado durante la lectura
    queda disponible para el flujo posterior. El cliente repite instantánea +
    flujo tras un `resync`; los datos anteriores se marcan como desactualizados
    hasta completar esa recuperación.

## Datos que nunca se exponen al dashboard

- `input`, `result`, contenido o cuerpo de documentos y parámetros completos de
  jobs.
- Lease tokens, tokens o digests de finalización, `acquire_request_id` y
  cualquier credencial o cabecera `Authorization`.
- Claves de objetos, rutas internas, consultas SQL y detalles crudos de
  almacenamiento.
- Errores sin sanear que puedan incluir parámetros, contenido de documentos o
  secretos. Los errores operativos visibles se acotan a mensajes breves y
  estables.

## Limitaciones actuales

- Un único token de solo lectura, sin usuarios, roles por endpoint ni rotación
  automática; cambiarlo requiere reiniciar el coordinador.
- La credencial de lectura autoriza por método (`GET`/`HEAD`) sobre `/api/v1`;
  no sustituye al token de escritura ni permite operaciones de escritura.
- Los eventos viven solo en memoria: tras reiniciar el coordinador se pierden
  el búfer y los cursores anteriores, que se recuperan con `resync`
  (`stream_restarted`) y una instantánea nueva. No hay historial persistente.
- El búfer SSE y el número de conexiones simultáneas comparten los recursos del
  coordinador; un cliente que no consume a tiempo recibe `resync` (`gap`) en
  lugar de ralentizar a los demás.
- `health.updated` se apoya en las comprobaciones de salud que ejecuta el
  coordinador (por ejemplo `GET /api/v1/monitor/health`); no hay un planificador
  periódico independiente ni alertas externas.
- Las instantáneas `/api/v1/monitor/overview`, `/workers` y `/jobs` capturan el
  cursor de eventos antes de leer sus datos; el flujo SSE se consume después
  con ese cursor. Los contadores de workers incluyen como `offline` los estados
  en memoria ausentes tras un reinicio hasta que el worker se reporta de nuevo.

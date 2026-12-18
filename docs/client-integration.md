# Integración de clientes

Guía para integrar un cliente (frontend, backend, CLI o bot) con la API REST
de Trasgo. El contrato detallado vive en `docs/rest-auth.md`,
`docs/job-types.md`, `docs/documents.md`, `docs/worker-control.md` y
`docs/monitoring-dashboard-api.md`; este documento cubre la arquitectura del
cliente, las credenciales y el flujo de integración.

## Arquitectura: frontend + backend (BFF)

El coordinador no añade cabeceras CORS y exige un token Bearer compartido, así
que un frontend no debe llamar a la API directamente. El patrón recomendado es
un backend propio (BFF) en el mismo origen que el frontend:

```
navegador -> /api/... (BFF same-origin) -> coordinador Trasgo (HTTPS + Bearer)
```

- El token vive solo en variables de entorno del servidor. Nunca en el bundle
  del navegador, en variables `VITE_*`/`NEXT_PUBLIC_*`/`PUBLIC_*`, en
  almacenamiento del navegador ni en logs.
- El BFF expone únicamente las rutas y métodos que necesita la interfaz, con
  una lista blanca explícita; no reenvía rutas, cabeceras ni query strings
  arbitrarios, y no sigue redirecciones al reenviar `Authorization`.
- Una interfaz de solo lectura solo debe permitir `GET` sobre
  `/api/v1/monitor/*` (y los `GET` de lectura necesarios).
- Los frameworks full-stack (Next.js, SvelteKit, Remix, etc.) pueden usar sus
  rutas de servidor como BFF. En desarrollo local, un proxy del servidor de
  desarrollo (por ejemplo Vite) puede apuntar al BFF local; en producción hace
  falta el BFF igualmente.

## Credenciales y configuración

| Variable | Uso |
|---|---|
| `TRASGO_API_URL` | URL base HTTPS del coordinador (por ejemplo `https://trasgo.home.whoangel.work`) |
| `COORDINATOR_API_TOKEN` | Token de lectura y escritura (`openssl rand -hex 32`, mínimo 64 caracteres). Solo en el servidor/BFF |
| `COORDINATOR_API_READ_TOKEN` | Token opcional distinto, solo `GET`/`HEAD`; devuelve proyecciones seguras y rechaza escrituras con `403`. Recomendado para vistas de monitorización |

No hay usuarios ni JWT: son tokens estáticos por despliegue y la rotación
requiere cambiar la variable y reiniciar el coordinador (ver
`docs/rest-auth.md`). Los certificados gRPC/mTLS y las credenciales de NATS son
solo para el worker; un cliente REST no los necesita. `GET /health` es público;
todo `/api/v1/*` exige `Authorization: Bearer <token>` (sin token: `401`).

## Qué necesita cada superficie

| Necesidad | Endpoints | Token |
|---|---|---|
| Crear y seguir jobs | `POST /api/v1/jobs`, `GET /api/v1/jobs`, `GET /api/v1/jobs/:id` | Escritura para crear; cualquiera para leer |
| Subir imágenes y referenciarlas desde jobs OCR | `POST /api/v1/documents` (multipart, campo `file`), `GET /api/v1/documents/:id` | Escritura para subir |
| Ver workers y pausar/reanudar | `GET /api/v1/workers`, `GET /api/v1/workers/:id`, `GET/PUT /api/v1/workers/:id/availability` | Lectura para GET; escritura para `PUT` |
| Monitorización y eventos en vivo | `/api/v1/monitor/*`, incluido `GET /api/v1/monitor/events` (SSE) | Lectura (`GET`/`HEAD`) |

## Reglas de negocio que afectan a la interfaz

- Los tipos admitidos dependen de `COORDINATOR_ENABLED_JOB_TYPES` (por defecto
  `simulation,matmul`). No asumir que `ocr` está habilitado: `POST /api/v1/jobs`
  responde `422` para un tipo conocido pero deshabilitado. El worker estándar
  ejecuta `simulation` y `matmul`; `object_detection` está en el dominio pero no
  es ejecutable.
- `input` es siempre una cadena JSON dentro de `input` (máximo 4096
  caracteres): texto no vacío para `simulation`, `{"size":N}` (1..8192) para
  `matmul`, y `{"document_id":"<uuid>"}` para `ocr`, que exige un documento en
  estado `ready` (ver `docs/job-types.md`).
- `POST /api/v1/documents` acepta PNG/JPEG detectados por contenido: archivo
  máximo 10 MiB, cuerpo multipart máximo 11 MiB, cada lado 64–4096 px y como
  máximo 12 000 000 píxeles. `502 document upload outcome unknown` incluye el
  `id` y deja el documento en `uploading`; mostrar ese estado y consultar
  `GET /api/v1/documents/:id` en lugar de reintentar a ciegas (ver
  `docs/documents.md`).
- Los estados de un job son `pending`, `assigned`, `running`, `completed`,
  `failed` y `canceled`; `progress` va de 0 a 100. No hay endpoint REST de
  cancelación.
- `PUT /workers/:id/availability` persiste el modo deseado (`enabled` o
  `paused`) y el worker lo aplica en el siguiente heartbeat; la pausa es
  gradual (termina el job en curso). La interfaz debe esperar a que
  `GET /workers/:id` refleje `state: paused` antes de dar la pausa por efectiva
  (ver `docs/worker-control.md`).
- El token de escritura devuelve las respuestas completas; el de lectura omite
  `input`, `result` y `error` en jobs, y `original_name`, `sha256` y `error` en
  documentos.

## Monitorización en vivo (SSE)

1. Obtener primero una instantánea REST (`GET /api/v1/monitor/overview`, y la
   vista visible) y guardar su `cursor`.
2. Abrir `GET /api/v1/monitor/events?after=<cursor>` con `EventSource`
   same-origin contra el BFF; el BFF reenvía el stream sin almacenarlo en
   búfer (`Cache-Control: no-cache`, `X-Accel-Buffering: no`). El navegador no
   envía `Authorization`.
3. Aplicar los eventos (`job.updated`, `worker.updated`,
   `availability.updated`, `health.updated`) de forma idempotente.
4. Ante un error de red o `resync` (`cursor_expired`, `stream_restarted`,
   `gap`), cerrar el `EventSource`, marcar los datos como obsoletos, pedir una
   instantánea nueva y reconectar con el cursor nuevo y espera exponencial
   acotada.
5. Los cursores son opacos: no parsearlos ni construirlos. En listas
   paginadas, avanzar solo con `next_cursor` y recargar la primera página
   cuando los datos cambien en lugar de reutilizar un cursor antiguo.

Detalle completo en `docs/monitoring-dashboard-api.md`. El dashboard operativo
del repositorio (`docs/monitoring-dashboard-deployment.md`) es un ejemplo de
BFF de solo lectura con token de lectura y SSE.

## Verificación recomendada

- `GET /health` devuelve `{"status":"ok"}`.
- Sin token, `/api/v1/workers` devuelve `401`; con token de lectura, `POST
  /api/v1/jobs` a través del BFF devuelve `403`.
- Crear un job `simulation`, recibir `202` con `id` y verlo llegar a
  `completed`.
- Subir un PNG pequeño y comprobar `201` y `state: ready`.
- Abrir la instantánea de monitor, conectar el SSE con `?after=<cursor>` y
  verificar la recuperación tras `resync` o caída.
- Revisar que el bundle y los logs no contienen el token.

## Errores frecuentes

- Llamar al coordinador desde el navegador (falla por CORS y expone el token).
- Reenviar en el BFF rutas o verbos arbitrarios en lugar de una lista blanca.
- Parsear cursores o no cerrar el `EventSource` tras un `resync`.
- Tratar `PUT availability` como aplicado de inmediato o parar el servicio del
  worker como forma de "pausar" (interrumpe el job en curso).
- Asumir que `ocr` está habilitado o que `object_detection` se ejecuta.

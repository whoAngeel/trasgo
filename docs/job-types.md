# Tipos de job habilitados en el coordinador

El coordinador distingue tres conceptos:

- **Tipos conocidos por el dominio**: `simulation`, `ocr`, `object_detection`
  y `matmul` (`internal/job`). Es lo que acepta el modelo y el `CHECK` de
  SQLite. No se eliminan tipos del dominio.
- **Tipos habilitados en el despliegue**: los que la API HTTP admite, según
  `COORDINATOR_ENABLED_JOB_TYPES`.
- **Capacidades anunciadas por workers conectados**: lo que cada worker
  declara al conectarse. La admisión **no** las consulta.

## Configuración

```
COORDINATOR_ENABLED_JOB_TYPES=simulation,matmul
```

- Lista separada por comas; se recortan los espacios de cada entrada.
- Sin definir: se usa `simulation,matmul` y se registra el conjunto efectivo
  al arrancar (`enabled job types: simulation,matmul`).
- El coordinador **no arranca** si el valor es inválido:
  - vacío: `COORDINATOR_ENABLED_JOB_TYPES is set but empty`
  - entrada vacía: `COORDINATOR_ENABLED_JOB_TYPES: empty entry at position 2`
  - duplicado: `COORDINATOR_ENABLED_JOB_TYPES: duplicate job type "simulation"`
  - tipo desconocido (comparación exacta, sensible a mayúsculas):
    `COORDINATOR_ENABLED_JOB_TYPES: unknown job type "x" (known: simulation, ocr, object_detection, matmul)`

## Admisión (`POST /api/v1/jobs`)

La validación ocurre antes de crear el job y su evento de outbox, así que una
solicitud rechazada no escribe nada.

| Tipo | Respuesta |
|------|-----------|
| conocido y habilitado | `202 Accepted` (sin cambios) |
| conocido pero no habilitado | `422 {"error":"job type \"ocr\" is not enabled in this deployment"}` |
| desconocido | `400 {"error":"invalid job"}` (contrato existente) |

La decisión no depende de qué workers estén conectados: un job `matmul`
habilitado se acepta aunque `desktop-01` esté apagado; queda `pending` hasta
que un worker capaz lo adquiera.

## Jobs históricos incompatibles

Al arrancar, después de abrir y migrar SQLite y antes de servir, el
coordinador cuenta los jobs no terminales (`pending`, `assigned`, `running`)
cuyo tipo no está habilitado y registra una advertencia por tipo:

```
WARNING: inconsistent configuration: 2 non-terminal job(s) of type "ocr" are not enabled by COORDINATOR_ENABLED_JOB_TYPES=simulation,matmul; they are left untouched (no state change, no JetStream ack) and may block the shared queue until resolved manually
```

Es solo un reporte: no elimina jobs, no los marca como `failed` ni confirma
mensajes de JetStream. No impide el arranque (tampoco si la consulta falla).

## Limitaciones

La validación de admisión **no resuelve por sí sola** las configuraciones
incompatibles ni los trabajos históricos:

- Solo evita que la API introduzca nuevos mensajes de tipos no habilitados.
- Los jobs históricos de tipos deshabilitados y sus mensajes en JetStream
  siguen ahí. Con el consumidor compartido `GPU_WORKER` (`MaxAckPending=1`,
  `MaxDeliver=-1`) pueden seguir bloqueando la cola hasta que se resuelvan con
  una política durable explícita.
- Un tipo habilitado sin ningún worker capaz conectado también espera y puede
  bloquear la cola compartida.
- No hay routing por subjects, DLQ ni scheduler nuevo.

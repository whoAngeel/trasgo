# Reintentos y recuperación de trabajos

## Dos niveles de intentos

- **JetStream (`MaxDeliver = -1`)**: el broker solo transporta y reentrega. No limita los intentos de ejecución ni decide cuándo un trabajo ha fallado definitivamente.
- **SQLite (`maxAttempts = 3`)**: la política de ejecución vive en el coordinador. `attempt` se incrementa al conceder un lease de adquisición y el reaper recupera los leases vencidos.

Qué eventos consumen un intento (incrementan `attempt`):

| Evento | ¿Consume intento? |
| --- | --- |
| Entrega sin adquisición (por ejemplo `Unavailable`, `RETRY_LATER` o job ocupado) | No |
| Adquisición efectiva (`GRANTED`) | Sí |
| Lease vencido recuperado por el reaper | El intento ya se consumió al adquirir; el reaper no lo incrementa |
| Job ya terminal (`ALREADY_TERMINAL`) | No: se confirma la entrega sin ejecutar |
| Error recuperable del executor (`ErrRetryable`, `ErrLeaseLost`) | No en el momento: no hay `FailJob` ni ACK; el lease vence y la siguiente adquisición consumirá el siguiente intento |

## Recuperación de errores transitorios

- Durante la adquisición, `DeadlineExceeded` se reintenta en proceso (hasta `acquireAttempts = 3`, reutilizando el mismo `RequestID`). Un `Unavailable` u otro fallo de adquisición no confirma ni descarta la entrega: termina en `NakWithDelay` con el retraso configurado.
- Si el executor devuelve `ErrRetryable` o `ErrLeaseLost`, el supervisor interrumpe la ejecución sin `FailJob` y sin ACK. La entrega queda sin confirmar; la expiración del lease y la reentrega provocan un nuevo intento de ejecución, que cuenta como nuevo `attempt` al adquirirse.
- Tras tres intentos consumidos (por ejemplo, tres leases vencidos recuperados por el reaper), el trabajo pasa a `failed`.

## Topología de JetStream

`EnsureTopology` usa `CreateOrUpdateConsumer`. Un consumer existente con `MaxDeliver = 5`, por ejemplo, se actualiza en el mismo consumer (se conserva `Created`) hasta `MaxDeliver = -1`, `MaxAckPending = 1` y `AckWait = 30s`; no se elimina ni se recrea.

Con `MaxAckPending = 1` hay riesgo de bloqueo de cabeza de cola: un único trabajo lento o atascado bloquea el resto de la cola para ese consumer hasta que se confirma o vence `AckWait`.

## Fallos prolongados de infraestructura

Una caída larga puede agotar los 3 intentos. Por ejemplo, con el coordinador disponible pero S3/RustFS caído, los errores del executor son recuperables, pero cada pérdida de lease o expiración repetida consume un intento. Al llegar al límite, los trabajos quedan en `failed` y requieren reenvío manual.

## Limitaciones de la reconciliación de documentos

- El cursor de reconciliación vive en memoria: no persiste entre reinicios y avanza de forma rotatoria por lotes.
- Un `HEAD` con 404 nunca confirma ausencia (`ErrObjectNotFound` no equivale a `ErrKeyAbsent`).
- La ausencia se confirma solo si el `GET` devuelve el código de error `NoSuchKey` de la API S3.
- Errores persistentes de bucket, credenciales o red mantienen todos los documentos en `uploading` para revisarlos en pasadas posteriores.

## Nota sobre la etapa 9.6.6b

El fallo intermitente observado una vez en la etapa 9.6.6b no se reprodujo en 3+1 ejecuciones completas con `-race`. No se identificó el test afectado y no se afirma que esté corregido.

# Prueba integral segura (etapa 9.8e)

Prueba reproducible de extremo a extremo con todos los componentes en modo
seguro: coordinador real con SQLite, gRPC con mTLS, REST con token Bearer,
NATS aislado con TLS y permisos restringidos, RustFS existente y el worker
real con PaddleOCR en el equipo con GPU.

No añade funcionalidades ni cambia leases, heartbeats ni topología: usa los
binarios y la configuración de referencia del repositorio.

## Qué no toca

- **NATS del propietario:** el NATS de prueba corre en su propio contenedor
  (`trasgo-it-nats`), con la misma imagen (`nats:2.11-alpine`), en los puertos
  `127.0.0.1:14222` (clientes) y `127.0.0.1:18222` (monitorización), con su
  propio directorio de JetStream. La configuración se genera a partir de
  `deploy/nats/nats-server.conf` y mantiene los permisos sin cambios.
- **Datos de desarrollo:** el coordinador usa su propia base SQLite dentro del
  directorio de la corrida.
- **Servicios existentes:** el harness solo detiene los procesos que él mismo
  inició (por PID) y su propio contenedor.

## Requisitos

- Equipo con la GPU y el runtime de OCR ya instalado (el mismo de la prueba
  E2E de la etapa 9.6.5c).
- `docker`, `go`, `protoc`, `openssl`, `python3`, `curl`, `ss` y `pgrep`.
- Imagen `nats:2.11-alpine` disponible localmente. Si se usa otra, se indica en
  `TRASGO_IT_NATS_IMAGE`.
- Archivo de entorno (por defecto `.env` en la raíz del repositorio,
  configurable con `TRASGO_IT_ENV`). Debe ser compatible con `sh` y aportar:
  - `S3_*` del coordinador (RustFS);
  - `WORKER_OCR_PYTHON`, `WORKER_OCR_RUNTIME_DIR` y
    `WORKER_OCR_DOWNLOAD_ENDPOINT`, más el resto de la configuración habitual
    del worker.

  El harness elimina cualquier interruptor inseguro (`*_INSECURE`,
  `WORKER_START_PAUSED`, `WORKER_OCR_ALLOW_INSECURE_HTTP`), fija las
  direcciones y credenciales de la prueba y no pasa las credenciales S3 al
  worker.
- Puertos libres: `3051` (REST, fijo en el coordinador), `15051` (gRPC),
  `14222` y `18222`. Debe estar detenido cualquier coordinador o worker de
  desarrollo.

## Ejecución

```sh
git switch test/secure-integration
./test/integration/secure/it.sh setup      # binarios, PKI, secretos, documento
./test/integration/secure/it.sh scenarios  # escenarios 1-11, una sola vez
./test/integration/secure/it.sh teardown   # detiene worker, coordinador y NATS
```

`setup` crea una corrida nueva en `~/.cache/trasgo-it/run-<fecha>` (modo
`0700`) y apunta `~/.cache/trasgo-it/current` a ella. La corrida contiene:

- `pki/`: CA de prueba, certificados de gRPC, NATS y `desktop-01`;
- `secrets/`: token REST y contraseñas NATS (modo `0600`);
- `logs/`: logs del coordinador y del worker;
- `evidence.log` y `verdicts`.

Cada corrida acepta una sola ejecución de `scenarios`; para repetir, se vuelve
a ejecutar `setup`. Si un escenario falla, los siguientes quedan como
`BLOCKED` y los componentes siguen levantados para inspección hasta
`teardown`.

Al terminar, borrar el directorio de la corrida (contiene claves privadas de
prueba) después de copiar `evidence.log`.

## Escenarios

| # | Comprobación |
| --- | --- |
| 1 | NATS, coordinador y worker arrancan en modo seguro: el worker se registra por mTLS, REST sin token responde `401` y ningún componente registra un modo inseguro. |
| 2 | Se sube por REST un PNG sintético (`trasgo-it-<run>.png`, página A4 a 300 dpi llena de filas generadas, sin datos reales): queda `ready` con el SHA-256 local. |
| 3 | Job OCR `job1`: termina `completed`, y el consumer de JetStream queda sin ACK pendientes (`ack_floor` igual a `delivered`). |
| 4 | Se crean `job2` y `job3`; con `job2` en `running` se pide `paused` por REST. |
| 5 | `GET /workers/desktop-01` informa `applied_mode=paused` con la revisión pedida, `current=true` y `state=busy` mientras `job2` sigue `running`. |
| 6 | `job2` termina `completed` con ACK; `job3` sigue `pending` con `attempt=0` durante 3 intervalos de heartbeat; el worker informa `paused`. |
| 7 | Se reinicia el coordinador (SIGTERM y arranque): el worker se reconecta y queda `paused`. |
| 8 | El modo deseado sigue `paused` con la misma revisión, el modo aplicado coincide y `job3` sigue sin adquirirse durante 3 intervalos. |
| 9 | Se pide `enabled`: `job3` termina `completed`. |
| 10 | `job4` en ejecución; el worker se mata con SIGKILL; tras reiniciarlo, `job4` se recupera y termina `completed`. |
| 11 | Sin procesos Python del runtime (`ocr_runtime.runner` / `worker_runtime.runner`) ni directorios `trasgo-job-*` en el workspace. |

## Evidencia

`evidence.log` registra, con marca de tiempo UTC:

- **jobs:** identificador, estado REST, `worker_id` y timestamps
  (`created`, `started`, `finished`); estado y `attempt` leídos de SQLite; los
  valores de `num_delivered` que registró el worker; tamaño y prefijo del
  SHA-256 del resultado;
- **disponibilidad:** revisiones y modos pedidos y aplicados;
- **JetStream:** contadores del consumer (`delivered`, `ack_floor`,
  `num_ack_pending`, `num_redelivered`, `num_pending`).

No registra el texto OCR, el token, las contraseñas, las claves privadas, las
URLs prefirmadas ni la object key más allá de su forma
`documents/<id>/original`.

## Consideraciones

- **Latencia observable:** el modo aplicado se ve en REST en el heartbeat
  siguiente al ack que lo entrega, así que la observación puede tardar hasta
  dos intervalos de heartbeat (unos 20 s). El escenario 5 solo puede
  observarse si `job2` dura más que eso. Por eso el documento es una página
  densa: con una página corta, la inferencia tardó unos 6 s y el escenario 5
  falló. Si aun así el job termina antes, el escenario se reporta `FAIL` con
  ese motivo, sin cambiar tiempos para forzarlo.
- **Recuperación tras SIGKILL:** el job interrumpido se recupera por
  reentrega de JetStream (AckWait de 30 s) o por el reaper al vencer el lease
  (30 s).
- **Objetos en RustFS:** los objetos subidos quedan en
  `documents/<id>/original` con los identificadores registrados en la
  evidencia; el harness no los borra.
- **Contraseñas de NATS:** `nats-server` interpreta como valor de
  configuración el contenido de una variable sustituida (`$VAR`). Una
  contraseña hexadecimal sin comillas que empieza por un dígito produce un
  error de parseo al arrancar. Por eso el harness entrega las contraseñas
  entre comillas en el archivo de entorno del contenedor.

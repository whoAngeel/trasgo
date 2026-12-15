# Despliegue en Linux

Procedimiento de referencia para desplegar Trasgo. Este documento y los
archivos de `deploy/` no modifican ninguna máquina: cada paso lo ejecuta el
propietario. No contienen certificados ni secretos reales.

## Distribución

| Máquina | Componentes | Notas |
| --- | --- | --- |
| apps01 | Coordinador, SQLite, NATS (JetStream) | Funciona con el desktop apagado. Reutiliza el RustFS existente. |
| Desktop (Omarchy) | Worker `desktop-01` y runtimes Python | Usuario sin privilegios con acceso a la GPU. |
| VM de desarrollo | Compilación y pruebas | Genera binarios, certificados de prueba y validaciones. |

Tráfico de red:

| Origen | Destino | Puerto | Protocolo |
| --- | --- | --- | --- |
| Desktop | apps01 | `50051` | gRPC con mTLS |
| Desktop | apps01 | `4222` | NATS con TLS y usuario/contraseña |
| Desktop | RustFS | `443` | HTTPS (URLs prefirmadas) |
| apps01 | RustFS | `443` | HTTPS (S3) |
| Administración | apps01 | `3051` en loopback | REST con token (túnel SSH, ver decisiones pendientes) |

La API REST escucha solo en `127.0.0.1:3051` (fijo en el binario) y la
monitorización de NATS solo en `127.0.0.1:8222`.

## Artefactos

| Archivo | Uso |
| --- | --- |
| `deploy/build.sh` | Compilación reproducible de `trasgo-coordinator` y `trasgo-worker`. |
| `deploy/systemd/trasgo-nats.service` | Broker NATS en apps01. |
| `deploy/systemd/trasgo-coordinator.service` | Coordinador en apps01. |
| `deploy/systemd/trasgo-worker.service` | Worker en el desktop. |
| `deploy/env/coordinator.env.example` | Plantilla de `/etc/trasgo/coordinator.env`. |
| `deploy/env/worker.env.example` | Plantilla de `/etc/trasgo/worker.env`. |
| `deploy/nats/nats-server.conf` | Configuración segura de NATS (ver `docs/nats-security.md`). |
| `deploy/nats/nats-secrets.conf.example` | Plantilla de las contraseñas de NATS. |
| `deploy/pki/gen-certs.sh` | Generación de las CA y certificados. |
| `deploy/validate.sh` | Validación local de todo lo anterior. |

## Compilación

En la VM de desarrollo, con el árbol limpio:

```sh
deploy/build.sh            # salida en dist/<commit>/
```

Genera, para `linux/amd64` y sin cgo:

- `trasgo-coordinator` (desde `cmd/server`);
- `trasgo-worker` (desde `cmd/stream-client`);
- `BUILDINFO`, con el commit y las versiones de Go, `protoc`, `protoc-gen-go` y
  `protoc-gen-go-grpc`;
- `SHA256SUMS`.

La compilación es reproducible: el mismo commit, con la misma versión de Go y
de los plugins de `protoc`, produce binarios idénticos byte a byte. Se
comprobó compilando dos veces con la caché de Go vacía. El código de `gen/` se
regenera en cada compilación, así que un cambio de versión de los plugins
cambia el binario; `BUILDINFO` registra esas versiones. Un árbol con cambios
sin confirmar se rechaza (`TRASGO_BUILD_ALLOW_DIRTY=1` lo permite y marca el
commit como `-dirty`).

## Usuarios, directorios y permisos

### apps01

| Ruta | Propietario | Modo | Contenido |
| --- | --- | --- | --- |
| `/opt/trasgo/releases/<commit>/bin/` | `root:root` | `0755` | Binarios de una versión. |
| `/opt/trasgo/current` | `root:root` | enlace | Apunta a la versión activa. |
| `/etc/trasgo/coordinator.env` | `root:root` | `0600` | Entorno del coordinador (lo lee systemd). |
| `/etc/trasgo/grpc/ca.crt`, `coordinator.crt` | `root:root` | `0644` | Certificados públicos de gRPC. |
| `/etc/trasgo/grpc/coordinator.key` | `root:trasgo` | `0640` | Clave del servidor gRPC. |
| `/etc/trasgo/nats/nats-server.conf` | `root:nats` | `0640` | Configuración del broker. |
| `/etc/trasgo/nats/nats-secrets.conf` | `root:nats` | `0640` | Contraseñas de NATS (solo el broker). |
| `/etc/trasgo/nats/server.key` | `root:nats` | `0640` | Clave del servidor NATS. |
| `/etc/trasgo/nats/server.crt`, `ca.crt` | `root:root` | `0644` | Certificados públicos de NATS. |
| `/var/lib/trasgo/` | `trasgo` | `0700` | SQLite (`coordinator.db`, `-wal`, `-shm`). Lo crea systemd (`StateDirectory`). |
| `/var/lib/nats/jetstream/` | `nats` | `0700` | Almacenamiento de JetStream. Lo crea systemd (`StateDirectory`). |
| `/var/backups/trasgo/` | `root:root` | `0700` | Copias de seguridad. |

Usuarios de sistema, sin shell ni contraseña: `trasgo` (coordinador) y
`nats` (broker).

### Desktop

| Ruta | Propietario | Modo | Contenido |
| --- | --- | --- | --- |
| `/opt/trasgo/releases/<commit>/bin/` | `root:root` | `0755` | Binario del worker. |
| `/opt/trasgo/current` | `root:root` | enlace | Versión activa. |
| `/opt/trasgo/runtime/paddleocr/` | `root:root` | `0755` | Runtime OCR, su `.venv` y `models/`. |
| `/opt/trasgo/runtime/python/` | `root:root` | `0755` | Runtime matmul (opcional). |
| `/opt/trasgo/python/` | `root:root` | `0755` | Intérpretes de Python instalados por `uv`. |
| `/etc/trasgo/worker.env` | `root:root` | `0600` | Entorno del worker (lo lee systemd). |
| `/etc/trasgo/grpc/ca.crt`, `desktop-01.crt` | `root:root` | `0644` | Certificados públicos de gRPC. |
| `/etc/trasgo/grpc/desktop-01.key` | `root:trasgo-worker` | `0640` | Clave del cliente gRPC. |
| `/etc/trasgo/nats/ca.crt` | `root:root` | `0644` | CA de NATS. |
| `/var/lib/trasgo-worker/` | `trasgo-worker` | `0700` | `HOME` del servicio y `ocr-work/` (workspace privado). |

Usuario de sistema `trasgo-worker`, sin shell, sin contraseña y sin `sudo`.
Los runtimes son de solo lectura para él; solo escribe en
`/var/lib/trasgo-worker`. El workspace no puede contener enlaces simbólicos en
su ruta (ver `docs/workspace.md`).

## Certificados

En una máquina de administración (por ejemplo la VM de desarrollo), fuera de
apps01 y del desktop:

```sh
deploy/pki/gen-certs.sh ~/trasgo-pki <nombre-dns-de-apps01> [<ip-de-apps01> ...]
```

El script crea dos CA independientes (gRPC y NATS), rechaza un directorio
existente para no sobrescribir claves y verifica la cadena con `openssl`.
Validez por defecto: 10 años las CA y 825 días los certificados finales
(`TRASGO_CA_DAYS`, `TRASGO_LEAF_DAYS`).

Distribución:

| Archivo | Destino | Nunca a |
| --- | --- | --- |
| `grpc/ca.key`, `nats/ca.key` | Quedan fuera de línea en la máquina de administración. | Ningún servidor. |
| `grpc/ca.crt` | apps01 y desktop: `/etc/trasgo/grpc/ca.crt`. | — |
| `grpc/coordinator.crt`, `.key` | apps01: `/etc/trasgo/grpc/`. | Desktop. |
| `grpc/desktop-01.crt`, `.key` | Desktop: `/etc/trasgo/grpc/`. | apps01. |
| `nats/ca.crt` | apps01 y desktop: `/etc/trasgo/nats/ca.crt`. | — |
| `nats/server.crt`, `.key` | apps01: `/etc/trasgo/nats/`. | Desktop. |

Copiar con `scp` y ajustar propietario y modo según las tablas anteriores.
Las direcciones que use el worker (`WORKER_COORDINATOR_ADDR`,
`WORKER_NATS_URL`) y la del coordinador (`COORDINATOR_NATS_URL`) deben
coincidir con un nombre o IP del SAN. El certificado de NATS incluye además
`localhost` y `127.0.0.1`, útiles solo si el broker escucha en loopback.

Renovación: generar un certificado final nuevo con la CA guardada, sustituir
el archivo y reiniciar el servicio que lo usa. Detalle de mTLS en
`docs/grpc-mtls.md`.

## Secretos

| Secreto | Generación | Dónde vive |
| --- | --- | --- |
| Token REST | `openssl rand -hex 32` | `COORDINATOR_API_TOKEN` en `coordinator.env`. |
| Contraseña NATS `coordinator` | `openssl rand -hex 32` | `nats-secrets.conf` y `COORDINATOR_NATS_PASSWORD` en `coordinator.env`. |
| Contraseña NATS `worker` | `openssl rand -hex 32` | `nats-secrets.conf` y `WORKER_NATS_PASSWORD` en `worker.env`. |
| Credenciales S3 | RustFS | `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY` en `coordinator.env`. El worker no las recibe. |

En `nats-secrets.conf` las contraseñas van entre comillas dobles (ver
`docs/nats-security.md`). En los archivos de entorno de systemd van sin
comillas.

## NATS en apps01

1. Instalar `nats-server` en `/usr/local/bin` (versión 2.11 o posterior; la
   configuración se validó con 2.11.17 y 2.15.3).
2. Copiar `deploy/nats/nats-server.conf` a `/etc/trasgo/nats/` y ajustar:
   - `listen`: la dirección de apps01 que alcanza el desktop, con el puerto
     `4222` (no `0.0.0.0` si hay una interfaz concreta). El coordinador se
     conecta a esa misma dirección (`COORDINATOR_NATS_URL`), no a
     `localhost`;
   - `cert_file`, `key_file`: `/etc/trasgo/nats/server.crt` y `server.key`
     (rutas por defecto);
   - `store_dir`: `/var/lib/nats/jetstream` (ruta por defecto).
3. Crear `/etc/trasgo/nats/nats-secrets.conf` a partir de la plantilla.
4. Validar y arrancar:

   ```sh
   sudo -u nats nats-server -t -c /etc/trasgo/nats/nats-server.conf
   sudo install -m 0644 deploy/systemd/trasgo-nats.service /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl enable --now trasgo-nats
   ```

Los permisos de `coordinator` y `worker` no cambian respecto a la
configuración de referencia. No hay usuario administrador.

## Coordinador en apps01

1. Instalar los binarios de una versión:

   ```sh
   sudo install -d -m 0755 /opt/trasgo/releases/<commit>/bin
   sudo install -m 0755 trasgo-coordinator /opt/trasgo/releases/<commit>/bin/
   sudo ln -sfn /opt/trasgo/releases/<commit> /opt/trasgo/current
   ```

   Antes, comprobar `sha256sum -c SHA256SUMS` en el directorio de `dist/`.
2. Crear `/etc/trasgo/coordinator.env` desde la plantilla. La dirección de
   `COORDINATOR_GRPC_ADDR` debe ser la que alcanza el desktop.
3. Instalar y arrancar la unidad:

   ```sh
   sudo install -m 0644 deploy/systemd/trasgo-coordinator.service /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl enable --now trasgo-coordinator
   ```

Al arrancar, el coordinador aplica las migraciones de SQLite pendientes y
crea o actualiza la topología de JetStream sin borrarla. No depende de ningún
worker. Si NATS no está disponible, termina con error y systemd lo reinicia.

## Worker en el desktop

### Runtimes Python

Los runtimes se instalan desde los lockfiles del commit desplegado, con `uv`
y como `root`, de modo que el servicio solo puede leerlos:

```sh
sudo install -d -m 0755 /opt/trasgo/runtime /opt/trasgo/python
git archive <commit> runtime/paddleocr runtime/python | sudo tar -x -C /opt/trasgo/
cd /opt/trasgo/runtime/paddleocr
sudo env UV_PYTHON_INSTALL_DIR=/opt/trasgo/python uv sync --locked --no-dev
sudo env UV_PYTHON_INSTALL_DIR=/opt/trasgo/python uv run --no-sync hf download \
  PaddlePaddle/PaddleOCR-VL-1.8 --revision 104b2c073daf3dd0fa96d2f1eca46c5002f0e6f5 \
  --local-dir models/PaddleOCR-VL-1.8
sudo env UV_PYTHON_INSTALL_DIR=/opt/trasgo/python uv run --no-sync hf download \
  PaddlePaddle/PP-DocLayoutV4 --revision d77d29861881a39d6ca2585a586c34d8e0caffb1 \
  --local-dir models/PP-DocLayoutV4
```

- `--locked` falla si `uv.lock` no coincide con `pyproject.toml`; `--no-dev`
  omite `pytest`.
- `UV_PYTHON_INSTALL_DIR` deja el intérprete en una ruta legible por
  `trasgo-worker`: el `.venv` enlaza con él y no puede quedar en `/root`.
- Las revisiones de los modelos son las fijadas en
  `runtime/paddleocr/README.md`; el runtime comprueba esas revisiones y nunca
  descarga.
- El runtime matmul (`runtime/python`) se instala igual con
  `uv sync --locked --no-dev`, solo si se habilita `WORKER_PYTHON`.

Al arrancar, el worker ejecuta una prueba OCR (`invoice_mx`, hasta 3 min) con
el documento del catálogo del runtime; si falla, no se registra ni consume.

### Servicio

1. Crear el usuario `trasgo-worker` (sistema, sin shell). Si el driver
   restringe `/dev/nvidia*`, la unidad ya añade el grupo `video`.
2. Instalar `trasgo-worker` en `/opt/trasgo/releases/<commit>/bin/` y el
   enlace `/opt/trasgo/current`, como en apps01.
3. Crear `/etc/trasgo/worker.env` desde la plantilla.
4. Instalar y arrancar la unidad:

   ```sh
   sudo install -m 0644 deploy/systemd/trasgo-worker.service /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl enable --now trasgo-worker
   ```

La unidad aplica endurecimiento compatible con CUDA (sin `PrivateDevices` ni
`MemoryDenyWriteExecute`). Esta combinación no se probó todavía con la GPU:
la primera puesta en marcha debe confirmar la prueba OCR de arranque.

## Operación

| Acción | Comando |
| --- | --- |
| Estado | `systemctl status trasgo-coordinator` (o `trasgo-nats`, `trasgo-worker`) |
| Logs | `journalctl -u trasgo-coordinator -f` |
| Logs desde un momento | `journalctl -u trasgo-worker --since "1 hour ago"` |
| Parada | `sudo systemctl stop trasgo-worker` |
| Arranque | `sudo systemctl start trasgo-worker` |
| Reinicio | `sudo systemctl restart trasgo-coordinator` |

Orden de arranque en apps01: `trasgo-nats` y después `trasgo-coordinator`
(la unidad del coordinador ya lo declara). El worker puede arrancar antes o
después: reintenta la conexión con espera exponencial (hasta 30 s).

### Control remoto de disponibilidad

Se conserva sin cambios. Desde apps01, o por un túnel SSH al puerto 3051:

```sh
curl -H "Authorization: Bearer $TOKEN" -X PUT \
  -H 'Content-Type: application/json' -d '{"desired_mode":"paused"}' \
  http://127.0.0.1:3051/api/v1/workers/desktop-01/availability
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:3051/api/v1/workers/desktop-01
```

El modo deseado persiste en SQLite y el worker lo aplica en el siguiente
heartbeat (ver `docs/worker-control.md`).

### Parada planificada del worker

Detener el servicio interrumpe el job en curso: no se confirma y se recupera
por reentrega o por el reaper al vencer el lease. Para no perder trabajo:

1. Pedir `paused` por REST.
2. Esperar a que `GET /api/v1/workers/desktop-01` informe `state` `paused`
   (el job en curso termina antes).
3. `sudo systemctl stop trasgo-worker`.
4. Tras el mantenimiento, arrancar el servicio y pedir `enabled`.

## Actualización

1. Compilar el nuevo commit en la VM (`deploy/build.sh`) y copiar `dist/`.
2. En apps01, hacer una copia de seguridad (sección siguiente): las
   migraciones de SQLite se aplican al arrancar y no tienen vuelta atrás
   automática.
3. Instalar la nueva versión en `/opt/trasgo/releases/<commit>/` y cambiar
   `/opt/trasgo/current`.
4. `sudo systemctl restart trasgo-coordinator` y comprobar los logs.
5. En el desktop, pausar el worker, instalar la versión, reiniciar
   `trasgo-worker` y reanudar.
6. Si cambian los lockfiles o los modelos del runtime, reinstalar el runtime
   como en la instalación inicial, con el worker detenido.

Vuelta atrás: apuntar `/opt/trasgo/current` a la versión anterior y
reiniciar. Si la versión nueva aplicó migraciones, restaurar también la copia
de SQLite tomada en el paso 2.

## Copia de seguridad y restauración

### Qué se copia

| Dato | Ubicación | Método |
| --- | --- | --- |
| SQLite | `/var/lib/trasgo/coordinator.db` (+ `-wal`, `-shm`) | Copia con el coordinador detenido. |
| JetStream | `/var/lib/nats/jetstream/` | Copia con el broker detenido. |
| Documentos | RustFS, `documents/<id>/original` | Mecanismo propio de RustFS (ver decisiones pendientes). Nunca se borran objetos. |
| Configuración | `/etc/trasgo/` | Copia cifrada; contiene secretos. |

### Copia consistente

SQLite y JetStream se copian juntos para que la cola y la base correspondan
al mismo instante. El worker puede seguir encendido: se reconecta solo.

```sh
ts=$(date -u +%Y%m%dT%H%M%SZ)
dst=/var/backups/trasgo/$ts
sudo install -d -m 0700 "$dst"
sudo systemctl stop trasgo-coordinator
sudo systemctl stop trasgo-nats
sudo cp -a /var/lib/trasgo/. "$dst/sqlite/"
sudo cp -a /var/lib/nats/jetstream/. "$dst/jetstream/"
sudo systemctl start trasgo-nats
sudo systemctl start trasgo-coordinator
sudo python3 -c "import sqlite3,sys; print(sqlite3.connect(sys.argv[1]).execute('PRAGMA integrity_check').fetchone()[0])" "$dst/sqlite/coordinator.db"
```

La comprobación debe imprimir `ok`. La base usa WAL: si existen
`coordinator.db-wal` y `-shm`, se copian juntos (`cp -a` copia todo el
directorio).

Los documentos se suben una vez y no se modifican. Una copia de RustFS tomada
después de la copia de SQLite contiene todos los objetos que esa base
referencia.

### Restauración

Con el worker pausado o detenido:

```sh
sudo systemctl stop trasgo-coordinator trasgo-nats
sudo rsync -a --delete "$dst/sqlite/" /var/lib/trasgo/
sudo rsync -a --delete "$dst/jetstream/" /var/lib/nats/jetstream/
sudo chown -R trasgo:trasgo /var/lib/trasgo
sudo chown -R nats:nats /var/lib/nats/jetstream
sudo systemctl start trasgo-nats trasgo-coordinator
```

Después de restaurar:

- Los jobs que estaban en curso se recuperan por el reaper y las entregas
  pendientes por JetStream; el outbox vuelve a publicar lo que no llegó a
  publicarse.
- Los documentos que quedaron en `uploading` los resuelve la reconciliación
  de documentos.
- La base restaurada puede tener una revisión de modo deseado menor que la
  aplicada por el worker, que la ignora. Reiniciar `trasgo-worker` (empieza
  sin revisión aplicada) o escribir un modo nuevo con `PUT`.

## Validación local

```sh
deploy/validate.sh                                       # comprobaciones estáticas
NATS_SERVER_BIN=/ruta/nats-server deploy/validate.sh --smoke
```

Comprueba:

- la sintaxis de los scripts;
- que cada variable de las plantillas la lean los binarios;
- las unidades con `systemd-analyze verify`;
- los certificados de `gen-certs.sh`;
- `nats-server.conf` con contraseñas con forma de número, en `nats-server`
  y en la imagen `nats:2.11-alpine` si está disponible.

`--smoke` arranca en loopback NATS, el coordinador y el worker (sin runtimes
Python) con la configuración renderizada desde las plantillas y los
certificados generados, y comprueba que el worker se registra por mTLS y
consume por NATS con TLS.

## Decisiones pendientes del propietario

1. **Red de apps01:** nombre DNS e IP para los SAN; interfaz de escucha de
   gRPC (`50051`) y NATS (`4222`); reglas de firewall que limiten ambos
   puertos al desktop.
2. **Acceso a REST:** túnel SSH al puerto `3051` o un proxy inverso con TLS
   en apps01 (la API solo escucha en loopback).
3. **Instalación de NATS:** binario oficial en `/usr/local/bin` (unidad
   provista) o contenedor; versión a fijar (validado con 2.11.17 y 2.15.3).
4. **Custodia de las CA:** dónde quedan `grpc/ca.key` y `nats/ca.key` fuera
   de línea, y la política de renovación de certificados.
5. **Copias de RustFS:** mecanismo, destino y retención de los documentos;
   destino externo y retención de `/var/backups/trasgo`.
6. **Runtime matmul:** habilitarlo o no en el desktop (`WORKER_PYTHON`).
7. **Python de los runtimes:** intérprete descargado por `uv`
   (`/opt/trasgo/python`) o el del sistema.
8. **Herramientas en apps01:** si se instala `sqlite3` para copias en
   caliente (`.backup`) en lugar de detener el coordinador.

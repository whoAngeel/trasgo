# Despliegue en Linux

Procedimiento de referencia para desplegar Trasgo. Este documento y los
archivos de `deploy/` no modifican ninguna máquina: cada paso lo ejecuta el
propietario. No contienen certificados ni secretos reales.

## Distribución

| Máquina | Componentes | Notas |
| --- | --- | --- |
| apps01 | Coordinador, SQLite, NATS (JetStream), dashboard operativo | Stack de Docker Compose en `~/stacks/trasgo` y servicio systemd independiente `trasgo-dashboard` en loopback (ver `docs/monitoring-dashboard-deployment.md`). Funciona con el desktop apagado. Reutiliza el RustFS existente y el Caddy existente. |
| Desktop (Omarchy) | Worker `desktop-01` y runtimes Python | Servicio systemd con un usuario sin privilegios y acceso a la GPU. |
| VM de desarrollo | Compilación y pruebas | Genera binarios, la imagen del coordinador, certificados de prueba y validaciones. |

## Red

| Origen | Destino | Puerto | Protocolo | Red |
| --- | --- | --- | --- | --- |
| Desktop | apps01 | `50051` | gRPC con mTLS | Solo Tailscale |
| Desktop | apps01 | `4222` | NATS con TLS y usuario/contraseña | Solo Tailscale |
| Clientes de la API | Caddy en apps01 | `443` | HTTPS (`trasgo.home.whoangel.work`) y token Bearer | LAN y tailnet |
| Caddy | Coordinador | `3051` | HTTP dentro de la red Docker `proxy` | Solo Docker |
| Operador | apps01 (dashboard) | `8080` | HTTP a través de un túnel SSH con reenvío local | Loopback del operador hacia loopback de apps01 |
| Desktop | RustFS | `443` | HTTPS (URLs prefirmadas) | LAN |
| apps01 | RustFS | `443` | HTTPS (S3) | LAN |

Reglas:

- gRPC y NATS se publican solo en la IP de Tailscale de apps01
  (`TRASGO_TAILSCALE_IP`, la que da `tailscale ip -4`), nunca en `0.0.0.0`
  ni en la IP de la LAN. `pve` es subnet router de `192.168.1.0/24`: un puerto
  publicado en la LAN también sería alcanzable desde todo el tailnet a través
  de esa ruta.
- El worker se conecta por el nombre MagicDNS de apps01
  (`apps01.<tailnet>.ts.net`). Los certificados de gRPC y NATS llevan ese
  nombre y la IP de Tailscale en el SAN.
- La API REST no se publica en el host. El coordinador escucha en
  `0.0.0.0:3051` dentro de su contenedor (`COORDINATOR_HTTP_ADDR`) y se une a
  la red `proxy` con el alias `trasgo-coordinator`. Caddy termina TLS con el
  certificado comodín `*.home.whoangel.work` y reenvía a ese alias. Cualquier
  cliente de la LAN o del tailnet que resuelva `*.home.whoangel.work` y tenga
  el token puede crear jobs.
- La monitorización de NATS (`8222`) queda en loopback dentro de su
  contenedor y solo la usa el healthcheck.
- El dashboard operativo escucha solo en `127.0.0.1:8080` de apps01 y se abre
  mediante un túnel SSH (`ssh -N -L 127.0.0.1:8080:127.0.0.1:8080 ...`). No se
  publica en Caddy, en la LAN ni en Tailscale.
- Recomendado: una ACL de Tailscale que limite `apps01:50051,4222` al
  desktop. El tailnet incluye dispositivos de otras cuentas; mTLS y la
  contraseña de NATS ya protegen esos puertos, la ACL añade una barrera.

## Artefactos

| Archivo | Uso |
| --- | --- |
| `deploy/build.sh` | Compilación reproducible de `trasgo-coordinator` y `trasgo-worker`. |
| `deploy/docker/coordinator.Dockerfile` | Imagen del coordinador (distroless static, digest fijado). |
| `deploy/docker/build-image.sh` | Construye la imagen desde `dist/<commit>` y la guarda en un `.tar.gz`. |
| `.github/workflows/ci.yml`, `release.yml` | CI y publicación de versiones (ver `docs/releases.md`). |
| `deploy/compose/compose.yaml` | Stack de apps01: NATS y coordinador. |
| `deploy/compose/compose.env.example` | Plantilla de `~/stacks/trasgo/.env` (versión, IP de Tailscale, UID/GID). |
| `deploy/compose/Caddyfile.snippet` | Ruta de Caddy para la API REST. |
| `deploy/compose/docker-wait-tailscale.conf` | Drop-in de `docker.service`: espera la IP de Tailscale al arrancar. |
| `deploy/env/coordinator.env.example` | Plantilla de `~/stacks/trasgo/coordinator.env` (secretos y S3). |
| `deploy/env/worker.env.example` | Plantilla de `/etc/trasgo/worker.env`. |
| `deploy/env/dashboard.env.example` | Plantilla de `/etc/trasgo/dashboard.env` (dashboard de solo lectura). |
| `deploy/systemd/trasgo-worker.service` | Worker en el desktop. |
| `deploy/systemd/trasgo-dashboard.service` | Dashboard operativo en apps01, solo en loopback. |
| `deploy/dashboard/build.sh` | Compila el frontend Svelte y el binario `trasgo-dashboard`. |
| `docs/monitoring-dashboard-deployment.md` | Despliegue, credenciales, build del frontend y túnel SSH del dashboard. |
| `deploy/nats/nats-server.conf` | Configuración de NATS para el contenedor (ver `docs/nats-security.md`). |
| `deploy/nats/nats-secrets.conf.example` | Plantilla de las contraseñas de NATS. |
| `deploy/pki/gen-certs.sh` | Generación de las CA y certificados. |
| `deploy/validate.sh` | Validación local de todo lo anterior. |

Imágenes fijadas por digest: `nats:2.15.3-alpine` (la versión con la que
pasan las pruebas de NATS) y `gcr.io/distroless/static-debian12:nonroot`.

## Compilación

Las versiones publicadas las compila GitHub Actions al crear un tag
`vX.Y.Z` (ver `docs/releases.md`): binarios en el GitHub Release e imagen en
GHCR. Esta sección describe la misma compilación, que también puede hacerse a
mano en la VM de desarrollo, con el árbol limpio:

```sh
deploy/build.sh            # salida en dist/<commit>/
```

Genera, para `linux/amd64` y sin cgo:

- `trasgo-coordinator` (desde `cmd/server`);
- `trasgo-worker` (desde `cmd/stream-client`);
- `BUILDINFO`, con la versión (`vX.Y.Z` si el commit tiene ese tag; si no,
  la pseudo-versión de Go), el commit y las versiones de Go, `protoc`,
  `protoc-gen-go` y `protoc-gen-go-grpc`;
- `SHA256SUMS`.

La compilación es reproducible: el mismo commit, con la misma versión de Go y
de los plugins de `protoc`, produce binarios idénticos byte a byte. Se
comprobó compilando dos veces con la caché de Go vacía. El código de `gen/` se
regenera en cada compilación, así que un cambio de versión de los plugins
cambia el binario; `BUILDINFO` registra esas versiones. Un árbol con cambios
sin confirmar se rechaza (`TRASGO_BUILD_ALLOW_DIRTY=1` lo permite y marca el
commit como `-dirty`).

Imagen del coordinador, a partir de esa salida:

```sh
deploy/docker/build-image.sh dist/<commit>
```

Comprueba `SHA256SUMS`, construye
`ghcr.io/whoangeel/trasgo-coordinator:<versión>` con el binario exacto de
`dist/<commit>` y deja `trasgo-coordinator-image.tar.gz` (con su suma añadida
a `SHA256SUMS`).

Los dos binarios informan su versión con `--version` y la registran en el
log al arrancar.

## Usuarios, directorios y permisos

### apps01

Todo vive en `~/stacks/trasgo`, propiedad del usuario de apps01 (`angelz`),
como el resto de stacks. Los contenedores corren con su UID/GID
(`TRASGO_UID`, `TRASGO_GID`), sistema de archivos de solo lectura, sin
capacidades y con `no-new-privileges`.

| Ruta | Modo | Contenido |
| --- | --- | --- |
| `compose.yaml` | `0644` | Copia de `deploy/compose/compose.yaml`. |
| `.env` | `0644` | Variables de Compose (sin secretos). |
| `coordinator.env` | `0600` | Token REST, contraseña NATS del coordinador, credenciales S3. |
| `grpc/ca.crt`, `coordinator.crt` | `0644` | Certificados públicos de gRPC. |
| `grpc/coordinator.key` | `0600` | Clave del servidor gRPC. |
| `nats/nats-server.conf` | `0644` | Configuración del broker. |
| `nats/nats-secrets.conf` | `0600` | Contraseñas de NATS (solo el broker). |
| `nats/server.key` | `0600` | Clave del servidor NATS. |
| `nats/server.crt`, `ca.crt` | `0644` | Certificados públicos de NATS. |
| `data/coordinator/` | `0700` | SQLite (`coordinator.db`, `-wal`, `-shm`). |
| `data/nats/` | `0700` | Almacenamiento de JetStream (`jetstream/`). |

El contenedor de NATS monta `nats/` completo; el del coordinador solo
`grpc/` y `nats/ca.crt`.

### Desktop

| Ruta | Propietario | Modo | Contenido |
| --- | --- | --- | --- |
| `/opt/trasgo/releases/<versión>/bin/` | `root:root` | `0755` | Binario del worker. |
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
deploy/pki/gen-certs.sh ~/trasgo-pki apps01.<tailnet>.ts.net <ip-tailscale-de-apps01>
```

El script crea dos CA independientes (gRPC y NATS), rechaza un directorio
existente para no sobrescribir claves y verifica la cadena con `openssl`.
Validez por defecto: 10 años las CA y 825 días los certificados finales
(`TRASGO_CA_DAYS`, `TRASGO_LEAF_DAYS`).

Distribución:

| Archivo | Destino | Nunca a |
| --- | --- | --- |
| `grpc/ca.key`, `nats/ca.key` | Quedan fuera de línea en la máquina de administración. | Ningún servidor. |
| `grpc/ca.crt` | apps01: `~/stacks/trasgo/grpc/`; desktop: `/etc/trasgo/grpc/`. | — |
| `grpc/coordinator.crt`, `.key` | apps01: `~/stacks/trasgo/grpc/`. | Desktop. |
| `grpc/desktop-01.crt`, `.key` | Desktop: `/etc/trasgo/grpc/`. | apps01. |
| `nats/ca.crt` | apps01: `~/stacks/trasgo/nats/`; desktop: `/etc/trasgo/nats/`. | — |
| `nats/server.crt`, `.key` | apps01: `~/stacks/trasgo/nats/`. | Desktop. |

Copiar con `scp` y ajustar el modo según las tablas anteriores. Las
direcciones del worker (`WORKER_COORDINATOR_ADDR`, `WORKER_NATS_URL`) deben
coincidir con un nombre o IP del SAN. El certificado de NATS incluye además
`nats` (nombre del servicio, que usa el coordinador dentro del stack),
`localhost` y `127.0.0.1`.

Renovación: generar un certificado final nuevo con la CA guardada, sustituir
el archivo y reiniciar el contenedor o servicio que lo usa. Detalle de mTLS en
`docs/grpc-mtls.md`.

## Secretos

| Secreto | Generación | Dónde vive |
| --- | --- | --- |
| Token REST | `openssl rand -hex 32` | `COORDINATOR_API_TOKEN` en `coordinator.env`. |
| Token REST de solo lectura | `openssl rand -hex 32` | `COORDINATOR_API_READ_TOKEN` en `coordinator.env` y `DASHBOARD_COORDINATOR_TOKEN` en `/etc/trasgo/dashboard.env`; distinto del token REST. |
| Contraseña NATS `coordinator` | `openssl rand -hex 32` | `nats-secrets.conf` y `COORDINATOR_NATS_PASSWORD` en `coordinator.env`. |
| Contraseña NATS `worker` | `openssl rand -hex 32` | `nats-secrets.conf` y `WORKER_NATS_PASSWORD` en `worker.env`. |
| Credenciales S3 | RustFS | `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY` en `coordinator.env`. El worker no las recibe. |

En `nats-secrets.conf` las contraseñas van entre comillas dobles (ver
`docs/nats-security.md`). En `coordinator.env` y `worker.env` van sin
comillas.

## Stack en apps01

### Preparación (una vez)

1. Drop-in de Docker para que espere la IP de Tailscale al arrancar. Sin él,
   un arranque en el que Docker se adelante a `tailscaled` deja los
   contenedores sin poder publicar sus puertos:

   ```sh
   sudo install -d /etc/systemd/system/docker.service.d
   sudo install -m 0644 deploy/compose/docker-wait-tailscale.conf \
     /etc/systemd/system/docker.service.d/10-wait-tailscale.conf
   sudo systemctl daemon-reload
   ```

   Espera como mucho 60 s; después Docker arranca igual y el resto de stacks
   no se ve afectado.
2. Tailscale: apps01 y el desktop en el tailnet, con MagicDNS y el
   vencimiento de claves desactivado en ambos nodos (si una clave vence, el
   worker pierde el coordinador).
3. Ruta de Caddy: añadir `deploy/compose/Caddyfile.snippet` al Caddyfile
   antes del `handle { abort }` final, y validar y recargar como indica
   `services/caddy.md` del repo homelab. Editar el archivo en sitio (es un
   bind mount de un solo archivo).
4. Registro DNS: `trasgo.home.whoangel.work` ya resuelve por el comodín
   `*.home` de AdGuard y Cloudflare (solo DNS). No se crean registros para
   gRPC ni NATS ni se usa el proxy de Cloudflare.

### Instalación

1. Crear el directorio y copiar los archivos:

   ```sh
   install -d -m 0755 ~/stacks/trasgo ~/stacks/trasgo/grpc ~/stacks/trasgo/nats
   install -d -m 0700 ~/stacks/trasgo/data/coordinator ~/stacks/trasgo/data/nats
   ```

   - `compose.yaml` desde `deploy/compose/`;
   - `.env` desde `compose.env.example`: `TRASGO_VERSION` (`vX.Y.Z`),
     `TRASGO_TAILSCALE_IP` (`tailscale ip -4`), `TRASGO_UID`/`TRASGO_GID`
     (`id -u`, `id -g`);
   - `coordinator.env` desde `deploy/env/coordinator.env.example`, modo `0600`;
   - `nats/nats-server.conf` desde `deploy/nats/` (sin cambios) y
     `nats/nats-secrets.conf` desde su plantilla, modo `0600`;
   - los certificados según la tabla de distribución.
2. Descargar la imagen de GHCR:

   ```sh
   cd ~/stacks/trasgo
   docker compose pull coordinator
   ```

   Sin acceso a GHCR, la alternativa es el `trasgo-coordinator-image.tar.gz`
   del GitHub Release: `sha256sum -c --ignore-missing SHA256SUMS` y
   `gunzip -c trasgo-coordinator-image.tar.gz | docker load`.

3. Validar y arrancar:

   ```sh
   cd ~/stacks/trasgo
   docker compose config -q
   docker compose run --rm --no-deps nats -t -c /etc/trasgo/nats/nats-server.conf
   docker compose up -d
   docker compose ps
   ```

4. Comprobar desde un cliente de la LAN o del tailnet:

   ```sh
   curl https://trasgo.home.whoangel.work/health
   curl -H "Authorization: Bearer $TOKEN" https://trasgo.home.whoangel.work/api/v1/workers
   ```

El coordinador arranca cuando el healthcheck de NATS pasa. Al arrancar
aplica las migraciones de SQLite pendientes y crea o actualiza la topología de
JetStream sin borrarla. No depende de ningún worker. Si NATS cae, el
coordinador termina con error y Docker lo reinicia (`restart:
unless-stopped`).

Los permisos de los usuarios `coordinator` y `worker` de NATS no cambian
respecto a la configuración de referencia. No hay usuario administrador.

## Dashboard operativo

El dashboard es un servicio independiente en apps01 con usuario de sistema
`trasgo-dashboard`, binario y frontend en `/opt/trasgo/dashboard/current` y
entorno en `/etc/trasgo/dashboard.env` (`0600`). Usa el token de solo lectura
del coordinador y escucha únicamente en `127.0.0.1:8080`; el operador accede
mediante un túnel SSH. La construcción del frontend, la instalación de la
unidad `deploy/systemd/trasgo-dashboard.service`, la rotación de la credencial
y el túnel están en `docs/monitoring-dashboard-deployment.md`.

## Worker en el desktop

### Runtimes Python

Los runtimes se instalan desde los lockfiles de la versión desplegada, con
`uv` y como `root`, de modo que el servicio solo puede leerlos:

```sh
sudo install -d -m 0755 /opt/trasgo/runtime /opt/trasgo/python
git archive vX.Y.Z runtime/paddleocr runtime/python | sudo tar -x -C /opt/trasgo/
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
- Espacio en disco: el `.venv` ocupa unos 6 GB y los modelos unos 2-3 GB;
  durante `uv sync` la caché de `uv` de `root` ocupa otros 4-7 GB, que se
  liberan después con `sudo uv cache clean`.
- En btrfs, `No space left on device` con espacio libre según `df` indica
  que no queda espacio sin asignar (`btrfs filesystem usage -T /`, campo
  `Device unallocated`); `btrfs balance start -dusage=10 /` lo recupera.
- El runtime matmul (`runtime/python`) se instala igual con
  `uv sync --locked --no-dev`, solo si se habilita `WORKER_PYTHON`.

Al arrancar, el worker ejecuta una prueba OCR (`invoice_mx`, hasta 3 min) con
el documento del catálogo del runtime; si falla, no se registra ni consume.

### Servicio

1. Crear el usuario `trasgo-worker` (sistema, sin shell). Si el driver
   restringe `/dev/nvidia*`, la unidad ya añade el grupo `video`.
2. Instalar el binario de una versión desde su GitHub Release:

   ```sh
   V=vX.Y.Z
   gh release download $V -R whoAngeel/trasgo -p trasgo-worker -p SHA256SUMS -D /tmp/trasgo-$V
   (cd /tmp/trasgo-$V && sha256sum -c --ignore-missing SHA256SUMS)
   sudo install -d -m 0755 /opt/trasgo/releases/$V/bin
   sudo install -m 0755 /tmp/trasgo-$V/trasgo-worker /opt/trasgo/releases/$V/bin/
   sudo ln -sfn /opt/trasgo/releases/$V /opt/trasgo/current
   /opt/trasgo/current/bin/trasgo-worker --version
   ```
3. Crear `/etc/trasgo/worker.env` desde la plantilla, con el nombre MagicDNS
   de apps01 en `WORKER_COORDINATOR_ADDR` y `WORKER_NATS_URL`. El desktop
   debe estar conectado al tailnet.
4. Instalar y arrancar la unidad:

   ```sh
   sudo install -m 0644 deploy/systemd/trasgo-worker.service /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl enable --now trasgo-worker
   ```

La unidad aplica endurecimiento compatible con CUDA (sin `PrivateDevices` ni
`MemoryDenyWriteExecute`). Verificado en el despliegue del 2026-12-16: la
prueba OCR de arranque pasa en la RTX 4070 bajo esta unidad.

## Operación

| Acción | apps01 (en `~/stacks/trasgo`) | Desktop |
| --- | --- | --- |
| Estado | `docker compose ps` | `systemctl status trasgo-worker` |
| Logs | `docker compose logs -f coordinator` (o `nats`) | `journalctl -u trasgo-worker -f` |
| Logs desde un momento | `docker compose logs --since 1h coordinator` | `journalctl -u trasgo-worker --since "1 hour ago"` |
| Parada | `docker compose stop` | `sudo systemctl stop trasgo-worker` |
| Arranque | `docker compose up -d` | `sudo systemctl start trasgo-worker` |
| Reinicio | `docker compose restart coordinator` | `sudo systemctl restart trasgo-worker` |

Los logs de acceso de Gin muestran la IP de Caddy, no la del cliente: el
coordinador no confía en `X-Forwarded-For` (ver `docs/rest-auth.md`).

El worker puede arrancar antes o después que el stack: reintenta la conexión
con espera exponencial (hasta 30 s).

### Control remoto de disponibilidad

Se conserva sin cambios, ahora por la ruta de Caddy:

```sh
API=https://trasgo.home.whoangel.work
curl -H "Authorization: Bearer $TOKEN" -X PUT \
  -H 'Content-Type: application/json' -d '{"desired_mode":"paused"}' \
  $API/api/v1/workers/desktop-01/availability
curl -H "Authorization: Bearer $TOKEN" $API/api/v1/workers/desktop-01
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

1. Publicar la versión (`docs/releases.md`) y leer sus notas.
2. En apps01, copiar `data/coordinator/` con el stack detenido: las
   migraciones de SQLite se aplican al arrancar y no tienen vuelta atrás
   automática.
3. Ejecutar `deploy/update-coordinator.sh vX.Y.Z` (hace el cambio de
   `TRASGO_VERSION`, el `pull` y el `up -d`, y comprueba versión y `/health`;
   con `--backup-data` cubre el paso 2).
4. En el desktop, esperar a que el worker esté libre (o pausarlo) y ejecutar
   `deploy/update-worker.sh vX.Y.Z`. Detalle en `docs/releases.md`.
5. Si cambian los lockfiles o los modelos del runtime, reinstalar el runtime
   como en la instalación inicial, con el worker detenido.

Coordinador y worker se actualizan a la misma versión.

Vuelta atrás: volver a la `TRASGO_VERSION` anterior (la imagen sigue en el
host) y `docker compose up -d`; en el desktop, apuntar `/opt/trasgo/current` a la
versión anterior. Si la versión nueva aplicó migraciones, restaurar también
la copia de `data/coordinator/`.

## Copia de seguridad y restauración

Pendiente de diseño por el propietario. Datos a cubrir:

| Dato | Ubicación |
| --- | --- |
| SQLite | `~/stacks/trasgo/data/coordinator/` (`coordinator.db`, `-wal`, `-shm`) |
| JetStream | `~/stacks/trasgo/data/nats/` |
| Configuración y secretos | `~/stacks/trasgo/` (`.env`, `coordinator.env`, `grpc/`, `nats/`) |
| Documentos | RustFS, `documents/<id>/original`. Nunca se borran objetos. |

Restricciones que el procedimiento debe respetar:

- SQLite y JetStream se copian juntos y con el stack detenido
  (`docker compose stop`), para que la cola y la base correspondan al mismo
  instante. Copiar el directorio completo: la base usa WAL.
- El backup actual de `~/stacks` del homelab ya incluye estos directorios,
  pero sin detener el stack la copia puede no ser consistente.
- Tras una restauración, la base puede tener una revisión de modo deseado
  menor que la aplicada por el worker, que la ignora: reiniciar
  `trasgo-worker` (empieza sin revisión aplicada) o escribir un modo nuevo con
  `PUT`. Los jobs en curso los recupera el reaper, las entregas pendientes
  JetStream y el outbox republica lo que faltaba.

## Validación local

```sh
deploy/validate.sh                                       # comprobaciones estáticas
NATS_SERVER_BIN=/ruta/nats-server deploy/validate.sh --smoke
```

Comprueba:

- la sintaxis de los scripts;
- que cada variable de las plantillas y del `environment` de `compose.yaml`
  la lean los binarios;
- la unidad del worker con `systemd-analyze verify`;
- los certificados de `gen-certs.sh` (incluido el SAN `nats`);
- `nats-server.conf` con contraseñas con forma de número, en `nats-server` y
  en la imagen fijada en `compose.yaml`;
- `compose.yaml` renderizado desde las plantillas, con `docker compose config`.

`--smoke` construye la imagen del coordinador y levanta el stack con
`TRASGO_TAILSCALE_IP=127.0.0.2` y una red `proxy` temporal. Comprueba que:

- `/health` responde y `/api/v1` sin token da `401` desde la red `proxy`,
  como lo vería Caddy;
- el coordinador publica solo `50051` y NATS solo `4222`, ambos en
  `127.0.0.2`; `3051` no se publica;
- el worker (binario en el host, sin runtimes Python) se registra por mTLS,
  consume por NATS con TLS y queda `idle`.

Al terminar elimina el proyecto, la red y la imagen de prueba.

## Decisiones pendientes del propietario

Resueltas: apps01 en Docker Compose; gRPC y NATS solo por Tailscale; REST por
Caddy en `trasgo.home.whoangel.work`; NATS `2.15.3` en contenedor.

1. **ACL de Tailscale (pendiente, se continúa sin ella):** limitar
   `apps01:50051,4222` al desktop. Las ACL de Tailscale solo permiten, así
   que hay que sustituir la política "todos a todo" por permisos explícitos
   que conserven el acceso actual (Tailscale SSH, monitoreo de `moseb-srv`,
   subnet route `192.168.1.0/24`, cuentas ajenas). Regla de Trasgo, con
   `hosts` por IP de Tailscale en lugar de tags (un tag cambia el dueño del
   nodo y afecta a Tailscale SSH):

   ```json
   { "src": ["angel-pc"], "dst": ["apps01"], "ip": ["tcp:50051", "tcp:4222"] }
   ```

   Mientras tanto, mTLS en gRPC y TLS con contraseña en NATS protegen ambos
   puertos frente a otros dispositivos del tailnet.
2. **Custodia de las CA:** dónde quedan `grpc/ca.key` y `nats/ca.key` fuera
   de línea, y la política de renovación de certificados.
3. **Copias de seguridad:** procedimiento, destino y retención de
   `~/stacks/trasgo/data` y de RustFS.
4. **Runtime matmul:** habilitarlo o no en el desktop (`WORKER_PYTHON`).
5. **Python de los runtimes:** intérprete descargado por `uv`
   (`/opt/trasgo/python`) o el del sistema.

# Despliegue del dashboard operativo

Procedimiento para desplegar el dashboard de solo lectura en apps01. El
dashboard es un servicio independiente: sirve el frontend Svelte y actúa como
intermediario de solo lectura ante el coordinador. No forma parte del stack de
Docker Compose del coordinador ni se publica a través de Caddy.

## Arquitectura y acceso

- El servicio escucha exclusivamente en `127.0.0.1:8080` de apps01. El
  operador abre `http://127.0.0.1:8080` en su navegador mediante un túnel SSH
  con reenvío de puerto local.
- No se añade una ruta de Caddy para el dashboard ni se publica su puerto en
  la LAN, en Tailscale o en `0.0.0.0`.
- El dashboard consulta al coordinador por su URL REST existente
  (`https://trasgo.home.whoangel.work`) con el token de solo lectura
  `COORDINATOR_API_READ_TOKEN`. La credencial permanece en el proceso del
  dashboard: nunca se entrega al navegador ni se registra en los logs.
- Aunque el navegador manipule una solicitud, el dashboard solo permite `GET`
  sobre los endpoints de monitorización y el coordinador rechaza las
  operaciones de escritura con el token de lectura (`403 forbidden`).

## Credencial de lectura del coordinador

El coordinador debe tener configurado un token de solo lectura distinto del
token de escritura. En apps01, en `~/stacks/trasgo/coordinator.env`:

```sh
openssl rand -hex 32
COORDINATOR_API_READ_TOKEN=<valor generado>
```

- Debe tener al menos 64 caracteres, sin espacios ni caracteres de control.
- No puede ser igual a `COORDINATOR_API_TOKEN`.
- El token de escritura sigue siendo obligatorio y no se usa en el dashboard.
- Tras editar `coordinator.env`, recrear el coordinador para que cargue la
  variable:

  ```sh
  cd ~/stacks/trasgo
  docker compose up -d
  ```

Comprobación opcional desde apps01 (el valor no debe quedar en el historial):

```sh
curl -s -H "Authorization: Bearer $READ_TOKEN" \
  https://trasgo.home.whoangel.work/api/v1/monitor/health
curl -s -o /dev/null -w '%{http_code}\n' -X POST \
  -H "Authorization: Bearer $READ_TOKEN" \
  -H 'Content-Type: application/json' -d '{"type":"ocr","input":"{}"}' \
  https://trasgo.home.whoangel.work/api/v1/jobs
```

La primera petición debe responder la salud del monitor y la segunda debe
devolver `403`.

## Construcción del frontend y del binario

El dashboard se construye en la máquina de desarrollo, con Go y Node/npm
instalados. Desde la raíz del repositorio:

```sh
deploy/dashboard/build.sh dist/dashboard
```

El script instala las dependencias del frontend sin crear un
`package-lock.json`, ejecuta `npm run build` en `dashboard/frontend` y compila
`./cmd/dashboard` para Linux. La salida queda con esta estructura:

```text
dist/dashboard/
  bin/trasgo-dashboard
  dist/                 # index.html, assets y el resto del frontend compilado
```

La compilación es equivalente a ejecutar a mano:

```sh
cd dashboard/frontend
npm install --no-package-lock --no-audit --no-fund
npm run build
cd ../..
mkdir -p dist/dashboard/bin dist/dashboard/dist
cp -a dashboard/frontend/dist/. dist/dashboard/dist/
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/dashboard/bin/trasgo-dashboard ./cmd/dashboard
```

## Instalación en apps01

Todo el servicio vive fuera del stack de Docker, bajo
`/opt/trasgo/dashboard`, con la configuración en `/etc/trasgo/dashboard.env`.
El servicio corre con el usuario de sistema `trasgo-dashboard`, sin shell, sin
contraseña y sin `sudo`.

### Directorios y usuario (una vez)

```sh
sudo useradd --system --user-group --no-create-home --shell /usr/sbin/nologin trasgo-dashboard
sudo install -d -m 0755 /opt/trasgo/dashboard /opt/trasgo/dashboard/releases
sudo install -d -m 0755 /etc/trasgo
```

Ajustar la ruta de `nologin` si la distribución de apps01 usa otra.

### Artefactos y versión activa

Copiar el directorio construido a apps01 y publicarlo como una versión con
enlace `current`, de modo que la vuelta atrás sea cambiar el enlace:

```sh
V=vX.Y.Z
scp -r dist/dashboard "apps01.<tailnet>.ts.net:/tmp/trasgo-dashboard-$V"
```

En apps01:

```sh
V=vX.Y.Z
sudo install -d -m 0755 \
  "/opt/trasgo/dashboard/releases/$V/bin" \
  "/opt/trasgo/dashboard/releases/$V/dist"
sudo cp "/tmp/trasgo-dashboard-$V/bin/trasgo-dashboard" \
  "/opt/trasgo/dashboard/releases/$V/bin/"
sudo cp -a "/tmp/trasgo-dashboard-$V/dist/." \
  "/opt/trasgo/dashboard/releases/$V/dist/"
sudo chown -R root:root "/opt/trasgo/dashboard/releases/$V"
sudo chmod -R a+rX,go-w "/opt/trasgo/dashboard/releases/$V"
sudo ln -sfn "/opt/trasgo/dashboard/releases/$V" /opt/trasgo/dashboard/current
```

El binario y los archivos estáticos quedan propiedad de `root` y solo lectura
para `trasgo-dashboard`.

### Configuración

Crear `/etc/trasgo/dashboard.env` a partir de la plantilla y con permisos
`0600` de `root`:

```sh
sudo install -m 0600 -o root -g root \
  deploy/env/dashboard.env.example /etc/trasgo/dashboard.env
sudoedit /etc/trasgo/dashboard.env
```

Valores:

| Variable | Valor en apps01 | Notas |
| --- | --- | --- |
| `DASHBOARD_ADDR` | `127.0.0.1:8080` | Único host aceptado: `127.0.0.1` con puerto numérico `1-65535`. El arranque falla con `localhost`, `::1`, `0.0.0.0` o una IP externa. |
| `DASHBOARD_COORDINATOR_URL` | `https://trasgo.home.whoangel.work` | URL base HTTP/HTTPS del coordinador; nunca incluye credenciales, query ni fragmento. |
| `DASHBOARD_COORDINATOR_TOKEN` | valor de `COORDINATOR_API_READ_TOKEN` | Obligatoria, mínimo 64 caracteres, sin espacios ni caracteres de control. No es el token de escritura. |
| `DASHBOARD_STATIC_DIR` | `/opt/trasgo/dashboard/current/dist` | Debe contener `index.html`; el arranque falla si no puede leerlo. |
| `DASHBOARD_ENVIRONMENT` | `production` | Etiqueta visible en la interfaz; máximo 64 caracteres sin caracteres de control. |
| `DASHBOARD_MAX_SSE_CLIENTS` | `16` | Número máximo de flujos SSE simultáneos (`1-256`); por encima responde `503`. |

### Servicio systemd

```sh
sudo install -m 0644 deploy/systemd/trasgo-dashboard.service \
  /etc/systemd/system/trasgo-dashboard.service
sudo systemctl daemon-reload
sudo systemctl enable --now trasgo-dashboard
```

La unidad lee `/etc/trasgo/dashboard.env` como `root`, ejecuta el binario como
`trasgo-dashboard` con sistema de archivos de solo lectura y sin capacidades,
y lo reinicia si falla. No necesita ningún directorio de estado escribible.

Comprobación en apps01:

```sh
systemctl status trasgo-dashboard
journalctl -u trasgo-dashboard -f
ss -ltn 'sport = :8080'
```

`ss` debe mostrar el puerto `8080` escuchando solo en `127.0.0.1`, nunca en
`0.0.0.0`, `[::]` ni la IP de Tailscale.

## Túnel SSH

Desde el equipo del operador, abrir un reenvío de puerto local hacia el
listener loopback de apps01:

```sh
ssh -N -o ExitOnForwardFailure=yes \
  -L 127.0.0.1:8080:127.0.0.1:8080 \
  <usuario>@apps01.<tailnet>.ts.net
```

Mantener esa sesión abierta y visitar `http://127.0.0.1:8080` en el
navegador. Si el puerto local `8080` ya está ocupado, usar otro puerto local:

```sh
ssh -N -o ExitOnForwardFailure=yes \
  -L 127.0.0.1:18080:127.0.0.1:8080 \
  <usuario>@apps01.<tailnet>.ts.net
```

y abrir `http://127.0.0.1:18080`. El navegador debe usar `127.0.0.1` o
`localhost` en la URL: el dashboard rechaza peticiones cuyo `Host` u `Origin`
no sea loopback.

Si se cierra el túnel o se pierde la conexión, el navegador deja de recibir
datos y la interfaz muestra la desconexión y los datos como desactualizados;
al restablecer el túnel, se reconecta y recupera una instantánea y el flujo de
eventos.

## Operación

| Acción | Comando en apps01 |
| --- | --- |
| Estado | `systemctl status trasgo-dashboard` |
| Logs | `journalctl -u trasgo-dashboard -f` |
| Reinicio | `sudo systemctl restart trasgo-dashboard` |
| Parada | `sudo systemctl stop trasgo-dashboard` |
| Arranque | `sudo systemctl start trasgo-dashboard` |

### Actualización

1. Construir la nueva versión con `deploy/dashboard/build.sh`.
2. Copiarla a `/opt/trasgo/dashboard/releases/<nueva-versión>/` y cambiar
   `/opt/trasgo/dashboard/current` al nuevo enlace.
3. Reiniciar el servicio:

   ```sh
   sudo systemctl restart trasgo-dashboard
   ```

4. Comprobar el estado y los logs.

### Rotación del token de lectura

1. Generar un valor nuevo con `openssl rand -hex 32`.
2. Actualizar `COORDINATOR_API_READ_TOKEN` en `~/stacks/trasgo/coordinator.env`
   y `DASHBOARD_COORDINATOR_TOKEN` en `/etc/trasgo/dashboard.env`.
3. Recrear el coordinador (`cd ~/stacks/trasgo && docker compose up -d`) y
   reiniciar el dashboard (`sudo systemctl restart trasgo-dashboard`).

### Vuelta atrás

Cambiar `/opt/trasgo/dashboard/current` al directorio de la versión anterior y
reiniciar `trasgo-dashboard`. El dashboard no tiene estado persistente ni
migraciones propias, así que no requiere copia de seguridad.

## Limitaciones

- El dashboard no termina TLS ni tiene autenticación de usuarios propia: el
  control de acceso es el listener loopback y el túnel SSH. No debe publicarse
  en Caddy, en la LAN ni en Tailscale.
- El token de lectura es único y estático; cambiarlo requiere reiniciar el
  coordinador y el dashboard. El dashboard no recibe ni almacena el token de
  escritura.
- Los eventos SSE viven en memoria del coordinador. Tras un reinicio del
  coordinador, el dashboard se reconecta y recupera una instantánea nueva.
- El frontend compilado y el binario se despliegan a mano; no hay actualizador
  automático para el dashboard.
- Las comprobaciones de salud dependen de los endpoints del coordinador y de
  sus timeouts; el dashboard no ejecuta comprobaciones propias contra NATS,
  SQLite ni el almacenamiento de objetos.

# Seguridad de NATS con TLS y autorización

Las conexiones entre el coordinador (`cmd/server`), los workers
(`cmd/stream-client`) y el broker NATS usan TLS de servidor y autenticación
usuario/contraseña. Cada identidad tiene permisos mínimos sobre asuntos de
JetStream. El canal nunca cae a una conexión insegura de forma automática: si
la configuración segura está incompleta o es inválida, el proceso no arranca.

El modo inseguro solo existe como alternativa explícita para desarrollo en
loopback (`*_NATS_INSECURE=true`). No se usa `InsecureSkipVerify` en ningún
caso.

## Variables de entorno

Las variables se leen antes de abrir cualquier conexión o recurso. Los errores
nombran las variables que faltan o son contradictorias, pero nunca muestran sus
valores. Las contraseñas se pasan por variables de entorno, nunca dentro de la
URL (`user:password@...` se rechaza).

### Coordinador

| Variable | Valor por defecto | Descripción |
| --- | --- | --- |
| `COORDINATOR_NATS_URL` | `nats://127.0.0.1:4222` | Un único servidor NATS. Esquema `nats` o `tls`. |
| `COORDINATOR_NATS_USER` | — | Usuario NATS de la identidad `coordinator`. Obligatorio en modo seguro. |
| `COORDINATOR_NATS_PASSWORD` | — | Contraseña del usuario `coordinator`. Obligatoria en modo seguro. |
| `COORDINATOR_NATS_CA` | — | Ruta del certificado PEM de la CA que firma el certificado del servidor. Obligatoria en modo seguro. |
| `COORDINATOR_NATS_INSECURE` | `false` | Solo desarrollo en loopback: desactiva TLS y autenticación. |

### Worker

| Variable | Valor por defecto | Descripción |
| --- | --- | --- |
| `WORKER_NATS_URL` | `nats://127.0.0.1:4222` | Un único servidor NATS. Esquema `nats` o `tls`. |
| `WORKER_NATS_USER` | — | Usuario NATS de la identidad `worker`. Obligatorio en modo seguro. |
| `WORKER_NATS_PASSWORD` | — | Contraseña del usuario `worker`. Obligatoria en modo seguro. |
| `WORKER_NATS_CA` | — | Ruta del certificado PEM de la CA que firma el certificado del servidor. Obligatoria en modo seguro. |
| `WORKER_NATS_INSECURE` | `false` | Solo desarrollo en loopback: desactiva TLS y autenticación. |

Reglas de validación:

- La URL debe ser parseable, tener host no vacío, un solo servidor (sin comas),
  esquema `nats` o `tls` y no puede contener credenciales.
- En modo seguro (por defecto) se exigen usuario, contraseña y CA. Si falta
  alguno, el error indica los nombres de las variables faltantes.
- `*_NATS_INSECURE=true` es un error si se combina con usuario, contraseña o
  CA. Solo se acepta si el host de la URL es `localhost` o una IP loopback
  (`127.0.0.0/8`, `::1`). Se rechazan `0.0.0.0`, direcciones de LAN y nombres
  de host.
- Si no hay ninguna variable de TLS/autenticación y el modo inseguro está
  desactivado, el proceso no arranca y el error indica configurar TLS y
  autenticación o `*_NATS_INSECURE=true` para desarrollo en loopback.
- En modo seguro se registra una advertencia cuando el modo inseguro está
  activo. Los mensajes de error y los logs usan la URL redactada
  (`esquema://host:puerto`), sin usuario ni contraseña.
- Se mantienen `nats.Name` y `nats.Timeout` del coordinador (`coordinator`,
  `3s`) y del worker (`worker_id`, `3s`), así como la política de reconexión
  existente.

## Configuración del broker

El archivo de referencia es `deploy/nats/nats-server.conf`. Contiene
marcadores, no secretos reales:

- `$COORDINATOR_NATS_PASSWORD` y `$WORKER_NATS_PASSWORD` son variables de
  configuración definidas en `nats-secrets.conf`, que `nats-server.conf`
  incluye con `include "nats-secrets.conf"` (ruta relativa al propio archivo).
  La plantilla es `deploy/nats/nats-secrets.conf.example`: cada contraseña va
  entre comillas dobles y el archivo tiene permisos `0600`.
- Las contraseñas no deben pasarse por el entorno del proceso `nats-server`.
  NATS interpreta el valor de una variable de entorno como un valor de
  configuración, de modo que una contraseña con forma de número no se lee
  como cadena: una contraseña solo de dígitos falla en todas las versiones
  probadas, y una que empieza con dígitos seguidos de `e` y más dígitos (por
  ejemplo `6143493e84…`) falla en nats-server 2.11. Ambas pueden salir de
  `openssl rand -hex 32`. Entre comillas, dentro de `nats-secrets.conf`, son
  siempre cadenas.
- `/etc/trasgo/nats/server.crt`, `/etc/trasgo/nats/server.key` y
  `/var/lib/nats/jetstream` son rutas de ejemplo; se deben ajustar a la
  instalación real.
- `listen: 127.0.0.1:4222` mantiene el tráfico de clientes en loopback. El
  archivo incluye comentado `# listen: 0.0.0.0:4222` como ejemplo para un
  despliegue no local, que debe combinarse con firewall y certificados con el
  SAN adecuado.
- `http: 127.0.0.1:8222` mantiene la monitorización en loopback.
- `tls` define `cert_file`, `key_file` y `min_version: "1.2"`. No se verifica
  certificado de cliente: la autenticación es usuario/contraseña. El servidor
  exige TLS a los clientes.
- `jetstream` usa el `store_dir` configurado. Se debe conservar el mismo
  directorio entre migraciones para no perder `WORKER_JOBS` ni `GPU_WORKER`.
- `authorization.users` contiene solo las identidades `coordinator` y
  `worker`. No existe un usuario administrador ni permisos globales `>` ni
  `$JS.API.>`.

Comprobación previa y arranque:

```bash
nats-server -t -c /etc/trasgo/nats/nats-server.conf
exec nats-server -c /etc/trasgo/nats/nats-server.conf
```

`nats-server -t` valida el archivo sin iniciar el broker.

## Generación de contraseñas

Usar una contraseña distinta y aleatoria por identidad:

```bash
umask 077
openssl rand -hex 32 > /etc/trasgo/nats/coordinator.pass
openssl rand -hex 32 > /etc/trasgo/nats/worker.pass
{
  printf 'COORDINATOR_NATS_PASSWORD: "%s"\n' "$(cat /etc/trasgo/nats/coordinator.pass)"
  printf 'WORKER_NATS_PASSWORD: "%s"\n' "$(cat /etc/trasgo/nats/worker.pass)"
} > /etc/trasgo/nats/nats-secrets.conf
chmod 0600 /etc/trasgo/nats/coordinator.pass /etc/trasgo/nats/worker.pass \
  /etc/trasgo/nats/nats-secrets.conf
```

`nats-secrets.conf` lo lee el broker; cada `.pass` se entrega solo al
servicio que usa esa identidad (coordinador o worker). Las comillas de
`nats-secrets.conf` son obligatorias.

`nats-server` registra una advertencia cuando detecta contraseñas en texto
plano en la configuración. Opcionalmente se puede usar un hash bcrypt generado
con `nats server passwd` (herramienta de la CLI de NATS) en el campo
`password:` del usuario correspondiente:

```bash
nats server passwd
# Insertar el hash resultante en el campo password: del usuario en nats-server.conf
```

El cliente sigue enviando la contraseña real a través del canal TLS; el hash
solo existe en la configuración del servidor. No reutilizar la contraseña del
coordinador en el worker ni compartir los archivos de contraseñas entre
servicios innecesariamente.

## Certificados con OpenSSL

El certificado del servidor NATS debe incluir en el SAN los nombres o IP por
los que se conectan el coordinador y el worker (`*_NATS_URL`). El cliente
verifica el host de la URL contra ese SAN usando la CA configurada en
`*_NATS_CA`.

1. Crear la CA:

```bash
openssl genrsa -out ca.key 4096
openssl req -x509 -new -nodes -key ca.key -sha256 -days 3650 \
  -subj "/CN=trasgo-nats-ca" -out ca.crt
```

2. Crear la clave del servidor, la solicitud y las extensiones con SAN y
   `serverAuth`:

```bash
openssl genrsa -out server.key 4096
openssl req -new -key server.key -subj "/CN=localhost" -out server.csr

cat > server.ext <<'EOF'
basicConstraints = CA:FALSE
keyUsage = digitalSignature, keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = DNS:localhost,IP:127.0.0.1
EOF

openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial \
  -out server.crt -days 825 -sha256 -extfile server.ext
```

Para un broker remoto, agregar en `subjectAltName` el DNS o la IP real que
usan `COORDINATOR_NATS_URL` y `WORKER_NATS_URL`. No usar el certificado de la
CA de gRPC si se prefiere separar dominios de confianza; ambos pueden ser
independientes.

3. Permisos recomendados:

```bash
chown root:nats ca.key server.key server.crt ca.crt
chmod 0600 ca.key server.key
chmod 0644 ca.crt server.crt
# Copiar solo ca.crt a los clientes; nunca las claves privadas.
chmod 0600 /etc/trasgo/nats/nats-server.conf /etc/trasgo/nats/nats-secrets.conf
# El store_dir de JetStream debe pertenecer al usuario que ejecuta nats-server.
```

Los clientes solo necesitan el certificado público de la CA (`*_NATS_CA`).
`ca.key` y `server.key` deben permanecer en el servidor con permisos
restringidos. Conviene separar la CA de gRPC y la de NATS para limitar el
alcance de cada clave.

## Permisos por asunto

Los permisos finales de `deploy/nats/nats-server.conf` se comprobaron con una
instancia real de `nats-server` y trazado de sus asuntos.

### Coordinator

Publicar (`publish.allow`):

| Asunto | Operación que lo usa |
| --- | --- |
| `worker.jobs.pending` | `messaging.Publisher.PublishJob`: publica el trabajo en el stream `WORKER_JOBS`. |
| `$JS.API.STREAM.UPDATE.WORKER_JOBS` | `messaging.EnsureTopology` → `js.CreateOrUpdateStream`: la API de JetStream intenta primero actualizar el stream. |
| `$JS.API.STREAM.CREATE.WORKER_JOBS` | `js.CreateOrUpdateStream`: crea el stream cuando la actualización responde que no existe. |
| `$JS.API.STREAM.INFO.WORKER_JOBS` | `js.Stream` / `Stream.Info`: consulta de información del stream (verificación de topología del coordinador y de la prueba aislada). |
| `$JS.API.CONSUMER.INFO.WORKER_JOBS.GPU_WORKER` | `js.Consumer` / `Consumer.Info`: consulta de información del consumer. |
| `$JS.API.CONSUMER.CREATE.WORKER_JOBS.GPU_WORKER.>` | `stream.CreateOrUpdateConsumer`: crea el consumer durable filtrado `GPU_WORKER`. El SDK `nats.go` v1.56 publica en `$JS.API.CONSUMER.CREATE.WORKER_JOBS.GPU_WORKER.<filter_subject>`; en esta topología el asunto observado es `$JS.API.CONSUMER.CREATE.WORKER_JOBS.GPU_WORKER.worker.jobs.pending`. |

Suscribir (`subscribe.allow`):

| Asunto | Operación que lo usa |
| --- | --- |
| `_INBOX_coordinator.>` | Prefijo de inbox propio para las respuestas de las peticiones a la API de JetStream. |

No se incluyen `$JS.API.INFO`, `$JS.API.CONSUMER.CREATE.WORKER_JOBS.GPU_WORKER`
sin sufijo ni `$JS.API.CONSUMER.DURABLE.CREATE.WORKER_JOBS.GPU_WORKER` porque
el flujo probado con esta versión del SDK no los usa.

### Worker

Publicar (`publish.allow`):

| Asunto | Operación que lo usa |
| --- | --- |
| `$JS.API.CONSUMER.INFO.WORKER_JOBS.GPU_WORKER` | `consumer.openNATS` → `js.Consumer(ctx, "WORKER_JOBS", "GPU_WORKER")`: recupera el consumer durable existente. |
| `$JS.API.CONSUMER.MSG.NEXT.WORKER_JOBS.GPU_WORKER` | `broker.Fetch(1, ...)`: solicita el siguiente mensaje al consumer pull. |
| `$JS.ACK.WORKER_JOBS.GPU_WORKER.>` | `msg.InProgress`, `msg.Nak`, `msg.NakWithDelay`, `msg.Term` y `msg.DoubleAck`: publican la confirmación en el asunto de respuesta de la entrega. |

Suscribir (`subscribe.allow`):

| Asunto | Operación que lo usa |
| --- | --- |
| `_INBOX_worker.>` | Prefijo de inbox propio para la respuesta de `Fetch` y para la confirmación de `DoubleAck`; los nombres llevan un sufijo aleatorio. |

El worker no puede publicar en `worker.jobs.pending`, crear o actualizar
streams, crear o borrar consumers, borrar streams ni suscribirse a
`_INBOX_coordinator.>`. La prueba aislada verifica que cada una de esas
operaciones falla con un error de permisos/autorización y que la topología
`WORKER_JOBS`/`GPU_WORKER` permanece intacta.

## Comodines inevitables y prefijos de inbox

Solo se usan los comodines mínimos necesarios:

- `$JS.ACK.WORKER_JOBS.GPU_WORKER.>`: el asunto de confirmación que devuelve
  JetStream incluye metadatos de entrega (secuencia, consumer, intento, etc.)
  como tokens variables.
- `$JS.API.CONSUMER.CREATE.WORKER_JOBS.GPU_WORKER.>`: el SDK añade el filtro
  del consumer (`worker.jobs.pending`) al asunto de creación.
- `_INBOX_coordinator.>` y `_INBOX_worker.>`: cada cliente usa su propio
  prefijo de inbox y añade un identificador aleatorio por petición. El
  coordinador solo puede suscribirse a su prefijo y el worker solo al suyo, de
  modo que ninguna identidad puede leer las respuestas de la otra.

No se concede `>` global ni `$JS.API.>` a ninguna identidad.

## Monitorización

`http: 127.0.0.1:8222` escucha solo en loopback. La prueba aislada comprueba
que la configuración renderizada usa `127.0.0.1` para cliente y monitorización
y que el endpoint HTTP responde por loopback. No se debe exponer el puerto de
monitorización fuera del host; si se necesita, hacerlo detrás de un proxy con
autenticación y TLS, ya que NATS no protege ese endpoint con las credenciales
de cliente.

## Migración desde NATS local sin autenticación

Procedimiento para pasar del NATS local actual sin TLS ni credenciales a la
configuración segura sin perder la topología existente:

1. Detener el coordinador y los workers (por ejemplo con `SIGTERM`) y esperar a
   que terminen los trabajos en curso. No dejar productores ni consumidores
   conectados durante el cambio.
2. Localizar el `store_dir` real que usa el broker actual. El nuevo bloque
   `jetstream { store_dir: ... }` debe apuntar exactamente al mismo directorio:
   no borrar ni recrear el directorio, para conservar `WORKER_JOBS` y el
   consumer `GPU_WORKER`.
3. Detener el `nats-server` actual.
4. Generar contraseñas y certificados según las secciones anteriores. Colocar
   `server.crt`, `server.key`, `nats-secrets.conf` y el `nats-server.conf`
   con las rutas y el `store_dir` reales. Dejar `ca.crt` accesible a
   coordinador y workers.
5. Verificar con `nats-server -t`, arrancar el broker y comprobar el endpoint
   de monitorización en loopback. El broker no necesita contraseñas en su
   entorno.
6. Configurar el entorno del coordinador:
   `COORDINATOR_NATS_URL` apuntando al host/URL cuyo nombre o IP esté en el
   SAN del certificado del servidor (o `tls://127.0.0.1:4222` para loopback),
   `COORDINATOR_NATS_USER=coordinator`, `COORDINATOR_NATS_PASSWORD` y
   `COORDINATOR_NATS_CA=/ruta/a/ca.crt`.
7. Configurar el entorno de los workers con `WORKER_NATS_URL`,
   `WORKER_NATS_USER=worker`, `WORKER_NATS_PASSWORD` y `WORKER_NATS_CA`.
8. Arrancar el coordinador. `EnsureTopology` actualiza/crea la topología sin
   borrarla; con el `store_dir` conservado, el stream y el consumer existentes
   siguen presentes. Después arrancar los workers. No debe aparecer la
   advertencia de modo inseguro; cualquier error de permisos debe investigarse
   sin ampliar permisos a ciegas.

Si se usa el modo de desarrollo en loopback, la alternativa es mantener un
broker local sin TLS ni autenticación y definir `COORDINATOR_NATS_INSECURE=true`
y `WORKER_NATS_INSECURE=true` con una URL de host `localhost` o loopback. El
proceso registra una advertencia y rechaza la configuración si la URL no es
loopback o si se combina con usuario, contraseña o CA. Este modo no debe
usarse fuera de desarrollo local.

## Pruebas

Las pruebas unitarias de validación viven en `internal/natsconn/config_test.go`.
La prueba de integración aislada usa el servidor NATS real, TLS y el archivo
`deploy/nats/nats-server.conf` renderizado con certificados temporales y un
`nats-secrets.conf` con contraseñas con forma de número (regresión
`TestReferenceConfigAcceptsNumberLikePasswords`); está
detrás de la etiqueta `nats_server` y requiere la ruta del binario:

```bash
gofmt -l internal cmd
go vet ./...
go vet -tags nats_server ./...
NATS_SERVER_BIN=/ruta/al/binario/nats-server go test -tags nats_server -count=1 -v ./internal/natsconn/
GORACE="atexit_sleep_ms=0" go test -race -count=1 ./...
```

## Limitaciones

- No se usan NKeys, JWT de NATS ni rotación automática de certificados o
  contraseñas.
- El TLS del broker verifica solo el servidor; no hay TLS mutuo ni
  verificación de certificado de cliente. La identidad se autentica con
  usuario y contraseña sobre TLS.
- La autorización es por identidad (`coordinator` y `worker`), no por worker
  individual: todos los workers comparten las credenciales `worker`. No se
  pueden aplicar permisos distintos entre workers sin crear usuarios o
  cuentas adicionales.
- Los permisos de JetStream están ligados a los nombres fijos `WORKER_JOBS` y
  `GPU_WORKER` y al asunto `worker.jobs.pending`.
- Las contraseñas viajan por variables de entorno y se envían al broker a
  través del canal TLS; se recomienda proteger el entorno del proceso y, en el
  servidor, valorar hashes bcrypt. Cambiarlas implica actualizar el entorno del
  cliente y el del servidor y reiniciar los procesos.
- El endpoint de monitorización en `127.0.0.1:8222` no tiene autenticación ni
  TLS; su protección depende de mantenerlo en loopback o de un proxy externo.
- El modo inseguro solo es para desarrollo en loopback y se rechaza en
  cualquier otro host o combinado con credenciales/TLS.

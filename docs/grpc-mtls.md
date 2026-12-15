# gRPC con TLS mutuo

El canal gRPC entre el coordinador y los workers usa TLS mutuo. El worker
presenta un certificado de cliente firmado por la CA del coordinador y el
coordinador presenta un certificado de servidor. Además de cifrar el canal, el
certificado identifica al worker: cada RPC comprueba que el `worker_id` del
mensaje coincide con la identidad del certificado.

En este documento, «coordinador» es `cmd/server`, «worker» es
`cmd/stream-client` y «cliente de diagnóstico» es `cmd/client`.

## Convención de identidad

El certificado de un worker lleva **exactamente un URI SAN** con la forma:

```text
trasgo://worker/<worker_id>
```

- `<worker_id>` no puede estar vacío ni contener `/`.
- El certificado debe tener `extendedKeyUsage = clientAuth`.
- El `CommonName` (CN) se ignora por completo. La identidad sale del URI SAN
  del certificado ya verificado por TLS.
- El certificado del servidor no usa esta convención: lleva SAN de tipo DNS o
  IP y `extendedKeyUsage = serverAuth`.

Ejemplos válidos de identidad: `trasgo://worker/desktop-01`,
`trasgo://worker/diagnostic-client`.

El worker comprueba al arrancar, en modo TLS, que su `worker_id` configurado
coincide con la identidad de su certificado. Si no coincide, termina con un
error claro antes de registrarse.

## Variables de entorno

### Coordinador

| Variable | Valor por defecto | Descripción |
| --- | --- | --- |
| `COORDINATOR_GRPC_ADDR` | `127.0.0.1:50051` | Dirección de escucha gRPC. |
| `COORDINATOR_TLS_CERT` | — | Certificado del servidor en PEM. |
| `COORDINATOR_TLS_KEY` | — | Clave privada del servidor en PEM. |
| `COORDINATOR_TLS_CLIENT_CA` | — | CA que firma los certificados de los workers. |
| `COORDINATOR_GRPC_INSECURE` | `false` | Solo desarrollo: desactiva TLS. |

### Worker y cliente de diagnóstico

| Variable | Valor por defecto | Descripción |
| --- | --- | --- |
| `WORKER_COORDINATOR_ADDR` | `localhost:50051` | Dirección del coordinador. |
| `WORKER_TLS_CERT` | — | Certificado de cliente del worker en PEM. |
| `WORKER_TLS_KEY` | — | Clave privada del worker en PEM. |
| `WORKER_TLS_CA` | — | CA que firma el certificado del servidor. |
| `WORKER_TLS_SERVER_NAME` | — | Nombre a verificar en el certificado del servidor. Si se omite, se usa el host de `WORKER_COORDINATOR_ADDR`. |
| `WORKER_GRPC_INSECURE` | `false` | Solo desarrollo: desactiva TLS. |

Reglas de validación, aplicadas antes de abrir cualquier listener o conexión:

- Si las tres variables TLS del lado correspondiente están definidas, se usa
  TLS mutuo.
- Si solo algunas están definidas, el proceso no arranca y el error indica qué
  variables faltan.
- Si ninguna está definida y `*_GRPC_INSECURE=false` (o no está definida), el
  proceso no arranca con el mensaje `gRPC TLS is not configured; set ... or
  <X>_GRPC_INSECURE=true for loopback development`.
- `*_GRPC_INSECURE=true` junto con cualquier variable TLS es un error: nunca se
  mezclan ambos modos.
- `*_GRPC_INSECURE=true` solo se acepta si el host de la dirección es
  `localhost` o una IP loopback (`127.0.0.0/8`, `::1`). Se rechazan `0.0.0.0`,
  direcciones de LAN y nombres de host. En ese caso se registra una advertencia
  clara al arrancar.

## Creación manual de certificados con OpenSSL

Los ejemplos usan ECDSA P-256. También es válido RSA de 3072 bits. Ejecutar los
comandos en un directorio de trabajo temporal y guardar los resultados fuera
del repositorio.

### 1. CA

La CA puede ser la misma para todos los entornos de un despliegue, pero su
clave privada debe quedar fuera de línea. No la copie al host del coordinador si
no es imprescindible.

```bash
openssl ecparam -name prime256v1 -genkey -noout -out ca.key
chmod 600 ca.key

openssl req -x509 -new -key ca.key -sha256 -days 3650 \
  -subj "/CN=trasgo-coordinator-ca" \
  -addext "basicConstraints=critical,CA:true" \
  -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -out ca.crt
```

`basicConstraints` debe marcar `CA:true` y `keyUsage` debe incluir
`keyCertSign`.

### 2. Certificado del servidor

El SAN debe incluir el nombre o la IP con la que los workers se conectan
(`WORKER_TLS_SERVER_NAME` o el host de `WORKER_COORDINATOR_ADDR`).

```bash
openssl ecparam -name prime256v1 -genkey -noout -out server.key
chmod 600 server.key

openssl req -new -key server.key -subj "/CN=coordinator" -out server.csr

cat > server-ext.cnf <<'EOF'
basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=serverAuth
subjectAltName=@alt_names

[alt_names]
DNS.1=localhost
IP.1=127.0.0.1
IP.2=::1
EOF

openssl x509 -req -in server.csr -sha256 -days 825 \
  -CA ca.crt -CAkey ca.key -CAcreateserial \
  -extfile server-ext.cnf -out server.crt
```

Ajuste `alt_names` al nombre real del coordinador. Un certificado con
`DNS.1=localhost` solo valida conexiones a `localhost`; para una IP, añada la
IP en `IP.n`.

### 3. Certificado del worker

Sustituya `desktop-01` por el `worker_id` real. Debe coincidir exactamente con
el que el worker envía en `RegisterWorker`, `Heartbeat`, `AcquireJob` y los
mensajes del stream.

```bash
openssl ecparam -name prime256v1 -genkey -noout -out desktop-01.key
chmod 600 desktop-01.key

openssl req -new -key desktop-01.key -subj "/CN=ignored" -out desktop-01.csr

cat > desktop-01-ext.cnf <<'EOF'
basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=clientAuth
subjectAltName=URI:trasgo://worker/desktop-01
EOF

openssl x509 -req -in desktop-01.csr -sha256 -days 825 \
  -CA ca.crt -CAkey ca.key -CAcreateserial \
  -extfile desktop-01-ext.cnf -out desktop-01.crt
```

El CN se ignora; la identidad es el URI SAN. No añada más URI SAN al mismo
certificado.

### 4. Cliente de diagnóstico

`cmd/client` solo registra y envía heartbeats. Necesita su propio certificado
con identidad `trasgo://worker/diagnostic-client`; no puede actuar como otro
worker. Repita el procedimiento del worker cambiando el nombre de los archivos
y el URI SAN:

```bash
openssl ecparam -name prime256v1 -genkey -noout -out diagnostic-client.key
chmod 600 diagnostic-client.key
openssl req -new -key diagnostic-client.key -subj "/CN=ignored" -out diagnostic-client.csr

cat > diagnostic-client-ext.cnf <<'EOF'
basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=clientAuth
subjectAltName=URI:trasgo://worker/diagnostic-client
EOF

openssl x509 -req -in diagnostic-client.csr -sha256 -days 825 \
  -CA ca.crt -CAkey ca.key -CAcreateserial \
  -extfile diagnostic-client-ext.cnf -out diagnostic-client.crt
```

## Permisos y ubicación

- Las claves privadas (`*.key`) deben ser `0600` y pertenecer al usuario del
  servicio que las usa. Nunca se leen desde el repositorio.
- Los certificados (`*.crt`) pueden ser `0644`; no contienen secretos.
- El directorio que los contiene debería ser `0700` y estar fuera del
  repositorio, por ejemplo `/etc/trasgo/tls/` o
  `/var/lib/trasgo/tls/<entorno>/`.
- La clave de la CA se guarda fuera de línea. El coordinador solo necesita
  `ca.crt` como `COORDINATOR_TLS_CLIENT_CA`; no necesita `ca.key`.
- `.gitignore` excluye `*.pem`, `*.key`, `*.crt` y `certs/`. Aun así, no
  guarde material real dentro del árbol de trabajo.
- Los tests generan CA y certificados efímeros en memoria y en `t.TempDir()`;
  nunca se versiona material de prueba.

## Autorización por identidad

Con TLS activo se instalan interceptores de servidor para RPC unarios y de
stream:

| RPC | Comprobación |
| --- | --- |
| `Ping`, `GetWorker` | Basta un peer TLS autenticado. |
| `RegisterWorker`, `Heartbeat`, `AcquireJob` | `worker_id` debe coincidir con la identidad del certificado. |
| `StartJob`, `RenewLease`, `CompleteJob`, `FailJob`, `GetDocumentAccess` | `lease.worker_id` debe coincidir con la identidad. Un lease ausente llega al handler, que mantiene su `InvalidArgument`; solo un `worker_id` distinto produce `PermissionDenied`. |
| `Connect` | Cada `WorkerMessage` recibido debe llevar el `worker_id` de la identidad, incluido el `worker_id` anidado del heartbeat. Si no coincide, el stream termina con `PermissionDenied`. |
| Cualquier método no listado | `PermissionDenied`. Un RPC futuro no queda abierto por olvido. |

Un peer sin certificado o con un URI SAN inválido recibe `Unauthenticated`.
Un `worker_id` distinto recibe `PermissionDenied` con el mensaje
`worker_id does not match the client certificate`.

## Modo inseguro de desarrollo

`COORDINATOR_GRPC_INSECURE=true` y `WORKER_GRPC_INSECURE=true` permiten trabajar
sin certificados en loopback. En ese modo:

- No hay identidad de certificado y los interceptores de autorización no se
  instalan; las comprobaciones de identidad se omiten.
- El proceso registra una advertencia al arrancar.
- Solo se acepta `localhost` o una IP loopback. `0.0.0.0` se rechaza para
  evitar exponer un servicio sin autenticación en todas las interfaces.
- Nunca se activa de forma automática: si TLS no está configurado y el modo
  inseguro no se pidió explícitamente, el proceso no arranca.

## Rotación

No hay rotación automática ni recarga en caliente. Los certificados se emiten
con la validez indicada y, al renovarlos, hay que reiniciar el coordinador y los
workers para que carguen los archivos nuevos. No se admite rotación solapada de
CA: todos los certificados deben encadenar con la CA configurada en cada
proceso.

## Limitaciones conocidas

- No hay revocación (CRL/OCSP) ni lista de revocación. La única forma de retirar
  un certificado es rotar la CA o dejar de confiar en ella.
- No hay integración con Vault ni emisión automática de certificados.
- No hay rotación de claves ni recarga en caliente.
- La autorización es por identidad de worker; no hay permisos por job ni por
  tipo de operación más allá de lo indicado.
- El certificado de worker solo puede llevar una identidad. Un certificado
  multi-URI se rechaza.
- El CN no se usa; si una herramienta antigua depende del CN, no funcionará.
- La seguridad depende de la protección de la CA y de las claves privadas. Si
  la CA se compromete, cualquiera puede emitir certificados de worker.
- El cliente de diagnóstico tiene la identidad `diagnostic-client` y solo puede
  operar como ese worker.

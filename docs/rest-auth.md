# Autenticación de la API REST

La API REST del coordinador (por defecto `127.0.0.1:3051`) protege todo el grupo
`/api/v1` con un token estático enviado como `Authorization: Bearer <token>`.
No hay usuarios ni JWT: el token de escritura tiene acceso completo a la API y
un segundo token opcional de solo lectura solo permite `GET` y `HEAD`.

## Variables de entorno

| Variable | Descripción |
| --- | --- |
| `COORDINATOR_API_TOKEN` | Token de acceso completo (lectura y escritura). Obligatorio por defecto. Mínimo 64 caracteres, sin espacios ni caracteres de control. |
| `COORDINATOR_API_READ_TOKEN` | Token opcional de solo lectura, distinto del anterior. Mínimo 64 caracteres, sin espacios ni caracteres de control. También se acepta `COORDINATOR_API_READONLY_TOKEN` como alias. |
| `COORDINATOR_API_INSECURE` | `true` desactiva la autenticación, solo para desarrollo. Valor por defecto `false`. |
| `COORDINATOR_HTTP_ADDR` | Dirección `host:puerto` del listener REST. Valor por defecto `127.0.0.1:3051`. Un valor inválido hace fallar el arranque. |

El coordinador valida la configuración antes de abrir cualquier recurso:

- Sin `COORDINATOR_API_TOKEN` y sin `COORDINATOR_API_INSECURE=true`: el
  arranque falla. Un token de lectura por sí solo no habilita el arranque y no
  hay paso automático al modo inseguro.
- Cualquier token y `COORDINATOR_API_INSECURE=true` a la vez: configuración
  contradictoria, el arranque falla.
- El token de lectura no puede ser igual al de escritura.
- `COORDINATOR_API_INSECURE=true` solo se acepta si el listener HTTP está en
  loopback (`COORDINATOR_HTTP_ADDR` sin definir o con un host de loopback) y deja un aviso en el log.

## Generación del token

```sh
openssl rand -hex 32
```

Genera 32 bytes aleatorios (64 caracteres hexadecimales). Guardarlo fuera del
repositorio, por ejemplo en el `.env` del coordinador (ignorado por Git) o en
un archivo con permisos `0600` del usuario del servicio:

```sh
COORDINATOR_API_TOKEN=$(openssl rand -hex 32)
```

Para cambiar un token, generar uno nuevo, actualizar la variable y reiniciar
el coordinador; el token anterior deja de valer en ese momento. Si hay token de
lectura, debe generarse por separado:

```sh
COORDINATOR_API_READ_TOKEN=$(openssl rand -hex 32)
```

## Ejemplos

```sh
TOKEN=...        # el valor de COORDINATOR_API_TOKEN
READ_TOKEN=...   # el valor de COORDINATOR_API_READ_TOKEN

curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:3051/api/v1/jobs

curl -s -H "Authorization: Bearer $READ_TOKEN" http://127.0.0.1:3051/api/v1/workers

curl -s -X POST http://127.0.0.1:3051/api/v1/jobs \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"type":"simulation","input":"{}"}'

# Con el token de solo lectura, la escritura se rechaza con 403.
curl -s -X POST http://127.0.0.1:3051/api/v1/jobs \
  -H "Authorization: Bearer $READ_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"type":"simulation","input":"{}"}'

curl -s -H "Authorization: Bearer $TOKEN" \
  -F file=@runtime/paddleocr/documents/invoice_mx.png \
  http://127.0.0.1:3051/api/v1/documents

# Público, sin token: {"status":"ok"}
curl -s http://127.0.0.1:3051/health
```

Desarrollo local sin token:

```sh
COORDINATOR_API_INSECURE=true go run ./cmd/server
```

## Comportamiento

- Credenciales ausentes, incorrectas o mal formadas (otro esquema, token
  vacío, espacios adicionales) devuelven `401` con `WWW-Authenticate: Bearer`
  y `{"error":"unauthorized"}`. El rechazo ocurre antes del handler, así que
  una solicitud no autorizada no crea jobs ni sube documentos.
- El token de escritura mantiene acceso completo. El token de solo lectura
  únicamente autoriza `GET` y `HEAD`; cualquier otro método devuelve
  `403 {"error":"forbidden"}` antes del handler, sin efectos secundarios.
- Con el token de lectura, los `GET` existentes usan proyecciones seguras: los
  jobs omiten `input`, `result` y `error` e incluyen `attempts`; los documentos
  omiten `original_name`, `sha256` y `error`. El token de escritura conserva
  las respuestas completas de siempre.
- El esquema `Bearer` no distingue mayúsculas y minúsculas; el token sí.
- Los tokens se comparan en tiempo constante (`crypto/subtle`).
- `GET /health` sigue siendo público y solo responde `{"status":"ok"}`.
- Los tokens y el encabezado `Authorization` no se registran en los logs.
- Gin no confía en ningún proxy: `X-Forwarded-For` y `X-Real-IP` se ignoran
  para determinar la IP del cliente.

## Acceso remoto

Por defecto el listener HTTP está en loopback. El token viaja en texto claro
dentro de cada solicitud, así que cualquier acceso desde otra máquina debe
hacerse por HTTPS o por un túnel cifrado (SSH). Nunca exponer `:3051` en la red
sin TLS.

En el despliegue con Docker Compose (ver `docs/deployment.md`) el coordinador
escucha en `0.0.0.0:3051` dentro de su contenedor, sin publicar el puerto en el
host. Solo el reverse proxy con TLS, conectado a la misma red Docker, llega a
ese puerto.

## Limitaciones

- Como máximo un token de escritura y un token de lectura, sin usuarios ni
  permisos por endpoint más allá de la separación lectura/escritura.
- Sin rotación automática ni múltiples tokens válidos a la vez: el cambio de
  token requiere reiniciar el coordinador.
- Sin límite de intentos fallidos (rate limiting).
- En modo inseguro no hay autenticación alguna.
- El contrato de consulta y eventos del dashboard está en
  `docs/monitoring-dashboard-api.md`.

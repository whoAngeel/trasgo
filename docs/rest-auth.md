# Autenticación de la API REST

La API REST del coordinador (por defecto `127.0.0.1:3051`) protege todo el grupo
`/api/v1` con un token estático enviado como `Authorization: Bearer <token>`.
No hay usuarios, roles, JWT ni OAuth2: quien tiene el token tiene acceso
completo a la API.

## Variables de entorno

| Variable | Descripción |
| --- | --- |
| `COORDINATOR_API_TOKEN` | Token de acceso. Obligatorio por defecto. Mínimo 64 caracteres, sin espacios ni caracteres de control. |
| `COORDINATOR_API_INSECURE` | `true` desactiva la autenticación, solo para desarrollo. Valor por defecto `false`. |
| `COORDINATOR_HTTP_ADDR` | Dirección `host:puerto` del listener REST. Valor por defecto `127.0.0.1:3051`. Un valor inválido hace fallar el arranque. |

El coordinador valida la configuración antes de abrir cualquier recurso:

- Sin token y sin `COORDINATOR_API_INSECURE=true`: el arranque falla. No hay
  paso automático al modo inseguro.
- Token y `COORDINATOR_API_INSECURE=true` a la vez: configuración
  contradictoria, el arranque falla.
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

Para cambiar el token, generar uno nuevo, actualizar la variable y reiniciar
el coordinador; el token anterior deja de valer en ese momento.

## Ejemplos

```sh
TOKEN=...   # el valor de COORDINATOR_API_TOKEN

curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:3051/api/v1/jobs

curl -s -X POST http://127.0.0.1:3051/api/v1/jobs \
  -H "Authorization: Bearer $TOKEN" \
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
- El esquema `Bearer` no distingue mayúsculas y minúsculas; el token sí.
- El token se compara en tiempo constante (`crypto/subtle`).
- `GET /health` sigue siendo público y solo responde `{"status":"ok"}`.
- El token y el encabezado `Authorization` no se registran en los logs.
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

- Un único token compartido, sin usuarios ni permisos por endpoint.
- Sin rotación automática ni múltiples tokens válidos a la vez: el cambio de
  token requiere reiniciar el coordinador.
- Sin límite de intentos fallidos (rate limiting).
- En modo inseguro no hay autenticación alguna.

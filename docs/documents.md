# Documentos

El coordinador acepta imágenes por HTTP, guarda su contenido en un almacenamiento
de objetos compatible con S3 (RustFS en el homelab) y sus metadatos en SQLite.
Todavía no crea jobs ni los workers descargan documentos.

## Configuración

Variables del coordinador (todas obligatorias salvo `S3_FORCE_PATH_STYLE`):

| Variable | Ejemplo |
| --- | --- |
| `S3_ENDPOINT` | `https://s3.home.whoangel.work` |
| `S3_REGION` | `us-east-1` |
| `S3_BUCKET` | `trasgo-dev` |
| `S3_ACCESS_KEY_ID` | — |
| `S3_SECRET_ACCESS_KEY` | — |
| `S3_FORCE_PATH_STYLE` | `true` (por defecto `false`) |

- Sin ninguna variable `S3_*`: los jobs funcionan igual, `POST /api/v1/documents`
  responde 503 y `GET /api/v1/documents/:id` sigue leyendo SQLite.
- Con algunas variables pero no todas, o con valores inválidos, el coordinador no arranca.
- El bucket lo aprovisiona la infraestructura: el coordinador no lo crea ni lo verifica al arrancar.

## `POST /api/v1/documents`

`multipart/form-data` con la imagen en el campo `file`. Otros campos se ignoran.

```sh
curl -i -F file=@factura.png http://127.0.0.1:3051/api/v1/documents
```

Límites:

- Solo PNG y JPEG, detectados por el contenido. No se usan la extensión, el MIME del cliente ni el tamaño declarado.
- Archivo de 10 MiB como máximo; body multipart completo de 11 MiB como máximo.
- Cada lado entre 64 y 4096 px, y 12 000 000 píxeles como máximo. La imagen se decodifica completa para validarla.
- Estos límites no garantizan que la inferencia OCR no se quede sin memoria.

Respuestas:

| Código | Caso |
| --- | --- |
| 201 | Guardado. `Location: /api/v1/documents/<id>`, body con los metadatos (`state: ready`). |
| 400 | No es multipart, falta el campo `file` o el multipart está mal formado. |
| 408 | El cliente canceló o la lectura excedió el plazo (2 min por solicitud de subida). |
| 413 | `file too large` (archivo) o `request body too large` (body completo). |
| 415 | No es PNG ni JPEG. |
| 422 | Imagen corrupta o dimensiones fuera de rango. |
| 500 | No se pudieron guardar los metadatos (incluye `id` si el documento llegó a crearse). |
| 502 | `document upload outcome unknown`: el Put devolvió error, el documento queda `uploading`; incluye `id`. |
| 503 | Almacenamiento no configurado. |

Los mensajes de error son fijos: los detalles de S3 y SQLite solo van al log del coordinador.

## `GET /api/v1/documents/:id`

Devuelve `id`, `original_name` (saneado), `content_type`, `size_bytes`, `sha256`, `width`,
`height`, `state`, `error` (si `failed`), `created_at` y `updated_at`. No expone la object key.
Un id inexistente o que no es UUID responde 404.

## Estados

1. Se valida la imagen en un archivo temporal privado (`0600`), calculando el SHA-256 al escribirlo.
2. Se crea el documento `uploading` con su object key `documents/<id>/original`. Si falla, no se sube nada.
3. Se sube el archivo temporal (rebobinable: el SDK puede reintentar) con un plazo propio de 2 min.
4. Se marca `ready` tras confirmar el Put, con un timeout propio de 5 s que no depende de la cancelación de la solicitud.
   Cualquier error del Put deja el documento en `uploading`, incluso un 4xx: el SDK reintenta, y un intento
   anterior puede haber guardado el objeto aunque el último fallara. `failed` queda solo para fallos locales
   antes de enviar nada.
5. El archivo temporal se borra siempre al terminar la solicitud.

Ninguna transacción de SQLite queda abierta durante la subida. Un documento que queda en
`uploading` después de su solicitud tiene un resultado desconocido (cualquier error del Put,
o Put confirmado pero sin poder marcarlo `ready`). Conserva `object_key`, `sha256`
y `size_bytes` para reconciliarlo; el coordinador registra esos casos en el log.

## Reconciliación

Cuando hay almacenamiento configurado, el coordinador ejecuta una reconciliación
automática para resolver los documentos que quedaron en `uploading` por un Put
ambiguo o una caída del coordinador. Cada 30 s lista como máximo 10 documentos
`uploading` con más de 5 min de antigüedad, lee cada objeto con un timeout de
30 s y compara su tamaño y SHA-256 con los metadatos. El Put de una subida tiene
un plazo propio de 2 min, y el marcado final 5 s; por eso el mínimo de 5 min
supera el tiempo máximo que una subida activa puede seguir en `uploading`.

Resultados:

- El tamaño y el SHA-256 coinciden: el documento pasa a `ready`.
- El objeto existe pero el tamaño o el SHA-256 no coinciden: pasa a `failed`
  con el motivo `stored object does not match`.
- El GET confirma que la clave no existe (`NoSuchKey`): pasa a `failed` con el
  motivo `stored object is missing`.
- Cualquier otro error (red, credenciales, bucket ausente, timeout de objeto o
  un 404 sin `NoSuchKey`) deja el documento en `uploading` para otra pasada.

Un `HEAD` que responde 404 no confirma ausencia: no trae cuerpo de error y no
permite distinguir una clave ausente de un bucket ausente. Solo el código
`NoSuchKey` de un GET confirma que la clave no existe.

El cursor es round-robin y vive en memoria: cada pasada empieza después del
último documento listado y, si la pasada devuelve menos de 10 documentos,
vuelve al inicio. Así un documento que falla de forma persistente se visita
como máximo una vez por vuelta completa. El cursor no se conserva entre
reinicios: tras reiniciar, la primera pasada vuelve a empezar por el principio.

La reconciliación nunca borra objetos, no lista el bucket y no deduplica. Si
RustFS no devuelve `NoSuchKey` en el GET de una clave ausente, la ausencia no se
puede confirmar y el documento permanece en `uploading`.

## Acceso de workers (GetDocumentAccess)

El RPC `GetDocumentAccess` recibe `job_id` y el `lease` vigente del worker. No acepta
identificador de documento, object key ni URL: el coordinador toma el documento de la
referencia persistida en el job.

La URL prefirmada se emite con un TTL de `min(60 s, lease restante)` truncado a segundos.
Si al lease le quedan menos de 5 s, la solicitud se rechaza.

Errores:

- `InvalidArgument`: falta `job_id` o el lease está mal formado.
- `NotFound`: el job no existe.
- `PermissionDenied`: el worker o el token del lease no coinciden con el job.
- `FailedPrecondition`: el job no está en ejecución, no tiene documento, el documento no
  está `ready`, el intento es obsoleto, el lease expiró o expira demasiado pronto.
- `Unavailable`: S3 no está configurado o el prefirmado falló.

Una URL ya emitida no se puede revocar antes de expirar. El lease no sustituye la
autenticación del worker: gRPC todavía no autentica workers. Las URLs, sus firmas y los
tokens de lease nunca se registran en el log.

OCR documental sigue deshabilitado por defecto.

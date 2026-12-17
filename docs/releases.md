# Versiones, CI y publicación

## Versionado

- Versiones semánticas con tag anotado `vMAJOR.MINOR.PATCH` sobre un commit de
  `main`. La primera es `v0.1.0`.
- Mientras la versión sea `0.x`, un cambio de `MINOR` puede romper
  compatibilidad (protocolo gRPC, formato de NATS, configuración); `PATCH` es
  solo para correcciones compatibles.
- Coordinador y worker se despliegan siempre con la misma versión.
- El module path de Go es `github.com/whoAngeel/worker`, sin sufijo `/vN`: Go
  solo acepta tags `v0.x.y` y `v1.x.y` para este módulo. Publicar `v2.0.0`
  exige cambiar antes el module path a `.../v2`.

La versión la incrusta el propio toolchain de Go a partir del tag, sin
`-ldflags`, así que la compilación sigue siendo reproducible:

| Origen del binario | `--version` |
| --- | --- |
| Commit con tag `v0.1.0` | `v0.1.0 (commit 5eb6013f6075)` |
| Commit sin tag | `v0.0.0-20261216212648-5eb6013f6075 (commit 5eb6013f6075)` |
| Árbol con cambios sin confirmar | lo anterior con `+dirty` y `modified` |
| `go run` | `devel` |

```sh
trasgo-coordinator --version
trasgo-worker --version
```

Los dos binarios escriben esa misma línea en el log al arrancar.

## CI (`.github/workflows/ci.yml`)

Se ejecuta en los pull requests hacia `main`, en cada push a `main` y a mano (una rama sin pull request no ejecuta CI). Las
versiones de las herramientas están fijadas en `.github/actions/` y coinciden
con `BUILDINFO`: Go 1.27.4, `protoc` 3.21.12, `protoc-gen-go` v1.36.12,
`protoc-gen-go-grpc` v1.6.2 y `nats-server` v2.15.3 (con su SHA-256). Las
acciones de terceros están fijadas por commit.

| Job | Comprueba |
| --- | --- |
| Go | `gofmt`, `go vet` (también con los tags `nats_server`, `integration`, `nats_live` y `objectstore_live`), `go test -race ./...` y las pruebas `nats_server` contra un `nats-server` real. |
| Python | Pruebas unitarias de `runtime/paddleocr` y `runtime/python` sin las pruebas `hardware`. Paddle y Torch se importan de forma diferida, así que no se instalan. |
| Despliegue | `deploy/validate.sh --smoke` (falla si alguna comprobación se omite) y dos compilaciones con `deploy/build.sh`, con la caché de Go vacía entre ambas, que deben coincidir byte a byte. |

No se ejecutan en CI, porque necesitan GPU o servicios reales: las pruebas
con tag `integration`, `nats_live` y `objectstore_live`, las pruebas
`hardware` de Python ni el harness `test/integration/secure`.

## Publicar una versión (`.github/workflows/release.yml`)

1. Comprobar que el CI de `main` está en verde.
2. Crear y subir el tag desde el commit de `main`:

   ```sh
   git tag -a v0.1.0 -m "v0.1.0" origin/main
   git push origin v0.1.0
   ```

3. El workflow `Release`:
   - exige que el commit del tag tenga un run de CI en verde (no vuelve a
     ejecutar la suite: si el CI de `main` aún no terminó, falla y hay que
     esperar y volver a subir el tag);
   - rechaza un tag que no sea `vX.Y.Z` o que no apunte a un commit de `main`;
   - compila con `deploy/build.sh` y comprueba que la versión de los binarios
     es el tag;
   - construye la imagen con `deploy/docker/build-image.sh` y la sube a
     `ghcr.io/whoangeel/trasgo-coordinator:vX.Y.Z`;
   - crea el GitHub Release con `trasgo-coordinator`, `trasgo-worker`,
     `BUILDINFO`, `SHA256SUMS` y `trasgo-coordinator-image.tar.gz`, y anota en
     las notas el digest de la imagen.
   - incluye `trasgo-dashboard.tar.gz` y `trasgo-dashboard.sha256` para el
     servicio de monitoreo. Verificar el checksum antes de descomprimirlo e
     instalarlo según [el despliegue del dashboard](monitoring-dashboard-deployment.md).

Un tag publicado no se mueve ni se reutiliza: una corrección es una versión
nueva.

Primera publicación: GHCR crea el paquete `trasgo-coordinator` como privado.
Hay que hacerlo público una vez (GitHub, *Packages*, *Package settings*,
*Change visibility*) para que apps01 pueda descargar la imagen sin
credenciales. La imagen solo contiene el binario, sin configuración ni
secretos.

## Despliegue de una versión

El despliegue es manual y por descarga: ningún workflow accede a apps01 ni al
tailnet. Dos scripts hacen los pasos y verifican el resultado; los dos aceptan
`--dry-run` para ver el plan sin cambiar nada.

```sh
# apps01 (coordinador)
deploy/update-coordinator.sh vX.Y.Z --dry-run
deploy/update-coordinator.sh vX.Y.Z [--backup-data]

# desktop (worker; el token solo para comprobar que está libre)
read -rs "T?Token: "; export TRASGO_API_TOKEN=$T; unset T   # zsh
deploy/update-worker.sh vX.Y.Z --dry-run
deploy/update-worker.sh vX.Y.Z
```

- `update-coordinator.sh`: baja la imagen de GHCR, compara el `compose.yaml`
  del tag con el del stack y pregunta antes de aplicarlo, guarda
  `compose.yaml.bak-<anterior>` y `.env.bak-<anterior>`, cambia
  `TRASGO_VERSION`, ejecuta `docker compose up -d` y espera a que el log
  indique la versión y `/health` responda 200. `--backup-data` detiene el
  stack y copia `data/` antes (las migraciones de SQLite no se deshacen).
- `update-worker.sh`: baja `trasgo-worker` del Release, verifica `SHA256SUMS` y
  la versión embebida, comprueba por REST que el worker esté `idle` o
  `paused` (solo lee: nunca lo pausa ni lo reanuda), instala en
  `/opt/trasgo/releases/vX.Y.Z/`, cambia `current`, reinicia el servicio y
  espera a que informe la versión y se registre.
- apps01 no tiene checkout del repositorio: bajar el script del tag que se va
  a instalar (`curl -fsSLO https://raw.githubusercontent.com/whoAngeel/trasgo/vX.Y.Z/deploy/update-coordinator.sh`,
  revisarlo y `chmod +x`). Los scripts existen desde la versión que los
  incluye: la primera actualización con ellos es a esa versión.
- Vuelta atrás: ejecutar el mismo script con la versión anterior. Si la
  versión nueva aplicó migraciones, restaurar antes la copia de `data/`.

## Aviso de versión nueva del worker

`deploy/check-worker-update.sh` compara `trasgo-worker --version` con el último
GitHub Release (un `GET` público, sin token) y solo informa: no descarga ni
instala nada. Pensado para una barra de estado, que puede consultarlo con
frecuencia porque la respuesta se guarda en caché (1 hora por defecto).

```sh
deploy/check-worker-update.sh            # una línea de texto
deploy/check-worker-update.sh --json     # {"status","installed","latest","checked_at"}
deploy/check-worker-update.sh --refresh  # ignora la caché
```

| `status` | Significado |
| --- | --- |
| `current` | Está en la última versión |
| `update-available` | Hay un PARCHE nuevo (compatible) |
| `minor-update` | Hay un MENOR o MAYOR nuevo: en `0.x` puede ser incompatible |
| `ahead` | Está por delante del último release |
| `unknown` | Binario de desarrollo, o no se pudo consultar GitHub |

Limitación: compara con el último release, no con la versión que corre el
coordinador. Hay que actualizar primero el coordinador (apps01) y después el
worker, aunque el aviso aparezca antes. El script termina siempre con código 0:
la respuesta está en `status`.

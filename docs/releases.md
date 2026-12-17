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
   - ejecuta el CI completo;
   - rechaza un tag que no sea `vX.Y.Z` o que no apunte a un commit de `main`;
   - compila con `deploy/build.sh` y comprueba que la versión de los binarios
     es el tag;
   - construye la imagen con `deploy/docker/build-image.sh` y la sube a
     `ghcr.io/whoangeel/trasgo-coordinator:vX.Y.Z`;
   - crea el GitHub Release con `trasgo-coordinator`, `trasgo-worker`,
     `BUILDINFO`, `SHA256SUMS` y `trasgo-coordinator-image.tar.gz`, y anota en
     las notas el digest de la imagen.

Un tag publicado no se mueve ni se reutiliza: una corrección es una versión
nueva.

Primera publicación: GHCR crea el paquete `trasgo-coordinator` como privado.
Hay que hacerlo público una vez (GitHub, *Packages*, *Package settings*,
*Change visibility*) para que apps01 pueda descargar la imagen sin
credenciales. La imagen solo contiene el binario, sin configuración ni
secretos.

## Despliegue de una versión

Ver `docs/deployment.md`, sección *Actualización*:

- apps01: `TRASGO_VERSION=vX.Y.Z` en `~/stacks/trasgo/.env` y
  `docker compose pull coordinator && docker compose up -d`.
- Desktop: descargar `trasgo-worker` del GitHub Release, verificar
  `SHA256SUMS`, instalarlo en `/opt/trasgo/releases/vX.Y.Z/` y reiniciar
  `trasgo-worker` con la pausa previa.

El despliegue es manual y por descarga: ningún workflow accede a apps01 ni al
tailnet.

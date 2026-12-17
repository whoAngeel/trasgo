# ADR 0001: Interfaz de monitoreo embebida en el coordinator (Svelte + Vite)

**Estado:** Aceptada — 2026-06-16

Este ADR decide cómo construir la primera interfaz frontend para monitorear el sistema: una SPA en **Svelte + Vite**, compilada a estáticos y **embebida en el binario del coordinator**, que consume los endpoints REST de solo lectura que ya existen mediante polling. No requiere cambios en el backend ni nuevas piezas en el despliegue. Este documento inaugura la convención `docs/adr/` (número, título y estado al inicio).

## Contexto

| Hecho | Evidencia |
|-------|-----------|
| El coordinator ya expone endpoints de solo lectura: `GET /health`, `GET /api/v1/jobs`, `/jobs/:id`, `/workers`, `/workers/:id`, `/workers/:id/availability`, `/documents/:id` | `internal/httpapi/router.go:77-94` |
| La API se autentica con un bearer token estático (`COORDINATOR_API_TOKEN`), sin usuarios ni roles | `internal/httpapi/router.go:79-82`, `docs/rest-auth.md` |
| La vivacidad de los workers vive en un registro en memoria con TTL de 30 s; no hay historial | `internal/worker/registry.go:11-17`, `docs/worker-availability.md:17-19` |
| Los jobs y documentos persisten en SQLite; los eventos se publican a NATS JetStream vía outbox | `cmd/server/main.go:296,309` |
| No existe ningún frontend, ni `package.json`, ni `*.html` en el repo | glob del repositorio |
| No hay métricas: sin `/metrics`, Prometheus ni OpenTelemetry | grep del repositorio |
| El REST (3051) no se publica: Caddy hace `reverse_proxy` del host `trasgo.home.whoangel.work` al alias `trasgo-coordinator` | `deploy/compose/Caddyfile.snippet:4-7` |
| No había convención de ADRs: `docs/` contiene 11 guías temáticas en español sin numeración | `docs/` |

## Decisión

| Tema | Decisión |
|------|----------|
| Stack | Svelte 5 + Vite + TypeScript, compilado a estáticos. Svelte sobre React por bundle más liviano, sin virtual DOM en runtime y menos boilerplate de estado; el ecosistema de charts se cubre con ECharts (vanilla, independiente del framework). |
| Servido por | `embed.FS` en el binario del coordinator (`//go:embed all:ui/dist`), servido por gin en `/` con fallback a `index.html` para rutas SPA. Un solo binario: Caddy y el compose no cambian. |
| Fuente de datos | **Polling** de los GET existentes de `/api/v1` cada ~5 s (cadencia coherente con el TTL de 30 s de los heartbeats). Sin SSE, WebSocket ni suscripción a NATS. |
| Autenticación del navegador | El usuario ingresa una vez el `COORDINATOR_API_TOKEN` en la UI; se guarda en `localStorage` y se envía como `Authorization: Bearer` en cada request. El HTML de la UI no va detrás del middleware de bearer (solo cubre `/api/v1`). |
| Directorio y build | Código en `ui/`, salida en `ui/dist/`, target de Makefile nuevo `ui-build` (los targets `js-*` existentes significan JetStream, `Makefile:39-46`). |
| Alcance de la v1 | Tres paneles: **workers** (estado, `last_seen`, disponibilidad), **jobs** (lista, progreso, intentos/estado) y **health**. Los documentos quedan fuera: solo existe `GET /documents/:id`, sin listado. |

## Consecuencias

**Positivas**

- Cero cambios de backend: solo lectura sobre la superficie REST ya existente.
- Despliegue sin tocar `deploy/compose/` ni el Caddyfile: el UI viaja dentro del binario.
- Una sola pieza que construir, versionar y arrancar.

**Negativas**

- El build necesita toolchain Node (Vite/Svelte) en CI y en `deploy/build.sh`.
- El polling no es tiempo real: la latencia máxima de visualización es la cadencia (≈5 s).
- El estado de los workers se pierde al reiniciar el coordinator (registro en memoria); la UI no puede mostrar más de lo que la API expone.
- El token en `localStorage` es accesible para cualquier JS en la misma origen; se mitiga no insertar HTML sin sanitizar y mantener la UI bajo la misma origen que la API.

## Alternativas consideradas

| Alternativa | Por qué se descarta |
|-------------|----------------------|
| HTML/JS vanilla sin build | Válida para unos paneles, pero el mantenimiento se degrada rápido al crecer la UI; se reevalúa solo si la v1 nunca pasa de paneles simples. |
| Contenedor frontend separado (React/Vue en compose) | Añade una pieza más que desplegar, asegurar y mantener, sin ganar nada: el coordinator ya sirve HTTP. |
| React en lugar de Svelte | Ecosistema mayor, pero más boilerplate de estado y runtime más pesado; para este alcance el beneficio no compensa. |
| Suscribirse a NATS JetStream desde el UI | Acopla el frontend al broker (credenciales, red interna, protocolo) y JetStream no ofrece consultas históricas de jobs/workers. |
| Prometheus / OpenTelemetry | No existe infraestructura de métricas en el proyecto; construirla es un proyecto aparte. Fuera de alcance de este ADR. |

## Fuera de alcance

- Métricas (Prometheus/OTel), dashboards de rendimiento o históricos.
- Tiempo real (SSE/WebSocket): si el polling se queda corto, un ADR posterior puede añadirlo.
- Operaciones de escritura desde la UI (crear/pausar jobs, cambiar disponibilidad).
- Usuarios, roles o reemplazo del bearer token estático.

## Checklist de verificación

- [ ] `make ui-build` produce `ui/dist/` y el binario del coordinator sirve la UI en `/`.
- [ ] La UI funciona detrás de Caddy sin cambios en `Caddyfile.snippet`.
- [ ] Sin token, los GET de `/api/v1` siguen devolviendo 401 y la UI lo indica.
- [ ] `deploy/validate.sh` sigue en verde tras embeber los estáticos.

## Referencias

- `docs/rest-auth.md` — autenticación de la API.
- `docs/worker-availability.md` — estados y TTL de los workers.
- `docs/job-types.md` — tipos de job soportados.
- `docs/deployment.md` — matriz de puertos y red.

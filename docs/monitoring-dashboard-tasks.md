# Plan de implementación: dashboard operativo v0.2.0

Referencia: `docs/monitoring-dashboard-prd.md`. No ejecutar tests en esta etapa; la validación funcional y correcciones posteriores serán una tarea separada.

1. **Contrato y acceso de lectura.** Definir la superficie de consulta y eventos; añadir credencial de solo lectura al coordinador sin alterar la autorización de escritura existente. Evitar exponer datos sensibles.
2. **Datos operativos y salud.** Exponer información necesaria para el resumen, detalles, filtros y paginación por cursor; comprobar NATS, SQLite y almacenamiento de objetos con timeouts y sin efectos de escritura.
3. **Eventos SSE.** Publicar cambios conocidos por el coordinador, establecer recuperación coherente tras desconexiones y definir el tratamiento de eventos perdidos.
4. **Servicio dashboard.** Servir el frontend desde un servicio independiente en loopback, mantener la credencial del coordinador en el servidor, permitir exclusivamente consultas y retransmitir SSE con reconexión y estado obsoleto.
5. **Frontend Svelte.** Crear dashboard oscuro en inglés con resumen, alertas visuales, salud, workers y jobs; búsqueda, filtros, cursor, detalle, actualizaciones y estados de desconexión.
6. **Despliegue y documentación.** Integrar la distribución y configuración del servicio, credenciales y acceso SSH; documentar operación y limitaciones.
7. **Integración y revisión.** Revisar coherencia entre contratos, seguridad, configuración y criterios del PRD. No ejecutar tests; dejar identificadas las verificaciones para la tarea posterior.

Las tareas 1 a 3 establecen contratos para las tareas 4 y 5. La documentación y la integración se cierran una vez estén disponibles los componentes.

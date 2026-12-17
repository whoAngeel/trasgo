# PRD: Dashboard operativo de Trasgo

**Estado:** propuesta  
**Versión objetivo:** v0.2.0  
**Interfaz:** Svelte, inglés, tema oscuro, escritorio

## Problema y objetivo

El operador necesita conocer el estado del coordinador, sus dependencias, los workers y los jobs sin consultar manualmente varios endpoints. El dashboard debe facilitar la detección y el diagnóstico de problemas con información actualizada en tiempo real.

El usuario previsto es un administrador. La primera versión es de solo lectura: no crea ni modifica jobs, workers ni configuración. No incluye cuentas individuales, roles de usuario, alertas externas ni notificaciones del sistema.

## Acceso y arquitectura

- El dashboard es un servicio independiente que sirve el frontend Svelte y actúa como intermediario de solo lectura ante el coordinador. Se despliega y configura por separado.
- El servicio escucha exclusivamente en `127.0.0.1` del servidor. El operador accede desde el navegador de su equipo mediante un túnel SSH con reenvío de puerto. La publicación externa del coordinador no debe publicar el dashboard.
- La credencial para consultar al coordinador permanece en el servicio del dashboard; nunca se entrega al navegador. El acceso del dashboard al coordinador debe estar autorizado únicamente para lectura, incluso si se manipulan las solicitudes del navegador. La API actual utiliza un token con permisos de escritura, por lo que se requiere una capacidad de autorización de lectura separada.
- La versión incluye configuración y documentación para desplegar el servicio, configurar su credencial y abrir el túnel SSH. El dashboard identifica el entorno configurado y muestra la versión del coordinador cuando está disponible.

## Experiencia operativa

La pantalla inicial presenta un resumen del sistema y destaca problemas activos: desconexiones, fallos de jobs y dependencias degradadas o no disponibles. Las alertas son visuales dentro del dashboard; permanecen visibles mientras exista el problema, sin historial separado ni reconocimiento manual.

### Workers

La lista y el detalle muestran los campos operativos disponibles, incluidos identificador, estado efectivo, última comunicación y disponibilidad aplicada. Se distinguen los estados efectivos `idle`, `busy`, `paused` y `offline` de la disponibilidad aplicada. Los datos no disponibles o desactualizados se identifican explícitamente. Los estados que el coordinador mantiene solo en memoria pueden desaparecer tras un reinicio; se muestran como no disponibles hasta que vuelvan a reportarse.

### Jobs

La lista permite buscar por identificador y filtrar por estado y tipo. Se pagina por cursor y conserva los filtros al navegar y abrir un detalle. El detalle muestra los campos disponibles para diagnóstico: estado, progreso, último error, número de intentos y marcas de tiempo. No incluye historial detallado por intento ni visualización o descarga del resultado completo. Se utiliza el historial de jobs existente, sin agregar almacenamiento de métricas o eventos históricos.

El contenido de documentos, los parámetros completos de jobs y los secretos o credenciales se ocultan por defecto. Los errores y campos operativos visibles no deben exponer información sensible.

### Salud

Se muestra por separado si el coordinador responde y la salud de NATS, SQLite y el almacenamiento de objetos. Cada dependencia muestra su estado, momento de la última comprobación y una descripción breve y no sensible del error, cuando corresponda. Las comprobaciones deben ser de solo lectura y tener límites de tiempo; un timeout se muestra como no disponible y no bloquea el dashboard. La respuesta actual de `/health` solo confirma que el coordinador responde y no debe presentarse como salud de todas las dependencias.

## Actualización en tiempo real

- Se utilizará SSE para propagar cambios desde el coordinador hasta el dashboard y el navegador. Los cambios se reflejan en cuanto el coordinador los conoce; el estado de un worker depende de sus reportes y heartbeats.
- Los contadores y el detalle abierto se actualizan automáticamente. En listas paginadas por cursor, los cambios que puedan alterar sus filas o su orden generan un aviso para actualizar la página, sin mover filas inesperadamente. Los filtros activos se conservan.
- Si se pierde el túnel, el coordinador o el flujo de eventos, la interfaz informa de la desconexión y marca los últimos datos como desactualizados. El servicio sigue disponible cuando sea posible y reintenta automáticamente.
- Tras una interrupción, se recupera una instantánea completa y se restablece el flujo antes de considerar vigentes los datos, evitando perder cambios durante la recuperación. Debe existir actualización manual.

## Criterios de aceptación

1. El operador abre el dashboard en su navegador mediante un túnel SSH; el puerto del dashboard no escucha en interfaces de red externas.
2. El dashboard muestra el resumen operativo, las listas y los detalles de workers y jobs, con los filtros, búsqueda y paginación por cursor acordados.
3. Los cambios conocidos por el coordinador llegan mediante SSE; las listas paginadas avisan de cambios sin reordenarse inesperadamente.
4. Una desconexión es visible, los datos anteriores se identifican como desactualizados y la recuperación restablece una instantánea y un flujo coherentes.
5. La salud distingue al coordinador de cada dependencia y representa fallos, timeouts y datos no disponibles sin exponer secretos.
6. El navegador no recibe la credencial del coordinador y el servicio solo tiene autorización de lectura. Ninguna función del dashboard permite operaciones de escritura.
7. La interfaz está en inglés, usa tema oscuro y está diseñada para escritorio. Muestra entorno y versión cuando están disponibles.
8. Se entregan la configuración y la documentación de despliegue, credenciales y túnel SSH.

## Desarrollo y validación

Durante esta etapa no se ejecutarán tests. No se centrará el desarrollo en agregar pruebas; se considerarán únicamente cuando sean relevantes. La ejecución de pruebas y la corrección del monitor se realizarán en una tarea posterior independiente.

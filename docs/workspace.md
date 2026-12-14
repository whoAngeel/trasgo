# Espacio de trabajo OCR

El worker usa un directorio privado (`WORKER_OCR_WORK_DIR`, por defecto
`os.TempDir()/trasgo-ocr`) para descargar documentos y ejecutar OCR. Al
arrancar con OCR configurado, `internal/workspace` valida el directorio, lo
crea o comprueba con permisos `0700`, adquiere el bloqueo del espacio de
trabajo y, solo después, elimina los directorios de ejecución abandonados por
una muerte abrupta. No hay limpieza periódica. Un worker sin OCR configurado no
crea el directorio ni toma el bloqueo.

## Bloqueo

El bloqueo es el archivo `.worker.lock` dentro del espacio de trabajo, tomado
con `flock(LOCK_EX|LOCK_NB)` en Linux. Si otro worker ya lo mantiene, el
arranque falla con un error que indica `another worker holds <dir>/.worker.lock`.
El archivo nunca se elimina ni se trunca y su descriptor no se hereda por los
subprocesos de Python (`O_CLOEXEC`).

## Directorios rechazados

Se rechazan las rutas relativas o sin normalizar, la raíz `/`, los directorios
compartidos (`os.TempDir()`, `/tmp`, `/var/tmp`, `/dev/shm`), el home del
usuario y cualquier directorio con el bit sticky activado. Tampoco se admiten
rutas con symlinks en algún componente, ni un destino que no sea un directorio
real propiedad del usuario actual.

## Convención de nombres

Cada ejecución crea un subdirectorio `trasgo-job-<dígitos>` con
`os.MkdirTemp`. Al arrancar solo se eliminan los directorios reales que
cumplen `^trasgo-job-[0-9]+$`. Se conservan y registran por nombre el resto de
entradas: archivos y directorios desconocidos, `.worker.lock` y symlinks aunque
se llamen como un directorio de ejecución.

## Restos legacy

Los directorios de la etapa 9.6.5c se llaman `ocr-job-<dígitos>`. No se
eliminan automáticamente porque ese prefijo es demasiado genérico; se registra
un aviso `legacy workspace entry kept, remove manually` y deben borrarse a
mano.

## Plataforma y limitaciones

El bloqueo solo está implementado en Linux; en otros sistemas un worker con OCR
configurado falla al arrancar con `workspace locking is only implemented on
linux`. `flock` es asesor y solo es fiable en sistemas de archivos locales (no
en NFS ni en sistemas de archivos en red). Si el worker recibe `SIGKILL`, el
kernel libera el bloqueo automáticamente al terminar el proceso, de modo que el
siguiente arranque puede recuperar el directorio.

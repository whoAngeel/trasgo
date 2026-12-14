# Espacio de trabajo OCR

El worker usa un directorio privado (`WORKER_OCR_WORK_DIR`, por defecto
`os.TempDir()/trasgo-ocr`) para descargar documentos y ejecutar OCR. Al
arrancar con OCR configurado, `internal/workspace` valida el directorio, lo
crea si no existe, comprueba el marcador, adquiere el bloqueo del espacio de
trabajo y, solo bajo el bloqueo, inicializa el marcador, fija los permisos
`0700` y elimina los directorios de ejecución abandonados por una muerte
abrupta. No hay limpieza periódica. Un worker sin OCR configurado no
crea el directorio ni toma el bloqueo.

## Marcador

Un directorio solo se usa como espacio de trabajo si contiene el archivo
regular `.trasgo-workspace` con el contenido exacto
`trasgo-ocr-workspace v1` (identidad y versión, seguido de un salto de línea).

- Un directorio nuevo, o vacío (se ignora un `.worker.lock` existente), se
  inicializa automáticamente: el marcador se escribe con un archivo temporal y
  un `rename`, bajo el bloqueo.
- Un directorio existente no vacío sin marcador se rechaza con
  `directory is not a trasgo workspace`, sin crear el archivo de bloqueo, sin
  cambiar permisos y sin eliminar contenido.
- Un marcador con otro contenido, o que no sea un archivo regular (por
  ejemplo un symlink), también se rechaza.

El marcador se comprueba antes de crear el bloqueo (solo lectura) y otra vez
después de adquirirlo, de modo que la inicialización y la limpieza ocurren con
exclusión mutua.

### Migración manual de un espacio de trabajo anterior

Un directorio usado por una versión sin marcador (etapas 9.6.5c y 9.6.6b
inicial) que no esté vacío se rechaza. Con el worker detenido:

1. Revisar el contenido del directorio y borrar los restos (`ocr-job-*`,
   `trasgo-job-*` u otros) que se quieran descartar.
2. Si queda vacío (o solo con `.worker.lock`), el siguiente arranque lo
   inicializa.
3. Si se quiere conservar contenido, crear el marcador a mano:
   `printf 'trasgo-ocr-workspace v1\n' > <dir>/.trasgo-workspace` y
   `chmod 600 <dir>/.trasgo-workspace`. A partir de ese momento el worker
   limpia los `trasgo-job-*` al arrancar y conserva el resto.

Alternativa: apuntar `WORKER_OCR_WORK_DIR` a un directorio nuevo.

## Bloqueo

El bloqueo es el archivo `.worker.lock` dentro del espacio de trabajo, tomado
con `flock(LOCK_EX|LOCK_NB)` en Linux. Si otro worker ya lo mantiene, el
arranque falla con un error que indica `another worker holds <dir>/.worker.lock`.
El archivo nunca se elimina ni se trunca y su descriptor no se hereda por los
subprocesos de Python (`O_CLOEXEC`). Se abre con `O_NOFOLLOW` y debe ser un
archivo regular: un symlink u otro tipo de archivo en su lugar se rechaza.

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
entradas: archivos y directorios desconocidos, `.worker.lock`,
`.trasgo-workspace` y symlinks aunque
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
siguiente arranque puede recuperar el directorio. Si el proceso muere justo
mientras escribe el marcador, puede quedar un `.trasgo-workspace.tmp-*`; el
directorio deja de estar vacío y se rechaza hasta borrarlo a mano.

// Package jstore guarda datos binarios por id denso sin cargar nada que crezca con los ids en memoria (F-64).
//
// # API
//
// Open(Options) abre el store como un nodo de escritura. Put(data) → id, Set(id, data), Remove(id) y Restore(id)
// escriben; Get(id, n, status) y Read(offset, rows, stop) leen; Compact(backup) y Recover() son mantenimiento exclusivo
// y a demanda. Put y Set reciben any: []byte (o json.RawMessage) tal cual, string como texto, nil vacío y cualquier
// otro valor (et.Json, un struct) como JSON. Put, Set y Remove son ciegas (no leen antes de escribir); Restore lee la
// entrada del id para no restaurar algo que Compact(false) ya descartó.
//
// # Archivos del paquete
//
//	catalog.go      la API pública (envolturas delgadas)
//	store.go        Options, el struct Store y sus candados, Open (relectura del segmento y bloques), checkpoint y Close
//	write.go        Put, Set, Remove y Restore, ids por bloque, anexar, fsync de grupo y la cola de cambios sobre refs
//	read.go         Get y Read
//	maintenance.go  Compact y Recover
//	refs.go         el formato de refs
//	format.go       los demás formatos en disco: el registro y el encabezado de archivo, el NodeState y states
//	files.go        nombres, recorrido y caché de segmentos y backups
//	lock_*.go       flock (unix) y su versión vacía
//	msg.go          los errores
//
// Pruebas: store_test.go (helpers y una prueba por tema; TestGroupCommitBench solo con JSTORE_BENCH=1) y refs_test.go.
//
// # Archivos y directorios
//
// El store recibe tres directorios, que pueden ser el mismo: el de refs (refs, states, node-<nn>, store.lock), el de
// los segmentos (segment-<nn>-<NNNNNN>) y el del backup (backup-<nn>-<NNNNNN>).
//
//	refs                   el índice: páginas de 16 KB (encabezado de 16 B + 682 entradas de 24 B); se puede rehacer
//	states                 el catálogo de bloques: encabezado de 32 B («JSTA», id del store) + 16 B por bloque
//	node-<nn>              el NodeState del nodo: dos copias de 64 B por turnos
//	segment-<nn>-<NNNNNN>  las operaciones del nodo (registros y marcas): su WAL y la fuente de verdad
//	backup-<nn>-<NNNNNN>   los eliminados que copió Compact(true)
//	store.lock             flock compartido de cada nodo abierto; Compact y Recover lo piden exclusivo
//
// # Entrada de refs (24 B, big-endian)
//
// El id i está en (i / 682) × 16384 + 16 + (i % 682) × 24:
//
//	byte  0  Version (4)  la del store con que se escribió el registro
//	byte  4  Segment (4)  n del archivo
//	byte  8  Offset  (4)  inicio del registro en el archivo
//	byte 12  Length  (4)  largo de los datos
//	byte 16  CRC     (4)  CRC-32C de los datos
//	byte 20  Node    (2)  nodo que escribió el registro
//	byte 22  Status  (1)  0 activo, -1 eliminado (Remove y Restore escriben solo este byte)
//	byte 23  File    (1)  0 hueco (el id no existe), 1 segment-<Node>-<Segment>, 2 backup-<Node>-<Segment>
//
// # Bloques y nodos
//
// Los ids se reparten en bloques de BlockSize (102.300 = 150 páginas de refs, ningún bloque comparte página); cada
// bloque es de un solo nodo y se registra en states con un flock y un fsync. Al 90 % del bloque el nodo pide el
// siguiente en segundo plano. Solo el dueño de un bloque escribe sus ids (otro nodo recibe ErrNotOwner). Los nodos
// corren en una misma máquina y comparten los directorios; cada uno toma su node-<nn> con un flock exclusivo.
//
// # Escritura: el segmento es el WAL
//
// Cada operación se anexa al segmento activo del nodo (registro de 40 B + datos, ver format.go) con el próximo LSN
// del nodo: con mu solo se copia a un búfer en memoria, sin syscall. El primero que espera es el líder: sin mu ni
// syncMu escribe el búfer con un pwrite y hace un fsync que cubre a todos los que anexaron antes (group commit);
// mientras dura, los demás siguen anexando al búfer, y al terminar despierta a todos los que cubrió. Un búfer de más
// de 1 MB (pendMax) se escribe sin esperar al fsync. Recién después del fsync su cambio entra a la cola en memoria y se
// confirma. La cola se ejecuta en lote sobre refs, ordenada por id
// (un pwrite por tramo de hasta WritePage, 1 B por cambio de Status), sin fsync: al llegar a QueueMax y en cada
// checkpoint, que además hace fsync de refs y states y guarda en el NodeState Applied (hasta dónde del segmento refs
// es durable). Open relee el segmento desde Applied y corta su cola rota. Un registro siempre está antes que su Ref:
// un Ref nunca apunta a algo que no existe y la recuperación solo rehace.
//
// # Lectura
//
// Get lee con un pread las entradas de los n ids, les aplica la cola y lee cada registro donde dice su Ref,
// verificando su encabezado, su id y su CRC. Read recorre los activos en orden de id desde el id 0: offset es una
// posición (0 = el primer registro activo) y los saltados solo se cuentan en refs, sin leer sus datos; cuesta leer las
// entradas de los ids anteriores, no sus registros. Durante una escritura se ve la versión anterior. Lo que escribe otro
// nodo se ve cuando su cola llega a refs.
//
// # Compact y Recover
//
// Compact(backup) sella el segmento activo y copia a segmentos nuevos solo lo vigente de cada id (con un LSN nuevo);
// trae del backup los restaurados; con backup copia los eliminados al backup, sin backup deja su entrada como hueco
// (los ids no se reasignan y el backup no se toca). Cada copia es durable antes que su Ref y el Ref antes de borrar el
// segmento viejo. Recover vacía refs y lo rehace leyendo todos los segmentos y backups: por id gana el LSN mayor (un
// temporal de 16 B por id guarda el del último registro de datos y el de la última marca de Status); también rehace
// states y los NodeState.
package jstore

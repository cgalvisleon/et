package main

/*
#include <libproc.h>
#include <sys/resource.h>
#include <unistd.h>

static long long diskWritten(void) {
	struct rusage_info_v2 ri;
	if (proc_pid_rusage(getpid(), RUSAGE_INFO_V2, (rusage_info_t *)&ri) != 0) return -1;
	return (long long)ri.ri_diskio_byteswritten;
}
*/
import "C"

/**
* diskWritten da los bytes que este proceso escribió al disco (proc_pid_rusage, ri_diskio_byteswritten): lo que de
* verdad llegó al dispositivo, no lo que quedó en la caché del SO sin escribir.
* @return int64: bytes; -1 si no se pudo leer
**/
func diskWritten() int64 { return int64(C.diskWritten()) }

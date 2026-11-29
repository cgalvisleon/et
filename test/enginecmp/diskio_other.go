//go:build !darwin

package main

import (
	"os"
	"strconv"
	"strings"
)

/**
* diskWritten da los bytes que este proceso escribió al disco (write_bytes de /proc/self/io en Linux).
* @return int64: bytes; -1 si no se pudo leer
**/
func diskWritten() int64 {
	data, err := os.ReadFile("/proc/self/io")
	if err != nil {
		return -1
	}
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "write_bytes:"); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
			if err == nil {
				return n
			}
		}
	}
	return -1
}

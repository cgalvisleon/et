//go:build !unix

package jstore

// diskSize: fuera de unix no se sabe cuánto ocupan los huecos.
func diskSize(string) int64 {
	return -1
}

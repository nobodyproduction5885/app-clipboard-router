//go:build windows && amd64

package win

import "unsafe"

// Compile-time ABI size assertions for the x64 Windows delivery.
var _ [112 - unsafe.Sizeof(startInfoEx{})]byte
var _ [unsafe.Sizeof(startInfoEx{}) - 112]byte
var _ [144 - unsafe.Sizeof(extendedJobLimit{})]byte
var _ [unsafe.Sizeof(extendedJobLimit{}) - 144]byte
var _ [16 - unsafe.Sizeof(blob{})]byte
var _ [unsafe.Sizeof(blob{}) - 16]byte

//go:build windows && amd64

package ui

import "unsafe"

var _ [48 - unsafe.Sizeof(message{})]byte
var _ [unsafe.Sizeof(message{}) - 48]byte
var _ [80 - unsafe.Sizeof(windowClass{})]byte
var _ [unsafe.Sizeof(windowClass{}) - 80]byte
var _ [976 - unsafe.Sizeof(notifyIcon{})]byte
var _ [unsafe.Sizeof(notifyIcon{}) - 976]byte
var _ [152 - unsafe.Sizeof(openFileName{})]byte
var _ [unsafe.Sizeof(openFileName{}) - 152]byte
var _ [64 - unsafe.Sizeof(browseInfo{})]byte
var _ [unsafe.Sizeof(browseInfo{}) - 64]byte
var _ [28 - unsafe.Sizeof(scrollInfo{})]byte
var _ [unsafe.Sizeof(scrollInfo{}) - 28]byte

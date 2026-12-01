//go:build windows

package config

import (
	"bytes"
	"unsafe"

	"golang.org/x/sys/windows"
)

func protectSiteLogins(data []byte) ([]byte, error)   { return transformSiteLogins(data, true) }
func unprotectSiteLogins(data []byte) ([]byte, error) { return transformSiteLogins(data, false) }

func transformSiteLogins(data []byte, encrypt bool) ([]byte, error) {
	in := windows.DataBlob{Size: uint32(len(data)), Data: unsafe.SliceData(data)}
	var out windows.DataBlob
	var err error
	const noPrompt = 1
	if encrypt {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, noPrompt, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, noPrompt, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	raw := unsafe.Slice(out.Data, out.Size)
	defer clear(raw)
	return bytes.Clone(raw), nil
}

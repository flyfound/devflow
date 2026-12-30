package main

// platform_crypto_windows.go —— r27：Windows DPAPI 封装（key 本机加密落盘）
// CryptProtectData 是 Windows 用户级加密：只有同一台机器、同一个用户账户能解开。

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	crypt32           = syscall.NewLazyDLL("crypt32.dll")
	procProtectData   = crypt32.NewProc("CryptProtectData")
	procUnprotectData = crypt32.NewProc("CryptUnprotectData")
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	procLocalFree     = kernel32.NewProc("LocalFree")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

const cryptprotectUIForbidden = 0x1

func dpapiProtect(plain []byte) (string, error) {
	if len(plain) == 0 {
		return "", fmt.Errorf("空输入")
	}
	in := dataBlob{cbData: uint32(len(plain)), pbData: &plain[0]}
	var out dataBlob
	r1, _, err := procProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, // 描述符
		0, // entropy
		0, // reserved
		0, // prompt
		uintptr(cryptprotectUIForbidden),
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return "", fmt.Errorf("CryptProtectData: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	b := make([]byte, out.cbData)
	copy(b, unsafe.Slice(out.pbData, out.cbData))
	return string(encodeBase64(b)), nil
}

func dpapiUnprotect(enc string) ([]byte, error) {
	raw, err := decodeBase64(enc)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("空密文")
	}
	in := dataBlob{cbData: uint32(len(raw)), pbData: &raw[0]}
	var out dataBlob
	r1, _, err := procUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, // 描述符出参
		0, // entropy
		0, // reserved
		0, // prompt
		uintptr(cryptprotectUIForbidden),
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("CryptUnprotectData: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	b := make([]byte, out.cbData)
	copy(b, unsafe.Slice(out.pbData, out.cbData))
	return b, nil
}

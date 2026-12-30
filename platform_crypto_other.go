//go:build !windows

package main

// platform_crypto_other.go —— 非 Windows：无 DPAPI，0600 权限明文存（本机单用户可读）

import "fmt"

func dpapiProtect(plain []byte) (string, error) {
	return encodeBase64(plain), nil
}

func dpapiUnprotect(enc string) ([]byte, error) {
	b, err := decodeBase64(enc)
	if err != nil {
		return nil, fmt.Errorf("解密失败: %v", err)
	}
	return b, nil
}

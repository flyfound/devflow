//go:build windows

// console_windows.go —— Windows 下把控制台输出码表切到 UTF-8，
// 让中文输出在任何默认 GBK 的 cmd 里都不乱码（不依赖 bat 里的 chcp，规避其字节偏移 bug）

package main

import "syscall"

func init() {
	if k32, err := syscall.LoadLibrary("kernel32.dll"); err == nil {
		if p, err := syscall.GetProcAddress(k32, "SetConsoleOutputCP"); err == nil {
			_, _, _ = syscall.SyscallN(p, uintptr(65001))
		}
	}
}

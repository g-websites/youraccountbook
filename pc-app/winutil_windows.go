//go:build windows

package main

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32DLL          = windows.NewLazySystemDLL("user32.dll")
	procGetSystemMet   = user32DLL.NewProc("GetSystemMetrics")
	procMessageBoxW    = user32DLL.NewProc("MessageBoxW")
)

// getScreenSize 返回主屏分辨率（SM_CXSCREEN / SM_CYSCREEN）。
func getScreenSize() (int, int) {
	w, _, _ := procGetSystemMet.Call(0)
	h, _, _ := procGetSystemMet.Call(1)
	if int32(w) <= 0 || int32(h) <= 0 {
		return 1280, 800
	}
	return int(int32(w)), int(int32(h))
}

// showErrorBox 启动失败时弹窗提示（双击 exe 无控制台可见）。
func showErrorBox(text string) {
	title, _ := syscall.UTF16PtrFromString("只为你记账")
	content, _ := syscall.UTF16PtrFromString(text)
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(content)), uintptr(unsafe.Pointer(title)), 0x10)
}
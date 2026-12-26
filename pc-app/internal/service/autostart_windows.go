//go:build windows

package service

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	autostartRegKey    = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartValueName = "ZhiWeiNiJiZhang" // 只为你记账
)

func autostartTarget() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return `"` + exe + `"`
}

// GetAutostart 检查注册表启动项是否指向当前程序（对应 1.0 get_autostart）。
func GetAutostart() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, autostartRegKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	value, _, err := k.GetStringValue(autostartValueName)
	if err != nil {
		return false
	}
	target := autostartTarget()
	return value != "" && target != "" && strings.Contains(value, target)
}

// SetAutostart 写入/删除开机自启动注册表项（HKCU，无需管理员权限）。
func SetAutostart(enabled bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, autostartRegKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if enabled {
		return k.SetStringValue(autostartValueName, autostartTarget())
	}
	if err := k.DeleteValue(autostartValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

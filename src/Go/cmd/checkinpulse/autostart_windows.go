//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	defaultRunKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	defaultRunName    = "CheckinPulse"
)

// RegistryAutoStart 使用当前用户 HKCU\...\Run 注册表管理开机自启动（免管理员权限）。
type RegistryAutoStart struct {
	KeyPath string
	Name    string
	ExePath string
}

func NewRegistryAutoStart() *RegistryAutoStart {
	exe, _ := os.Executable()
	return &RegistryAutoStart{
		KeyPath: defaultRunKeyPath,
		Name:    defaultRunName,
		ExePath: exe,
	}
}

func (r *RegistryAutoStart) commandValue() (string, error) {
	exe := strings.TrimSpace(r.ExePath)
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf(`"%s" --minimized`, exe), nil
}

func (r *RegistryAutoStart) IsEnabled() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, r.KeyPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer k.Close()
	val, _, err := k.GetStringValue(r.Name)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(val) != "", nil
}

func (r *RegistryAutoStart) SetEnabled(enabled bool) error {
	if enabled {
		cmd, err := r.commandValue()
		if err != nil {
			return err
		}
		k, _, err := registry.CreateKey(registry.CURRENT_USER, r.KeyPath, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		return k.SetStringValue(r.Name, cmd)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, r.KeyPath, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(r.Name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

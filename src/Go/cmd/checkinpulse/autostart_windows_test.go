//go:build windows

package main

import (
	"fmt"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestRegistryAutoStartRoundTrip(t *testing.T) {
	testKey := fmt.Sprintf(`Software\CheckinPulseTest_%d`, time.Now().UnixNano())
	defer func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, testKey)
	}()

	mgr := &RegistryAutoStart{
		KeyPath: testKey,
		Name:    "CheckinPulse",
		ExePath: `C:\Apps\CheckinPulse.exe`,
	}

	ok, err := mgr.IsEnabled()
	if err != nil || ok {
		t.Fatalf("初始状态应为未启用: ok=%v err=%v", ok, err)
	}
	if err := mgr.SetEnabled(true); err != nil {
		t.Fatalf("开启自启失败: %v", err)
	}
	ok, err = mgr.IsEnabled()
	if err != nil || !ok {
		t.Fatalf("开启后应为已启用: ok=%v err=%v", ok, err)
	}
	if err := mgr.SetEnabled(false); err != nil {
		t.Fatalf("关闭自启失败: %v", err)
	}
	ok, err = mgr.IsEnabled()
	if err != nil || ok {
		t.Fatalf("关闭后应为未启用: ok=%v err=%v", ok, err)
	}
}

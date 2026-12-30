//go:build !windows

package core

import "errors"

// ProtectDPAPI 非 Windows 平台占位实现。
func ProtectDPAPI(plain []byte) ([]byte, error) {
	return nil, errors.New("DPAPI 仅支持 Windows 平台")
}

// UnprotectDPAPI 非 Windows 平台占位实现。
func UnprotectDPAPI(cipher []byte) ([]byte, error) {
	return nil, errors.New("DPAPI 仅支持 Windows 平台")
}

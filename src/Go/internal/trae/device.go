package trae

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

const missingDevice = "未找到该账号的 Trae 设备号。请在本机 Trae 客户端登录该账号后重试，或在账号管理中填写 15～16 位数字设备号"

// OAuth 的临时 device_id 不能代替签到设备号。仅在同一用户的客户端
// 记录中找到唯一有效设备时才自动补全，避免跨账号或跨设备误用。
func resolveDeviceID(uid, candidate string) string {
	if ValidateDeviceID(candidate) {
		return candidate
	}
	root := os.Getenv("APPDATA")
	if uid == "" || root == "" {
		return ""
	}
	var found string
	for _, app := range []string{"TRAE SOLO CN", "Trae CN"} {
		dir := filepath.Join(root, app, "logs")
		entries, _ := os.ReadDir(dir)
		for i, remaining := len(entries)-1, 12; i >= 0 && remaining > 0; i-- {
			entry := entries[i]
			if !entry.IsDir() || len(entry.Name()) != len("20060102T150405") {
				continue
			}
			remaining--
			f, err := os.Open(filepath.Join(dir, entry.Name(), "alog.log"))
			if err != nil {
				continue
			}
			scanner := bufio.NewScanner(io.LimitReader(f, 1<<20))
			for scanner.Scan() {
				line := scanner.Bytes()
				pos := bytes.IndexByte(line, '{')
				if pos < 0 {
					continue
				}
				var row struct {
					UserID   string
					DeviceID string
				}
				if json.Unmarshal(line[pos:], &row) != nil || row.UserID != uid || !ValidateDeviceID(row.DeviceID) {
					continue
				}
				if found != "" && found != row.DeviceID {
					f.Close()
					return ""
				}
				found = row.DeviceID
			}
			f.Close()
		}
	}
	return found
}

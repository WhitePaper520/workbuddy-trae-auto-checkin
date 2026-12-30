//go:build windows

package main

import (
	"fmt"

	"checkinpulse/internal/core"
	"git.sr.ht/~jackmordaunt/go-toast/v2"
)

// WindowsNotifier 优先发送 Windows Toast 通知，失败时自动降级到系统托盘气泡。
type WindowsNotifier struct {
	tray *Tray
}

func NewWindowsNotifier(tray *Tray) *WindowsNotifier {
	return &WindowsNotifier{tray: tray}
}

func (n *WindowsNotifier) push(title, message string, warning bool) {
	note := toast.Notification{
		AppID: "CheckinPulse",
		Title: title,
		Body:  message,
	}
	if err := note.Push(); err != nil && n.tray != nil {
		_ = n.tray.ShowBalloon(title, message, warning)
	}
}

func (n *WindowsNotifier) NotifySummary(s core.RunSummary) {
	title := "CheckinPulse 签到完成"
	msg := fmt.Sprintf("共 %d 个账号：成功 %d / 已签 %d / 失效 %d / 失败 %d",
		s.Total, s.OK, s.Already, s.AuthExpired, s.Failed)
	warning := s.Failed > 0 || s.AuthExpired > 0
	if warning {
		title = "CheckinPulse 签到存在异常"
	}
	n.push(title, msg, warning)
}

func (n *WindowsNotifier) NotifyAuthAlert(acc core.Account, reason string) {
	title := fmt.Sprintf("授权已失效 · %s", acc.Label)
	msg := reason
	if msg == "" {
		msg = "请打开 CheckinPulse 重新授权登录"
	}
	n.push(title, msg, true)
}

func (n *WindowsNotifier) NotifyInfo(title, message string) {
	n.push(title, message, false)
}

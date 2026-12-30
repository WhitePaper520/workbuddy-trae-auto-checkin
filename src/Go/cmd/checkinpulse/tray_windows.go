//go:build windows

package main

import (
	"errors"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	win "golang.org/x/sys/windows"
)

const (
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmContextMenu   = 0x007B
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmApp           = 0x8000
	wmTrayCallback  = wmApp + 1

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo    = 0x00000001
	niifWarning = 0x00000002

	imageIcon      = 1
	lrDefaultSize  = 0x00000040
	lrShared       = 0x00008000
	idiApplication = 32512

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmLeftAlign   = 0x0000
	tpmBottomAlign = 0x0020
	tpmRightButton = 0x0002
	tpmNonotify    = 0x0080
	tpmReturnCmd   = 0x0100

	menuCmdShow       = 1001
	menuCmdCheckinAll = 1002
	menuCmdOpenData   = 1003
	menuCmdQuit       = 1004

	trayClassName = "CheckinPulseTrayWnd"
)

var (
	user32DLL  = win.NewLazySystemDLL("user32.dll")
	shell32DLL = win.NewLazySystemDLL("shell32.dll")
	kernel32   = win.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW       = user32DLL.NewProc("RegisterClassExW")
	procCreateWindowExW        = user32DLL.NewProc("CreateWindowExW")
	procDestroyWindow          = user32DLL.NewProc("DestroyWindow")
	procDefWindowProcW         = user32DLL.NewProc("DefWindowProcW")
	procGetMessageW            = user32DLL.NewProc("GetMessageW")
	procTranslateMessage       = user32DLL.NewProc("TranslateMessage")
	procDispatchMessageW       = user32DLL.NewProc("DispatchMessageW")
	procPostQuitMessage        = user32DLL.NewProc("PostQuitMessage")
	procPostMessageW           = user32DLL.NewProc("PostMessageW")
	procRegisterWindowMessageW = user32DLL.NewProc("RegisterWindowMessageW")
	procLoadImageW             = user32DLL.NewProc("LoadImageW")
	procLoadIconW              = user32DLL.NewProc("LoadIconW")
	procCreatePopupMenu        = user32DLL.NewProc("CreatePopupMenu")
	procAppendMenuW            = user32DLL.NewProc("AppendMenuW")
	procTrackPopupMenu         = user32DLL.NewProc("TrackPopupMenu")
	procDestroyMenu            = user32DLL.NewProc("DestroyMenu")
	procGetCursorPos           = user32DLL.NewProc("GetCursorPos")
	procSetForegroundWindow    = user32DLL.NewProc("SetForegroundWindow")

	procShellNotifyIconW = shell32DLL.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")

	trayRegisterOnce sync.Once
	trayRegisterErr  error
	trayMsgTaskbar   uint32
	trayMapMu        sync.Mutex
	trayByHWND       = map[win.Handle]*Tray{}
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     win.Handle
	hIcon         win.Handle
	hCursor       win.Handle
	hbrBackground win.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       win.Handle
}

type point struct {
	x int32
	y int32
}

type msg struct {
	hwnd    win.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

// NOTIFYICONDATAW matches Windows x64 ABI (976 bytes).
type notifyIconDataW struct {
	cbSize           uint32
	hWnd             win.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            win.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uTimeoutVersion  uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         win.GUID
	hBalloonIcon     win.Handle
}

// TrayCallbacks 定义系统托盘触发的回调操作。
type TrayCallbacks struct {
	OnShow       func()
	OnCheckinAll func()
	OnOpenData   func()
	OnQuit       func()
}

// Tray 封装纯 Go Win32 Shell_NotifyIconW 系统托盘与气泡通知兜底。
type Tray struct {
	mu      sync.Mutex
	active  bool
	hwnd    win.Handle
	done    chan struct{}
	tooltip string
	cb      TrayCallbacks
	nid     notifyIconDataW
}

func NewTray(tooltip string, cb TrayCallbacks) *Tray {
	if tooltip == "" {
		tooltip = "CheckinPulse"
	}
	return &Tray{tooltip: tooltip, cb: cb}
}

func (t *Tray) SetEnabled(enabled bool) {
	t.mu.Lock()
	if enabled == t.active {
		t.mu.Unlock()
		return
	}
	if enabled {
		t.active = true
		done := make(chan struct{})
		ready := make(chan struct{})
		t.done = done
		t.mu.Unlock()
		go t.runLoop(ready, done)
		<-ready
		return
	}
	hwnd := t.hwnd
	done := t.done
	t.active = false
	t.hwnd = 0
	t.done = nil
	t.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
	}
	if done != nil {
		<-done
	}
}

func (t *Tray) Close() {
	t.SetEnabled(false)
}

func copyUTF16Truncate(dst []uint16, s string) {
	for i := range dst {
		dst[i] = 0
	}
	if len(dst) <= 1 {
		return
	}
	u16, err := win.UTF16FromString(s)
	if err != nil {
		return
	}
	n := len(u16)
	if n > len(dst) {
		n = len(dst) - 1
	}
	copy(dst[:n], u16[:n])
}

// ShowBalloon 使用系统托盘气泡通知作为 Toast 失败时的兜底。
func (t *Tray) ShowBalloon(title, message string, warning bool) error {
	t.mu.Lock()
	nid := t.nid
	active := t.active
	t.mu.Unlock()
	if !active || nid.hWnd == 0 {
		return errors.New("系统托盘未激活")
	}
	nid.uFlags = nifInfo
	copyUTF16Truncate(nid.szInfoTitle[:], title)
	copyUTF16Truncate(nid.szInfo[:], message)
	if warning {
		nid.dwInfoFlags = niifWarning
	} else {
		nid.dwInfoFlags = niifInfo
	}
	r, _, callErr := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	if r == 0 {
		return callErr
	}
	return nil
}

func ensureTrayClass(hInst win.Handle) error {
	trayRegisterOnce.Do(func() {
		tbName, err := win.UTF16PtrFromString("TaskbarCreated")
		if err == nil {
			r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(tbName)))
			trayMsgTaskbar = uint32(r)
		}
		clsName, err := win.UTF16PtrFromString(trayClassName)
		if err != nil {
			trayRegisterErr = err
			return
		}
		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   syscall.NewCallback(trayWndProc),
			hInstance:     hInst,
			lpszClassName: clsName,
		}
		atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			trayRegisterErr = callErr
		}
	})
	return trayRegisterErr
}

func loadTrayIcon(hInst win.Handle) win.Handle {
	h, _, _ := procLoadImageW.Call(uintptr(hInst), 3, imageIcon, 0, 0, lrDefaultSize|lrShared)
	if h != 0 {
		return win.Handle(h)
	}
	h, _, _ = procLoadIconW.Call(0, idiApplication)
	return win.Handle(h)
}

func (t *Tray) addIcon() {
	t.mu.Lock()
	nid := t.nid
	t.mu.Unlock()
	if nid.hWnd != 0 {
		procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	}
}

func (t *Tray) deleteIcon() {
	t.mu.Lock()
	nid := t.nid
	t.mu.Unlock()
	if nid.hWnd != 0 {
		procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	}
}

func (t *Tray) showContextMenu(hwnd win.Handle) {
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(uintptr(hwnd))

	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	showText, _ := win.UTF16PtrFromString("显示主窗口")
	checkinText, _ := win.UTF16PtrFromString("立即全部签到")
	openText, _ := win.UTF16PtrFromString("打开数据目录")
	quitText, _ := win.UTF16PtrFromString("退出 CheckinPulse")

	procAppendMenuW.Call(hMenu, mfString, menuCmdShow, uintptr(unsafe.Pointer(showText)))
	procAppendMenuW.Call(hMenu, mfString, menuCmdCheckinAll, uintptr(unsafe.Pointer(checkinText)))
	procAppendMenuW.Call(hMenu, mfString, menuCmdOpenData, uintptr(unsafe.Pointer(openText)))
	procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	procAppendMenuW.Call(hMenu, mfString, menuCmdQuit, uintptr(unsafe.Pointer(quitText)))

	cmd, _, _ := procTrackPopupMenu.Call(
		hMenu,
		tpmLeftAlign|tpmBottomAlign|tpmRightButton|tpmReturnCmd|tpmNonotify,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		uintptr(hwnd),
		0,
	)
	procPostMessageW.Call(uintptr(hwnd), wmNull, 0, 0)

	switch cmd {
	case menuCmdShow:
		if t.cb.OnShow != nil {
			go t.cb.OnShow()
		}
	case menuCmdCheckinAll:
		if t.cb.OnCheckinAll != nil {
			go t.cb.OnCheckinAll()
		}
	case menuCmdOpenData:
		if t.cb.OnOpenData != nil {
			go t.cb.OnOpenData()
		}
	case menuCmdQuit:
		if t.cb.OnQuit != nil {
			go t.cb.OnQuit()
		}
	}
}

func trayWndProc(hwnd win.Handle, message uint32, wParam, lParam uintptr) uintptr {
	trayMapMu.Lock()
	t := trayByHWND[hwnd]
	trayMapMu.Unlock()

	if t != nil {
		if trayMsgTaskbar != 0 && message == trayMsgTaskbar {
			t.addIcon()
			return 0
		}
		switch message {
		case wmTrayCallback:
			switch uint32(lParam & 0xffff) {
			case wmLButtonUp, wmLButtonDblClk:
				if t.cb.OnShow != nil {
					go t.cb.OnShow()
				}
				return 0
			case wmRButtonUp, wmContextMenu:
				t.showContextMenu(hwnd)
				return 0
			}
		case wmClose:
			t.deleteIcon()
			procDestroyWindow.Call(uintptr(hwnd))
			return 0
		case wmDestroy:
			trayMapMu.Lock()
			delete(trayByHWND, hwnd)
			trayMapMu.Unlock()
			procPostQuitMessage.Call(0)
			return 0
		}
	}
	ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	return ret
}

func (t *Tray) runLoop(ready, done chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(done)

	hInstRaw, _, _ := procGetModuleHandleW.Call(0)
	hInst := win.Handle(hInstRaw)
	if err := ensureTrayClass(hInst); err != nil {
		t.mu.Lock()
		t.active = false
		t.done = nil
		t.mu.Unlock()
		close(ready)
		return
	}

	clsName, _ := win.UTF16PtrFromString(trayClassName)
	wndTitle, _ := win.UTF16PtrFromString(t.tooltip)
	hwndRaw, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(wndTitle)),
		0,
		0, 0, 0, 0,
		0,
		0,
		uintptr(hInst),
		0,
	)
	hwnd := win.Handle(hwndRaw)
	if hwnd == 0 {
		t.mu.Lock()
		t.active = false
		t.done = nil
		t.mu.Unlock()
		close(ready)
		return
	}

	trayMapMu.Lock()
	trayByHWND[hwnd] = t
	trayMapMu.Unlock()

	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayCallback
	nid.hIcon = loadTrayIcon(hInst)
	copyUTF16Truncate(nid.szTip[:], t.tooltip)

	t.mu.Lock()
	t.hwnd = hwnd
	t.nid = nid
	stillActive := t.active
	t.mu.Unlock()

	if stillActive {
		t.addIcon()
	}
	close(ready)

	if !stillActive {
		t.deleteIcon()
		procDestroyWindow.Call(uintptr(hwnd))
	}

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

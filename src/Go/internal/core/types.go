package core

import (
	"context"
	"errors"
	"time"
)

// Platform 表示支持的签到平台标识。
type Platform string

const (
	PlatformWorkBuddy Platform = "workbuddy"
	PlatformTrae      Platform = "trae"
)

// AuthStatus 表示账号授权凭证状态。
type AuthStatus string

const (
	AuthValid    AuthStatus = "valid"
	AuthExpiring AuthStatus = "expiring"
	AuthExpired  AuthStatus = "expired"
	AuthUnknown  AuthStatus = "unknown"
)

// CheckinStatus 表示单次签到的结果状态。
type CheckinStatus string

const (
	StatusOK          CheckinStatus = "ok"
	StatusAlready     CheckinStatus = "already"
	StatusAuthExpired CheckinStatus = "auth_expired"
	StatusError       CheckinStatus = "error"
)

// ToastMode 表示 Windows 桌面弹窗通知策略。
type ToastMode string

const (
	ToastSummary   ToastMode = "summary"
	ToastErrorOnly ToastMode = "error_only"
	ToastOff       ToastMode = "off"
)

// TriggerType 表示签到任务触发来源。
type TriggerType string

const (
	TriggerAuto    TriggerType = "auto"
	TriggerCatchup TriggerType = "catchup"
	TriggerManual  TriggerType = "manual"
)

// ThemeMode 表示界面主题模式。
type ThemeMode string

const (
	ThemeSystem ThemeMode = "system"
	ThemeLight  ThemeMode = "light"
	ThemeDark   ThemeMode = "dark"
)

// DensityMode 表示界面信息密度。
type DensityMode string

const (
	DensityNormal  DensityMode = "normal"
	DensityCompact DensityMode = "compact"
)

// ErrAuthExpired 表示凭证或刷新令牌已失效，需用户重新登录。
var ErrAuthExpired = errors.New("账号登录凭证已失效，请重新授权登录")

// Account 为明文落盘的账号元数据（不包含任何 Token 密钥）。
type Account struct {
	ID                string        `json:"id"`
	Platform          Platform      `json:"platform"`
	Label             string        `json:"label"`
	ExternalID        string        `json:"externalId,omitempty"`
	DeviceID          string        `json:"deviceId,omitempty"`
	Enabled           bool          `json:"enabled"`
	AuthStatus        AuthStatus    `json:"authStatus"`
	TokenExpiresAt    int64         `json:"tokenExpiresAt,omitempty"`
	LastCheckinDate   string        `json:"lastCheckinDate,omitempty"`
	LastCheckinStatus CheckinStatus `json:"lastCheckinStatus,omitempty"`
	LastCheckinAt     int64         `json:"lastCheckinAt,omitempty"`
	LastPoints        float64       `json:"lastPoints"`
	HasPoints         bool          `json:"hasPoints"`
	LastDelta         float64       `json:"lastDelta"`
	LastStreakDays    int           `json:"lastStreakDays,omitempty"`
	LastMessage       string        `json:"lastMessage,omitempty"`
	LastError         string        `json:"lastError,omitempty"`
	CreatedAt         int64         `json:"createdAt"`
	UpdatedAt         int64         `json:"updatedAt"`
}

// SecretToken 仅存储在经过 Windows DPAPI 加密的 secrets.dpapi 文件中。
type SecretToken struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken,omitempty"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
	UID          string `json:"uid,omitempty"`
	Domain       string `json:"domain,omitempty"`
	DeviceID     string `json:"deviceId,omitempty"`
	MachineID    string `json:"machineId,omitempty"`
	ScreenName   string `json:"screenName,omitempty"`
}

// CheckinRecord 表示一条历史签到记录（写入前经过 Token 脱敏）。
type CheckinRecord struct {
	ID           string        `json:"id"`
	AccountID    string        `json:"accountId"`
	Platform     Platform      `json:"platform"`
	AccountLabel string        `json:"accountLabel"`
	Trigger      TriggerType   `json:"trigger"`
	Status       CheckinStatus `json:"status"`
	PointsBefore float64       `json:"pointsBefore"`
	PointsAfter  float64       `json:"pointsAfter"`
	HasPoints    bool          `json:"hasPoints"`
	Delta        float64       `json:"delta"`
	StreakDays   int           `json:"streakDays,omitempty"`
	Message      string        `json:"message"`
	DurationMs   int64         `json:"durationMs"`
	CreatedAt    int64         `json:"createdAt"`
}

// Settings 表示用户全局配置。
type Settings struct {
	ScheduleTime   string      `json:"scheduleTime"`   // HH:MM（24小时制）
	RandomDelayMin int         `json:"randomDelayMin"` // 0~60 分钟
	CatchupOnWake  bool        `json:"catchupOnWake"`
	MaxRetries     int         `json:"maxRetries"` // 0~5 次
	AutoStart      bool        `json:"autoStart"`
	CloseToTray    bool        `json:"closeToTray"`
	ToastMode      ToastMode   `json:"toastMode"`
	Theme          ThemeMode   `json:"theme"`
	Density        DensityMode `json:"density"`
}

// DefaultSettings 返回推荐的默认配置。
func DefaultSettings() Settings {
	return Settings{
		ScheduleTime:   "08:30",
		RandomDelayMin: 15,
		CatchupOnWake:  true,
		MaxRetries:     2,
		AutoStart:      false,
		CloseToTray:    true,
		ToastMode:      ToastSummary,
		Theme:          ThemeSystem,
		Density:        DensityNormal,
	}
}

// Normalize 校验并修正配置项边界值。
func (s Settings) Normalize() Settings {
	if len(s.ScheduleTime) != 5 || s.ScheduleTime[2] != ':' {
		s.ScheduleTime = "08:30"
	} else {
		h := (int(s.ScheduleTime[0]-'0') * 10) + int(s.ScheduleTime[1]-'0')
		m := (int(s.ScheduleTime[3]-'0') * 10) + int(s.ScheduleTime[4]-'0')
		if h < 0 || h > 23 || m < 0 || m > 59 {
			s.ScheduleTime = "08:30"
		}
	}
	if s.RandomDelayMin < 0 {
		s.RandomDelayMin = 0
	}
	if s.RandomDelayMin > 60 {
		s.RandomDelayMin = 60
	}
	if s.MaxRetries < 0 {
		s.MaxRetries = 0
	}
	if s.MaxRetries > 5 {
		s.MaxRetries = 5
	}
	switch s.ToastMode {
	case ToastSummary, ToastErrorOnly, ToastOff:
	default:
		s.ToastMode = ToastSummary
	}
	switch s.Theme {
	case ThemeSystem, ThemeLight, ThemeDark:
	default:
		s.Theme = ThemeSystem
	}
	switch s.Density {
	case DensityNormal, DensityCompact:
	default:
		s.Density = DensityNormal
	}
	return s
}

// OAuthOptions 控制 OAuth 登录附加参数。
type OAuthOptions struct {
	DeviceID string
	OnAuthURL func(url string)
}

// CheckinOutcome 为 Provider 单次签到调用的标准化结果。
type CheckinOutcome struct {
	NoRetry      bool // 不可重试，或平台内部已完成重试
	Status       CheckinStatus
	Message      string
	Delta        float64
	StreakDays   int
	Points       float64
	HasPoints    bool
	TokenUpdated bool
	UpdatedToken SecretToken
	AuthExpired  bool
}

// PointsOutcome 为积分查询结果。
type PointsOutcome struct {
	Points    float64
	HasPoints bool
	Detail    string
}

// Provider 抽象各平台协议，预留二期成长中心等扩展能力。
type Provider interface {
	Platform() Platform
	LoginOAuth(ctx context.Context, opts OAuthOptions) (SecretToken, error)
	ValidateToken(ctx context.Context, tok SecretToken) (SecretToken, error)
	RefreshToken(ctx context.Context, tok SecretToken) (SecretToken, bool, error)
	Checkin(ctx context.Context, tok SecretToken) (CheckinOutcome, error)
	QueryPoints(ctx context.Context, tok SecretToken) (PointsOutcome, error)
}

// RunSummary 为一轮自动/手动批量签到的统计结果。
type RunSummary struct {
	Trigger     TriggerType `json:"trigger"`
	Total       int         `json:"total"`
	OK          int         `json:"ok"`
	Already     int         `json:"already"`
	AuthExpired int         `json:"authExpired"`
	Failed      int         `json:"failed"`
	Records     []CheckinRecord `json:"records"`
}

// Notifier 抽象通知渠道（一期桌面弹窗，二期可扩展企微/PushPlus/Bark）。
type Notifier interface {
	NotifySummary(summary RunSummary)
	NotifyAuthAlert(account Account, reason string)
	NotifyInfo(title, message string)
}

// AutoStartManager 抽象开机自启动管理，便于跨平台与单元测试。
type AutoStartManager interface {
	IsEnabled() (bool, error)
	SetEnabled(enabled bool) error
}

// PlatformSummary 概览页分平台统计信息。
type PlatformSummary struct {
	Platform    Platform `json:"platform"`
	Total       int      `json:"total"`
	Enabled     int      `json:"enabled"`
	DoneToday   int      `json:"doneToday"`
	AuthExpired int      `json:"authExpired"`
	TotalPoints float64  `json:"totalPoints"`
}

// StateSnapshot 提供给前端渲染的完整状态快照。
type StateSnapshot struct {
	Version        string            `json:"version"`
	DataDir        string            `json:"dataDir"`
	Today          string            `json:"today"`
	NextRunAt      int64             `json:"nextRunAt"`
	NextRunText    string            `json:"nextRunText"`
	BusyAll        bool              `json:"busyAll"`
	BusyAccounts   []string          `json:"busyAccounts"`
	LoginPlatform  string            `json:"loginPlatform,omitempty"`
	LoginURL       string            `json:"loginUrl,omitempty"`
	Settings       Settings          `json:"settings"`
	Accounts       []Account         `json:"accounts"`
	Logs           []CheckinRecord   `json:"logs"`
	Platforms      []PlatformSummary `json:"platforms"`
	TotalPoints    float64           `json:"totalPoints"`
	DoneToday      int               `json:"doneToday"`
	EnabledTotal   int               `json:"enabledTotal"`
	AuthAlertCount int               `json:"authAlertCount"`
	UpdatedAt      int64             `json:"updatedAt"`
}

// Request 表示前端通过 Wails Command 发送的操作请求。
type Request struct {
	Op             string   `json:"op"`
	ID             string   `json:"id,omitempty"`
	Platform       Platform `json:"platform,omitempty"`
	Label          string   `json:"label,omitempty"`
	DeviceID       string   `json:"deviceId,omitempty"`
	AccessToken    string   `json:"accessToken,omitempty"`
	RefreshToken   string   `json:"refreshToken,omitempty"`
	Domain         string   `json:"domain,omitempty"`
	UID            string   `json:"uid,omitempty"`
	ExpiresAt      int64    `json:"expiresAt,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
	Settings       *Settings `json:"settings,omitempty"`
	FilterPlatform string   `json:"filterPlatform,omitempty"`
	FilterStatus   string   `json:"filterStatus,omitempty"`
}

// TodayDate 返回本地时区的 YYYY-MM-DD 日期字符串。
func TodayDate(now time.Time) string {
	return now.In(time.Local).Format("2006-01-02")
}

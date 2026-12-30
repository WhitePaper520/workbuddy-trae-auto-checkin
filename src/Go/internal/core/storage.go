package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const maxLogEntries = 500

// ConfigFile 为 config.json 的落盘结构（不含任何明文 Token）。
type ConfigFile struct {
	Settings Settings  `json:"settings"`
	Accounts []Account `json:"accounts"`
}

// Cipher 定义密钥加解密接口，Windows 默认使用 DPAPI。
type Cipher struct {
	Protect   func([]byte) ([]byte, error)
	Unprotect func([]byte) ([]byte, error)
}

// DefaultCipher 返回平台默认 DPAPI 加密器。
func DefaultCipher() Cipher {
	return Cipher{
		Protect:   ProtectDPAPI,
		Unprotect: UnprotectDPAPI,
	}
}

// Storage 负责 config.json、secrets.dpapi 和 logs.json 的并发安全原子持久化。
type Storage struct {
	mu      sync.RWMutex
	dir     string
	cipher  Cipher
	config  ConfigFile
	secrets map[string]SecretToken
	logs    []CheckinRecord
}

// DefaultDataDir 返回默认数据目录 %LOCALAPPDATA%\CheckinPulse。
func DefaultDataDir() (string, error) {
	base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("无法定位用户目录")
		}
		base = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(base, "CheckinPulse"), nil
}

// OpenStorage 打开或初始化数据目录并加载现有配置、加密凭证与日志。
func OpenStorage(dir string, cipher Cipher) (*Storage, error) {
	if dir == "" {
		var err error
		dir, err = DefaultDataDir()
		if err != nil {
			return nil, err
		}
	}
	if cipher.Protect == nil || cipher.Unprotect == nil {
		cipher = DefaultCipher()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	s := &Storage{
		dir:    dir,
		cipher: cipher,
		config: ConfigFile{
			Settings: DefaultSettings(),
			Accounts: []Account{},
		},
		secrets: map[string]SecretToken{},
		logs:    []CheckinRecord{},
	}
	if err := s.loadAll(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Storage) Dir() string { return s.dir }

func (s *Storage) configPath() string  { return filepath.Join(s.dir, "config.json") }
func (s *Storage) secretsPath() string { return filepath.Join(s.dir, "secrets.dpapi") }
func (s *Storage) logsPath() string    { return filepath.Join(s.dir, "logs.json") }

func (s *Storage) loadAll() error {
	if data, err := os.ReadFile(s.configPath()); err == nil {
		var cfg ConfigFile
		if err := json.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("解析 config.json 失败: %w", err)
		}
		cfg.Settings = cfg.Settings.Normalize()
		if cfg.Accounts == nil {
			cfg.Accounts = []Account{}
		}
		s.config = cfg
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if enc, err := os.ReadFile(s.secretsPath()); err == nil && len(enc) > 0 {
		plain, err := s.cipher.Unprotect(enc)
		if err != nil {
			return fmt.Errorf("解密 secrets.dpapi 失败: %w", err)
		}
		var sec map[string]SecretToken
		if err := json.Unmarshal(plain, &sec); err != nil {
			return fmt.Errorf("解析解密后的凭证失败: %w", err)
		}
		if sec != nil {
			s.secrets = sec
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if data, err := os.ReadFile(s.logsPath()); err == nil {
		var logs []CheckinRecord
		if err := json.Unmarshal(data, &logs); err == nil && logs != nil {
			s.logs = logs
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		// Windows 上覆盖已存在文件有时需先删后改，但 Go 1.26 os.Rename 已处理；保留兜底清理
		cleanup()
		return err
	}
	return nil
}

func (s *Storage) saveConfigLocked() error {
	data, err := json.MarshalIndent(s.config, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(s.configPath(), data)
}

func (s *Storage) saveSecretsLocked() error {
	plain, err := json.Marshal(s.secrets)
	if err != nil {
		return err
	}
	enc, err := s.cipher.Protect(plain)
	if err != nil {
		return err
	}
	return atomicWriteFile(s.secretsPath(), enc)
}

func (s *Storage) saveLogsLocked() error {
	data, err := json.MarshalIndent(s.logs, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(s.logsPath(), data)
}

// Snapshot 返回配置、账号和日志的只读副本。
func (s *Storage) Snapshot() (Settings, []Account, []CheckinRecord) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	accs := make([]Account, len(s.config.Accounts))
	copy(accs, s.config.Accounts)
	logs := make([]CheckinRecord, len(s.logs))
	copy(logs, s.logs)
	return s.config.Settings, accs, logs
}

// Settings 返回当前设置副本。
func (s *Storage) Settings() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.config.Settings
}

// SaveSettings 保存全局设置。
func (s *Storage) SaveSettings(next Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.config.Settings
	s.config.Settings = next.Normalize()
	if err := s.saveConfigLocked(); err != nil {
		s.config.Settings = prev
		return err
	}
	return nil
}

// GetAccount 返回指定账号元数据与加密凭证。
func (s *Storage) GetAccount(id string) (Account, SecretToken, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.config.Accounts {
		if a.ID == id {
			return a, s.secrets[id], true
		}
	}
	return Account{}, SecretToken{}, false
}

// UpsertAccount 新增或更新账号元数据（及可选凭证）。
func (s *Storage) UpsertAccount(acc Account, tok *SecretToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prevAccounts := make([]Account, len(s.config.Accounts))
	copy(prevAccounts, s.config.Accounts)
	prevTok, hadTok := s.secrets[acc.ID]

	found := false
	for i := range s.config.Accounts {
		if s.config.Accounts[i].ID == acc.ID {
			s.config.Accounts[i] = acc
			found = true
			break
		}
	}
	if !found {
		s.config.Accounts = append(s.config.Accounts, acc)
	}
	if tok != nil {
		s.secrets[acc.ID] = *tok
		if err := s.saveSecretsLocked(); err != nil {
			s.config.Accounts = prevAccounts
			if hadTok {
				s.secrets[acc.ID] = prevTok
			} else {
				delete(s.secrets, acc.ID)
			}
			return err
		}
	}
	if err := s.saveConfigLocked(); err != nil {
		s.config.Accounts = prevAccounts
		return err
	}
	return nil
}

// DeleteAccount 删除账号及其凭证。
func (s *Storage) DeleteAccount(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]Account, 0, len(s.config.Accounts))
	removed := false
	for _, a := range s.config.Accounts {
		if a.ID == id {
			removed = true
			continue
		}
		next = append(next, a)
	}
	if !removed {
		return errors.New("账号不存在")
	}
	prev := s.config.Accounts
	prevTok, hadTok := s.secrets[id]
	s.config.Accounts = next
	delete(s.secrets, id)
	if err := s.saveConfigLocked(); err != nil {
		s.config.Accounts = prev
		if hadTok {
			s.secrets[id] = prevTok
		}
		return err
	}
	return s.saveSecretsLocked()
}

// Sanitize 将文本中出现的任何已知敏感 Token 替换为 ***。
func (s *Storage) Sanitize(text string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return sanitizeWithSecrets(text, s.secrets)
}

func sanitizeWithSecrets(text string, secrets map[string]SecretToken) string {
	if text == "" {
		return text
	}
	out := text
	for _, tok := range secrets {
		for _, candidate := range []string{tok.AccessToken, tok.RefreshToken} {
			candidate = strings.TrimSpace(candidate)
			if len(candidate) >= 6 && strings.Contains(out, candidate) {
				out = strings.ReplaceAll(out, candidate, "***")
			}
		}
	}
	return out
}

// AppendLog 追加一条脱敏后的签到记录并滚动裁剪至 maxLogEntries。
func (s *Storage) AppendLog(rec CheckinRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.Message = sanitizeWithSecrets(rec.Message, s.secrets)
	// 最新记录放最前，方便 UI 直接渲染
	next := make([]CheckinRecord, 0, min(len(s.logs)+1, maxLogEntries))
	next = append(next, rec)
	limit := maxLogEntries - 1
	if len(s.logs) < limit {
		limit = len(s.logs)
	}
	next = append(next, s.logs[:limit]...)
	s.logs = next
	return s.saveLogsLocked()
}

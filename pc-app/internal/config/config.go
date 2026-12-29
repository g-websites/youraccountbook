package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Paths 描述运行期产物目录与关键文件位置，口径与 1.0 一致：
// 配置 -> config/，日志 -> logs/，数据库与备份 -> data/。
type Paths struct {
	DataDir    string
	ConfigDir  string
	LogsDir    string
	DataSubdir string
	DBPath     string
	ConfigPath string
	LogPath    string
}

// ResolvePaths 解析应用数据根目录：
//   - 环境变量 ACCOUNTBOOK_DATA_DIR 优先（测试/调试隔离用）；
//   - wails dev 模式（带 -assetdir 参数）使用当前工作目录，避免把数据写进临时构建目录；
//   - 打包/直接运行使用可执行文件所在目录（绿色便携）。
func ResolvePaths() Paths {
	dataDir := ""
	if env := strings.TrimSpace(os.Getenv("ACCOUNTBOOK_DATA_DIR")); env != "" {
		dataDir = env
	} else if isDevMode() {
		if cwd, err := os.Getwd(); err == nil {
			dataDir = cwd
		}
	}
	if dataDir == "" {
		if exe, err := os.Executable(); err == nil {
			dataDir = filepath.Dir(exe)
		} else {
			dataDir, _ = os.Getwd()
		}
	}
	abs, err := filepath.Abs(dataDir)
	if err == nil {
		dataDir = abs
	}
	p := Paths{
		DataDir:    dataDir,
		ConfigDir:  filepath.Join(dataDir, "config"),
		LogsDir:    filepath.Join(dataDir, "logs"),
		DataSubdir: filepath.Join(dataDir, "data"),
	}
	p.DBPath = filepath.Join(p.DataSubdir, "account.db")
	p.ConfigPath = filepath.Join(p.ConfigDir, "app_config.json")
	p.LogPath = filepath.Join(p.LogsDir, "app.log")
	return p
}

// AttachmentsDir 返回明细账本附件文件的落盘目录。
func (p Paths) AttachmentsDir() string {
	return filepath.Join(p.DataSubdir, "attachments")
}

// ArchivesDir 返回归档数据库文件的落盘目录。
func (p Paths) ArchivesDir() string {
	return filepath.Join(p.DataSubdir, "archives")
}

// EnsureDirs 创建运行时目录。
func (p Paths) EnsureDirs() error {
	for _, dir := range []string{p.ConfigDir, p.LogsDir, p.DataSubdir, p.AttachmentsDir(), p.ArchivesDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func isDevMode() bool {
	for _, arg := range os.Args[1:] {
		a := strings.TrimLeft(arg, "-/")
		if strings.EqualFold(a, "assetdir") || strings.HasPrefix(strings.ToLower(arg), "-assetdir=") || strings.HasPrefix(strings.ToLower(arg), "--assetdir=") {
			return true
		}
	}
	return strings.TrimSpace(os.Getenv("ACCOUNTBOOK_DEV")) == "1"
}

// Window 窗口位置与尺寸记忆（字段可为 null）。
type Window struct {
	Width     *int `json:"width"`
	Height    *int `json:"height"`
	X         *int `json:"x"`
	Y         *int `json:"y"`
	Maximized bool `json:"maximized"`
}

// SystemConfig 对应 config/app_config.json。
type SystemConfig struct {
	Window         Window `json:"window"`
	CloseToTray    bool   `json:"close_to_tray"`
	StartMinimized bool   `json:"start_minimized"`
	Autostart      bool   `json:"autostart"`
	SyncEnabled    bool   `json:"sync_enabled"`
	SyncPort       int    `json:"sync_port"`
	// SyncValidityDays 新配对设备的连接有效期（天），默认 7 天。
	SyncValidityDays int `json:"sync_validity_days"`
}

// DefaultSystemConfig 与 1.0 DEFAULT_SYSTEM_CONFIG 一致。
func DefaultSystemConfig() SystemConfig {
	return SystemConfig{
		Window:           Window{},
		CloseToTray:      true,
		StartMinimized:   false,
		Autostart:        false,
		SyncEnabled:      false,
		SyncPort:         8765,
		SyncValidityDays: 7,
	}
}

// Load 读取配置文件；缺失或损坏时回退默认值，部分字段按默认值补齐。
func Load(path string) SystemConfig {
	cfg := DefaultSystemConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	var raw struct {
		Window           *Window `json:"window"`
		CloseToTray      *bool   `json:"close_to_tray"`
		StartMinimized   *bool   `json:"start_minimized"`
		Autostart        *bool   `json:"autostart"`
		SyncEnabled      *bool   `json:"sync_enabled"`
		SyncPort         *any    `json:"sync_port"`
		SyncValidityDays *any    `json:"sync_validity_days"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return cfg
	}
	if raw.Window != nil {
		cfg.Window = *raw.Window
	}
	if raw.CloseToTray != nil {
		cfg.CloseToTray = *raw.CloseToTray
	}
	if raw.StartMinimized != nil {
		cfg.StartMinimized = *raw.StartMinimized
	}
	if raw.Autostart != nil {
		cfg.Autostart = *raw.Autostart
	}
	if raw.SyncEnabled != nil {
		cfg.SyncEnabled = *raw.SyncEnabled
	}
	if raw.SyncPort != nil {
		switch v := (*raw.SyncPort).(type) {
		case float64:
			cfg.SyncPort = int(v)
		case string:
			var n int
			if err := json.Unmarshal([]byte(v), &n); err == nil {
				cfg.SyncPort = n
			}
		}
	}
	if raw.SyncValidityDays != nil {
		switch v := (*raw.SyncValidityDays).(type) {
		case float64:
			if int(v) > 0 {
				cfg.SyncValidityDays = int(v)
			}
		case string:
			var n int
			if err := json.Unmarshal([]byte(v), &n); err == nil && n > 0 {
				cfg.SyncValidityDays = n
			}
		}
	}
	return cfg
}

// Save 写回配置文件（与 Python json.dumps(indent=2, ensure_ascii=False) 等价格式）。
func Save(path string, cfg SystemConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// Store 保存模块级运行时配置快照（对应 1.0 的 system_cfg），保存接口会原地刷新。
type Store struct {
	mu   sync.RWMutex
	path string
	cfg  SystemConfig
}

func NewStore(path string) *Store {
	return &Store{path: path, cfg: Load(path)}
}

func (s *Store) Path() string { return s.path }

func (s *Store) Get() SystemConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Store) Set(cfg SystemConfig) {
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
}

// ReloadFromDisk 重新读取磁盘配置并刷新快照（对应 load_system_config + system_cfg.update）。
func (s *Store) ReloadFromDisk() SystemConfig {
	cfg := Load(s.path)
	s.Set(cfg)
	return cfg
}

// Update 读取磁盘配置 -> 修改 -> 保存 -> 刷新快照。
func (s *Store) Update(fn func(*SystemConfig) error) (SystemConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := Load(s.path)
	if err := fn(&cfg); err != nil {
		return s.cfg, err
	}
	if err := Save(s.path, cfg); err != nil {
		return s.cfg, err
	}
	s.cfg = cfg
	return cfg, nil
}

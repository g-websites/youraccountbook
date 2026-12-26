package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"accountbook/internal/config"
	"accountbook/internal/models"
)

// GetConfig 对应 GET /api/config。
func (s *Service) GetConfig() (*models.ConfigOut, error) {
	out := &models.ConfigOut{}
	for _, key := range configKeyOrder {
		raw, ok, err := s.getSettingRaw(s.DB, key)
		if err != nil {
			return nil, err
		}
		if _, isList := DefaultConfig[key].([]string); isList {
			var list []string
			if !ok {
				list = defaultList(key)
			} else {
				list, ok = decodeStringSlice(raw)
				if !ok {
					return nil, httpErr(500, fmt.Sprintf("配置项 %s 不是有效的 JSON", key))
				}
				if list == nil {
					list = []string{}
				}
			}
			switch key {
			case "expense_categories":
				out.ExpenseCategories = list
			case "income_categories":
				out.IncomeCategories = list
			case "plan_categories":
				out.PlanCategories = list
			}
		} else {
			value := DefaultConfig[key].(string)
			if ok {
				value = raw
			}
			switch key {
			case "ai_base_url":
				out.AIBaseURL = value
			case "ai_api_key":
				out.AIAPIKey = value
			case "ai_model":
				out.AIModel = value
			}
		}
	}
	return out, nil
}

// UpdateConfig 对应 PUT /api/config：未提交的列表项保留现有配置；显式提交空列表报错。
func (s *Service) UpdateConfig(in models.ConfigIn) (*models.ConfigOut, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	lists := map[string]*[]string{
		"expense_categories": in.ExpenseCategories,
		"income_categories":  in.IncomeCategories,
		"plan_categories":    in.PlanCategories,
	}
	strs := map[string]string{
		"ai_base_url": in.AIBaseURL,
		"ai_api_key":  in.AIAPIKey,
		"ai_model":    in.AIModel,
	}
	for _, key := range configKeyOrder {
		var stored string
		if _, isList := DefaultConfig[key].([]string); isList {
			ptr := lists[key]
			if ptr == nil {
				continue
			}
			cleaned := make([]string, 0, len(*ptr))
			seen := map[string]bool{}
			for _, item := range *ptr {
				v := TrimSpace(item)
				if v == "" || seen[v] {
					continue
				}
				seen[v] = true
				cleaned = append(cleaned, v)
			}
			if len(cleaned) == 0 {
				return nil, httpErr(400, "配置项不能全部为空")
			}
			data, err := marshalNoEscape(cleaned)
			if err != nil {
				return nil, err
			}
			stored = string(data)
		} else {
			stored = TrimSpace(strs[key])
		}
		if err := upsertSetting(tx, key, stored); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetConfig()
}

func upsertSetting(q querier, key, value string) error {
	var exists int
	err := q.QueryRow(`SELECT 1 FROM app_settings WHERE "key" = ?`, key).Scan(&exists)
	if err == sql.ErrNoRows {
		_, err = q.Exec(`INSERT INTO app_settings ("key", value) VALUES (?, ?)`, key, value)
		return err
	}
	if err != nil {
		return err
	}
	_, err = q.Exec(`UPDATE app_settings SET value = ? WHERE "key" = ?`, value, key)
	return err
}

// ---------- 系统配置（桌面行为） ----------

// GetSystemConfig 对应 GET /api/system/config。
func (s *Service) GetSystemConfig() models.SystemConfigOut {
	cfg := config.Load(s.Paths.ConfigPath)
	return models.SystemConfigOut{
		CloseToTray:    cfg.CloseToTray,
		StartMinimized: cfg.StartMinimized,
		Autostart:      GetAutostart(),
	}
}

// PutSystemConfig 对应 PUT /api/system/config：写配置、同步注册表自启、刷新运行时快照。
func (s *Service) PutSystemConfig(in models.SystemConfigIn) (models.SystemConfigOut, error) {
	cfg := config.Load(s.Paths.ConfigPath)
	cfg.CloseToTray = in.CloseToTray
	cfg.StartMinimized = in.StartMinimized
	if err := config.Save(s.Paths.ConfigPath, cfg); err != nil {
		return models.SystemConfigOut{}, httpErr(500, fmt.Sprintf("保存配置失败：%v", err))
	}
	if in.Autostart != GetAutostart() {
		if err := SetAutostart(in.Autostart); err != nil {
			return models.SystemConfigOut{}, httpErr(500, fmt.Sprintf("写入开机自启动注册表失败：%v", err))
		}
	}
	s.Cfg.ReloadFromDisk()
	return s.GetSystemConfig(), nil
}

// SaveWindowState 保存窗口位置/尺寸/最大化状态到 app_config.json。
func (s *Service) SaveWindowState(w, h, x, y int, maximized bool) {
	_, _ = s.Cfg.Update(func(cfg *config.SystemConfig) error {
		if x > -10000 && y > -10000 && w > 200 && h > 200 && !maximized {
			ww, hh, xx, yy := w, h, x, y
			cfg.Window.Width = &ww
			cfg.Window.Height = &hh
			cfg.Window.X = &xx
			cfg.Window.Y = &yy
		}
		cfg.Window.Maximized = maximized
		return nil
	})
}

// SyncEnabledFlag 更新配置中的同步开关（不改变其余字段）。
func (s *Service) setSyncEnabledFlag(enabled bool) error {
	_, err := s.Cfg.Update(func(cfg *config.SystemConfig) error {
		cfg.SyncEnabled = enabled
		return nil
	})
	return err
}

// JSONStringList 供外部读取配置列表。
func JSONStringList(v []string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

var _ = strings.TrimSpace

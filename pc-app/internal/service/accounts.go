package service

import (
	"database/sql"

	"accountbook/internal/models"
)

func validateAccountIn(in models.AccountInfoIn) error {
	if err := validateStrLen("platform", in.Platform, 1, 50); err != nil {
		return err
	}
	if err := validateStrLen("url", in.URL, 0, 200); err != nil {
		return err
	}
	if err := validateStrLen("account", in.Account, 1, 100); err != nil {
		return err
	}
	if err := validateStrLen("password", in.Password, 0, 200); err != nil {
		return err
	}
	if err := validateStrLen("note", in.Note, 0, 300); err != nil {
		return err
	}
	return nil
}

func scanAccount(row interface{ Scan(...any) error }) (*models.AccountInfo, error) {
	var a models.AccountInfo
	err := row.Scan(&a.ID, &a.Platform, &a.URL, &a.Account, &a.Password, &a.Note, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func accountOut(a models.AccountInfo) models.AccountInfoOut {
	return models.AccountInfoOut{
		Platform: a.Platform, URL: a.URL, Account: a.Account, Password: a.Password, Note: a.Note,
		ID: a.ID, CreatedAt: models.DBToISO(a.CreatedAt), UpdatedAt: models.DBToISO(a.UpdatedAt),
	}
}

const accountCols = `id, platform, url, account, password, note, COALESCE(created_at, ''), COALESCE(updated_at, '')`

// ListAccounts 对应 GET /api/accounts。
func (s *Service) ListAccounts() ([]models.AccountInfoOut, error) {
	rows, err := s.DB.Query(`SELECT ` + accountCols + ` FROM account_infos ORDER BY platform, account`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.AccountInfoOut{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, accountOut(*a))
	}
	return out, rows.Err()
}

// CreateAccount 对应 POST /api/accounts。
func (s *Service) CreateAccount(in models.AccountInfoIn) (*models.AccountInfoOut, error) {
	if err := validateAccountIn(in); err != nil {
		return nil, err
	}
	platform := TrimSpace(in.Platform)
	account := TrimSpace(in.Account)
	if platform == "" || account == "" {
		return nil, httpErr(400, "平台名称和账户不能为空")
	}
	now := models.NowDB()
	res, err := s.DB.Exec(`INSERT INTO account_infos (platform, url, account, password, note, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		platform, TrimSpace(in.URL), account, in.Password, TrimSpace(in.Note), now, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	out := models.AccountInfoOut{
		Platform: platform, URL: TrimSpace(in.URL), Account: account, Password: in.Password, Note: TrimSpace(in.Note),
		ID: id, CreatedAt: models.DBToISO(now), UpdatedAt: models.DBToISO(now),
	}
	return &out, nil
}

// UpdateAccount 对应 PUT /api/accounts/{id}。
func (s *Service) UpdateAccount(id int64, in models.AccountInfoIn) (*models.AccountInfoOut, error) {
	if err := validateAccountIn(in); err != nil {
		return nil, err
	}
	item, err := scanAccount(s.DB.QueryRow(`SELECT `+accountCols+` FROM account_infos WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, httpErr(404, "账户记录不存在")
	}
	if err != nil {
		return nil, err
	}
	platform := TrimSpace(in.Platform)
	account := TrimSpace(in.Account)
	if platform == "" || account == "" {
		return nil, httpErr(400, "平台名称和账户不能为空")
	}
	now := models.NowDB()
	if _, err := s.DB.Exec(`UPDATE account_infos SET platform = ?, url = ?, account = ?, password = ?, note = ?, updated_at = ? WHERE id = ?`,
		platform, TrimSpace(in.URL), account, in.Password, TrimSpace(in.Note), now, id); err != nil {
		return nil, err
	}
	out := models.AccountInfoOut{
		Platform: platform, URL: TrimSpace(in.URL), Account: account, Password: in.Password, Note: TrimSpace(in.Note),
		ID: id, CreatedAt: models.DBToISO(item.CreatedAt), UpdatedAt: models.DBToISO(now),
	}
	return &out, nil
}

// DeleteAccount 对应 DELETE /api/accounts/{id}。
func (s *Service) DeleteAccount(id int64) error {
	res, err := s.DB.Exec(`DELETE FROM account_infos WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpErr(404, "账户记录不存在")
	}
	return nil
}

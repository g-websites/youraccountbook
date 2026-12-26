package service

import (
	"database/sql"
	"time"

	"accountbook/internal/models"
)

func todayISO() string {
	return time.Now().Format("2006-01-02")
}

func (s *Service) planCategories(q querier) ([]string, error) {
	raw, ok, err := s.getSettingRaw(q, "plan_categories")
	if err != nil {
		return nil, err
	}
	if !ok {
		return defaultList("plan_categories"), nil
	}
	list, ok := decodeStringSlice(raw)
	if !ok {
		return defaultList("plan_categories"), nil
	}
	if list == nil {
		return []string{}, nil
	}
	return list, nil
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// planStatusDates 状态联动：进入进行中补实际开始时间，标记完成补实际完成时间。
func planStatusDates(status, actualStart, actualDone string) (string, string) {
	if status == "doing" && actualStart == "" {
		actualStart = todayISO()
	}
	if status == "done" && actualDone == "" {
		actualDone = todayISO()
	}
	if status != "done" {
		actualDone = ""
	}
	return actualStart, actualDone
}

func validatePlanIn(in models.PlanIn) error {
	if err := validateStrLen("title", in.Title, 1, 60); err != nil {
		return err
	}
	if err := validateStrLen("category", in.Category, 1, 20); err != nil {
		return err
	}
	if in.Priority == nil {
		return httpErr(422, "priority: 字段必填")
	}
	if *in.Priority < 1 || *in.Priority > 6 {
		return httpErr(422, "priority: 取值范围为 1~6")
	}
	if err := validatePattern("status", in.Status, "^(todo|doing|done)$"); err != nil {
		return err
	}
	if err := validateStrLen("note", in.Note, 0, 300); err != nil {
		return err
	}
	if in.StartDate == "" {
		return httpErr(422, "start_date: 字段必填")
	}
	if in.DueDate == "" {
		return httpErr(422, "due_date: 字段必填")
	}
	return nil
}

const planCols = `id, title, category, priority, start_date, due_date, actual_start, actual_done, status, note, COALESCE(created_at, ''), COALESCE(updated_at, '')`

func scanPlan(row interface{ Scan(...any) error }) (*models.Plan, error) {
	var p models.Plan
	if err := row.Scan(&p.ID, &p.Title, &p.Category, &p.Priority, &p.StartDate, &p.DueDate,
		&p.ActualStart, &p.ActualDone, &p.Status, &p.Note, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	return &p, nil
}

func planOut(p models.Plan) models.PlanOut {
	return models.PlanOut{
		Title: p.Title, Category: p.Category, Priority: p.Priority,
		StartDate: p.StartDate, DueDate: p.DueDate, ActualStart: p.ActualStart,
		ActualDone: p.ActualDone, Status: p.Status, Note: p.Note,
		ID: p.ID, CreatedAt: models.DBToISO(p.CreatedAt), UpdatedAt: models.DBToISO(p.UpdatedAt),
	}
}

// ListPlans 对应 GET /api/plans。
func (s *Service) ListPlans(category string, priority string, keyword string) ([]models.PlanOut, error) {
	query := `SELECT ` + planCols + ` FROM plans`
	conds := []string{}
	args := []any{}
	if category != "" {
		conds = append(conds, "category = ?")
		args = append(args, category)
	}
	if priority != "" {
		queryPrio, err := parseInt(priority)
		if err != nil {
			return nil, httpErr(422, "priority: 必须为整数")
		}
		conds = append(conds, "priority = ?")
		args = append(args, queryPrio)
	}
	if keyword != "" {
		like := "%" + keyword + "%"
		conds = append(conds, "(title LIKE ? OR note LIKE ?)")
		args = append(args, like, like)
	}
	if len(conds) > 0 {
		query += " WHERE " + joinAnd(conds)
	}
	query += " ORDER BY priority, due_date, id DESC"
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.PlanOut{}
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, planOut(*p))
	}
	return out, rows.Err()
}

func joinAnd(conds []string) string {
	out := ""
	for i, c := range conds {
		if i > 0 {
			out += " AND "
		}
		out += c
	}
	return out
}

func parseInt(s string) (int, error) {
	n := 0
	sign := 1
	started := false
	for _, r := range s {
		if r == '-' && !started && sign == 1 {
			sign = -1
			started = true
			continue
		}
		if r == '+' && !started && sign == 1 {
			started = true
			continue
		}
		if r < '0' || r > '9' {
			return 0, sql.ErrNoRows
		}
		started = true
		n = n*10 + int(r-'0')
	}
	if !started {
		return 0, sql.ErrNoRows
	}
	return sign * n, nil
}

// CreatePlan 对应 POST /api/plans。
func (s *Service) CreatePlan(in models.PlanIn) (*models.PlanOut, error) {
	if err := validatePlanIn(in); err != nil {
		return nil, err
	}
	title := TrimSpace(in.Title)
	category := TrimSpace(in.Category)
	if title == "" || category == "" {
		return nil, httpErr(400, "计划标题和分类不能为空")
	}
	cats, err := s.planCategories(s.DB)
	if err != nil {
		return nil, err
	}
	if !containsStr(cats, category) {
		return nil, httpErr(400, "计划分类不在业务配置中，请先在业务配置里添加该分类")
	}
	if in.DueDate < in.StartDate {
		return nil, httpErr(400, "计划截止时间不能早于计划开始时间")
	}
	actualStart, actualDone := planStatusDates(in.Status, TrimSpace(in.ActualStart), TrimSpace(in.ActualDone))
	note := TrimSpace(in.Note)
	now := models.NowDB()
	res, err := s.DB.Exec(`INSERT INTO plans
		(title, category, priority, start_date, due_date, actual_start, actual_done, status, note, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		title, category, *in.Priority, in.StartDate, in.DueDate, actualStart, actualDone, in.Status, note, now, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	out := models.PlanOut{
		Title: title, Category: category, Priority: *in.Priority,
		StartDate: in.StartDate, DueDate: in.DueDate, ActualStart: actualStart, ActualDone: actualDone,
		Status: in.Status, Note: note, ID: id, CreatedAt: models.DBToISO(now), UpdatedAt: models.DBToISO(now),
	}
	return &out, nil
}

// UpdatePlan 对应 PUT /api/plans/{id}：计划开始/截止时间保存后锁定不可修改。
func (s *Service) UpdatePlan(id int64, in models.PlanIn) (*models.PlanOut, error) {
	if err := validatePlanIn(in); err != nil {
		return nil, err
	}
	item, err := scanPlan(s.DB.QueryRow(`SELECT `+planCols+` FROM plans WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, httpErr(404, "计划不存在")
	}
	if err != nil {
		return nil, err
	}
	title := TrimSpace(in.Title)
	category := TrimSpace(in.Category)
	if title == "" || category == "" {
		return nil, httpErr(400, "计划标题和分类不能为空")
	}
	cats, err := s.planCategories(s.DB)
	if err != nil {
		return nil, err
	}
	if !containsStr(cats, category) {
		return nil, httpErr(400, "计划分类不在业务配置中，请先在业务配置里添加该分类")
	}
	actualStart, actualDone := planStatusDates(in.Status, TrimSpace(in.ActualStart), TrimSpace(in.ActualDone))
	note := TrimSpace(in.Note)
	now := models.NowDB()
	if _, err := s.DB.Exec(`UPDATE plans SET title = ?, category = ?, priority = ?, status = ?, note = ?,
		actual_start = ?, actual_done = ?, updated_at = ? WHERE id = ?`,
		title, category, *in.Priority, in.Status, note, actualStart, actualDone, now, id); err != nil {
		return nil, err
	}
	out := models.PlanOut{
		Title: title, Category: category, Priority: *in.Priority,
		StartDate: item.StartDate, DueDate: item.DueDate, ActualStart: actualStart, ActualDone: actualDone,
		Status: in.Status, Note: note, ID: id, CreatedAt: models.DBToISO(item.CreatedAt), UpdatedAt: models.DBToISO(now),
	}
	return &out, nil
}

// DeletePlan 对应 DELETE /api/plans/{id}。
func (s *Service) DeletePlan(id int64) error {
	res, err := s.DB.Exec(`DELETE FROM plans WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpErr(404, "计划不存在")
	}
	return nil
}

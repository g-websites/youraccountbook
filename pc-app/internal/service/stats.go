package service

import (
	"sort"
	"strings"
	"time"

	"accountbook/internal/models"
)

// DateRange 对应 GET /api/date-range。
func (s *Service) DateRange() (*models.DateRangeOut, error) {
	rows, err := s.DB.Query(`SELECT date FROM transactions ORDER BY date`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	dates := []string{}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		if d != "" {
			dates = append(dates, d)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	monthSet := map[string]bool{}
	yearSet := map[string]bool{}
	for _, d := range dates {
		if len(d) >= 7 {
			monthSet[d[:7]] = true
		}
		if len(d) >= 4 {
			yearSet[d[:4]] = true
		}
	}
	months := make([]string, 0, len(monthSet))
	for m := range monthSet {
		months = append(months, m)
	}
	sort.Strings(months)
	years := make([]string, 0, len(yearSet))
	for y := range yearSet {
		years = append(years, y)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(years)))
	out := &models.DateRangeOut{Months: months, Years: years}
	if len(months) > 0 {
		minM, maxM := months[0], months[len(months)-1]
		out.MinMonth = &minM
		out.MaxMonth = &maxM
	}
	return out, nil
}

// Stats 对应 GET /api/stats。
func (s *Service) Stats(period, dateKey string) (*models.StatsOut, error) {
	target := dateKey
	if target == "" {
		target = todayISO()
	}
	var start, end string
	switch period {
	case "day":
		start, end = target, target
	case "month":
		var ok bool
		start, end, ok = monthRange(target)
		if !ok {
			start, end = target, target
		}
	default: // year
		year := target
		if len(year) > 4 {
			year = year[:4]
		}
		start, end = year+"-01-01", year+"-12-31"
	}
	rows, err := s.DB.Query(`SELECT kind, category, channel, amount FROM transactions WHERE date >= ? AND date <= ?`, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &models.StatsOut{
		Categories:       map[string]float64{},
		IncomeCategories: map[string]float64{},
		Channels:         map[string]float64{},
		IncomeChannels:   map[string]float64{},
		ExpenseChannels:  map[string]float64{},
		Start:            start,
		End:              end,
	}
	for rows.Next() {
		var kind, category, channel string
		var amount float64
		if err := rows.Scan(&kind, &category, &channel, &amount); err != nil {
			return nil, err
		}
		if strings.TrimSpace(category) == "" {
			category = "未分类"
		}
		out.Count++
		if kind == "income" {
			out.Income += amount
			out.IncomeCategories[category] += amount
			out.IncomeChannels[channel] += amount
		} else if kind == "expense" {
			out.Expense += amount
			out.ExpenseChannels[channel] += amount
		}
		if kind == "expense" {
			out.Categories[category] += amount
		}
		out.Channels[channel] += amount
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out.Balance = out.Income - out.Expense
	return out, nil
}

var _ = time.Now

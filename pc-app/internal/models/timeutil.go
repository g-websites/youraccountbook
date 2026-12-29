package models

import (
	"database/sql"
	"strings"
	"time"
)

// 数据库 DATETIME 列由 SQLAlchemy 以 "YYYY-MM-DD HH:MM:SS.ffffff"（本地时间）存储；
// 接口输出按 Python datetime.isoformat() / str(datetime) 口径格式化。

const layoutDB = "2006-01-02 15:04:05.999999999"

// NowDB 返回当前本地时间的数据库字符串表示。
func NowDB() string {
	return time.Now().Format("2006-01-02 15:04:05.000000")
}

// NowISO 返回当前本地时间的 ISO 字符串（对应 datetime.now().isoformat()）。
func NowISO() string {
	return FormatISO(time.Now())
}

// FormatISO 对应 Python datetime.isoformat()：微秒为 0 时省略小数部分。
func FormatISO(t time.Time) string {
	if t.Nanosecond()/1000 == 0 {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format("2006-01-02T15:04:05.000000")
}

// FormatSpace 对应 Python str(datetime)：空格分隔，微秒为 0 时省略小数部分。
func FormatSpace(t time.Time) string {
	if t.Nanosecond()/1000 == 0 {
		return t.Format("2006-01-02 15:04:05")
	}
	return t.Format("2006-01-02 15:04:05.000000")
}

// ParseDB 解析数据库中存储的时间文本（兼容带/不带微秒、T 分隔与 RFC3339）。
func ParseDB(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02",
	}
	for _, l := range layouts {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// DBToISO 把数据库时间文本转为 isoformat 字符串（空值返回 ""）。
func DBToISO(s string) string {
	if s == "" {
		return ""
	}
	if t, ok := ParseDB(s); ok {
		return FormatISO(t)
	}
	return s
}

// DBToSpace 把数据库时间文本转为 str(datetime) 风格字符串（空值返回 ""）。
func DBToSpace(s string) string {
	if s == "" {
		return ""
	}
	if t, ok := ParseDB(s); ok {
		return FormatSpace(t)
	}
	return s
}

// DBToMsgTime 对应 AI 聊天记录 created_at.strftime("%Y-%m-%d %H:%M:%S")。
func DBToMsgTime(s string) string {
	if s == "" {
		return ""
	}
	if t, ok := ParseDB(s); ok {
		return t.Format("2006-01-02 15:04:05")
	}
	return s
}

// NilIfEmpty 空串返回 nil（用于扫描可空列）。
func NullStr(s sql.NullString) string {
	if s.Valid {
		return s.String
	}
	return ""
}

// NowTimeDB 返回当前本地时间的时分秒字符串。
func NowTimeDB() string { return time.Now().Format("15:04:05") }

// NormalizeTimeOfDay 规范化记账时间，支持 HH:mm 与 HH:mm:ss；空串合法并返回空。
func NormalizeTimeOfDay(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", true
	}
	if len(v) == 5 {
		v += ":00"
	}
	if len(v) != 8 {
		return "", false
	}
	t, err := time.Parse("15:04:05", v)
	if err != nil {
		return "", false
	}
	return t.Format("15:04:05"), true
}

// TimePartDB 从数据库时间戳中提取 HH:mm:ss，非法/缺失时回退 00:00:00。
func TimePartDB(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "T", " "))
	if len(s) >= 19 {
		if t, ok := NormalizeTimeOfDay(s[11:19]); ok && t != "" {
			return t
		}
	}
	return "00:00:00"
}

// TxOccurredAt 返回一笔明细的记账时间戳：日期 + 明细时间，时间缺失时回退创建时间的时分秒。
func TxOccurredAt(date, timeStr, createdAt string) string {
	t, ok := NormalizeTimeOfDay(timeStr)
	if !ok || t == "" {
		t = TimePartDB(createdAt)
	}
	return strings.TrimSpace(date) + " " + t
}

package api

import (
	"net/url"
	"os"
	"strconv"
)

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func readFileBytes(path string) ([]byte, error) { return os.ReadFile(path) }

func escapeQuery(s string) string { return url.QueryEscape(s) }

func containsAny(v any, target string) bool {
	list, ok := v.([]any)
	if !ok {
		return false
	}
	for _, it := range list {
		if s, ok := it.(string); ok && s == target {
			return true
		}
	}
	return false
}

func equalStrs(v any, want []string) bool {
	list, ok := v.([]any)
	if !ok || len(list) != len(want) {
		return false
	}
	for i, it := range list {
		if s, ok := it.(string); !ok || s != want[i] {
			return false
		}
	}
	return true
}

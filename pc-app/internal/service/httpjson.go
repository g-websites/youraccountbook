package service

import (
	"encoding/json"
	"errors"
	"net/http"
)

// WriteJSON 统一 JSON 响应输出（对应 FastAPI JSONResponse）。
func WriteJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"detail":"响应序列化失败"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// WriteError 把业务错误按 {"detail": "..."} 口径写回（与 FastAPI HTTPException 一致）。
func WriteError(w http.ResponseWriter, err error) {
	status := 500
	detail := "服务器内部错误"
	var he *HTTPError
	if errors.As(err, &he) {
		status = he.Status
		detail = he.Detail
	} else if err != nil {
		detail = err.Error()
	}
	WriteJSON(w, status, map[string]string{"detail": detail})
}

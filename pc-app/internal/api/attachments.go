package api

import (
	"net/http"

	"accountbook/internal/models"
	"accountbook/internal/service"
)

func (s *Server) listTransactionAttachments(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.GetTransactionAttachments(id)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) addTransactionAttachments(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	var in models.AttachmentIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.AddTransactionAttachmentsFromFiles(id, in.Paths)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) deleteAttachment(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if err := s.Svc.DeleteAttachment(id); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, map[string]any{"ok": true})
}

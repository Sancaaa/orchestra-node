package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"k3s-manager/internal/store"
)

func (h *Handler) ChangeOwnPassword(w http.ResponseWriter, r *http.Request) {
	me, _ := userFromContext(r)
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !h.confirmPassword(w, r, req.Current) {
		return
	}
	if err := store.SetPassword(h.db, me.ID, req.New); err != nil {
		if errors.Is(err, store.ErrInvalidPassword) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		slog.Error("change password", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	ended, err := store.DeleteOtherSessions(h.db, me.ID, sessionToken(r))
	if err != nil {
		slog.Error("revoke other sessions", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	auditDetail(w, fmt.Sprintf("changed own password (%d other sessions ended)", ended))
	writeJSON(w, http.StatusOK, map[string]any{"ended": ended})
}

func (h *Handler) MySessions(w http.ResponseWriter, r *http.Request) {
	me, _ := userFromContext(r)
	list, err := store.ListSessions(h.db, me.ID, h.now())
	if err != nil {
		slog.Error("list sessions", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	currentHash := store.TokenID(sessionToken(r))
	type sessionView struct {
		store.Session
		Current bool `json:"current"`
	}
	out := make([]sessionView, len(list))
	for i, s := range list {
		out[i] = sessionView{Session: s, Current: s.TokenHash == currentHash}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func (h *Handler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	me, _ := userFromContext(r)
	rowID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "There is no such session.")
		return
	}
	deleted, err := store.DeleteSessionByRowID(h.db, me.ID, rowID)
	if err != nil {
		slog.Error("revoke session", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "There is no such session.")
		return
	}
	auditDetail(w, fmt.Sprintf("revoked session #%d", rowID))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) RevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	me, _ := userFromContext(r)
	ended, err := store.DeleteOtherSessions(h.db, me.ID, sessionToken(r))
	if err != nil {
		slog.Error("revoke other sessions", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	auditDetail(w, fmt.Sprintf("revoked %d other sessions", ended))
	writeJSON(w, http.StatusOK, map[string]any{"ended": ended})
}

func (h *Handler) ResetOwnTOTP(w http.ResponseWriter, r *http.Request) {
	me, _ := userFromContext(r)
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !h.confirmPasswordAndTOTP(w, r, req.Password, req.Code) {
		return
	}
	if err := store.ResetTOTP(h.db, me.ID); err != nil {
		slog.Error("reset own TOTP", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	setSessionCookie(w, "", -1)
	auditDetail(w, "reset own authenticator (sessions ended)")
	w.WriteHeader(http.StatusNoContent)
}

package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"k3s-manager/internal/store"
)

func (h *Handler) ListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := store.ListUsers(h.db)
	if err != nil {
		slog.Error("list users", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (h *Handler) CreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if !readBody(w, r, &req) {
		return
	}
	u, err := store.CreateUser(h.db, req.Username, req.Password, req.Role)
	if err != nil {
		h.writeUserError(w, "create user", err)
		return
	}
	auditDetail(w, fmt.Sprintf("user %s (%s)", u.Username, u.Role))
	writeJSON(w, http.StatusCreated, u)
}

func (h *Handler) SetUserRole(w http.ResponseWriter, r *http.Request) {
	me, _ := userFromContext(r)
	target, ok := h.loadTargetUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if target.ID == me.ID {
		writeError(w, http.StatusConflict, "You cannot change your own role. Ask another admin.")
		return
	}
	if err := store.SetRole(h.db, target.ID, req.Role); err != nil {
		h.writeUserError(w, "set user role", err)
		return
	}
	auditDetail(w, fmt.Sprintf("user %s: %s -> %s", target.Username, target.Role, req.Role))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ResetUserPassword(w http.ResponseWriter, r *http.Request) {
	me, _ := userFromContext(r)
	target, ok := h.loadTargetUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if target.ID == me.ID {
		writeError(w, http.StatusConflict, "Change your own password on your Profile page.")
		return
	}
	if err := store.SetPassword(h.db, target.ID, req.Password); err != nil {
		h.writeUserError(w, "reset user password", err)
		return
	}
	if err := store.DeleteUserSessions(h.db, target.ID); err != nil {
		slog.Error("delete user sessions", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	auditDetail(w, fmt.Sprintf("reset password for %s (sessions ended)", target.Username))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ResetUserTOTP(w http.ResponseWriter, r *http.Request) {
	me, _ := userFromContext(r)
	target, ok := h.loadTargetUser(w, r)
	if !ok {
		return
	}
	if target.ID == me.ID {
		writeError(w, http.StatusConflict, "Reset your own authenticator on your Profile page.")
		return
	}
	if err := store.ResetTOTP(h.db, target.ID); err != nil {
		h.writeUserError(w, "reset user authenticator", err)
		return
	}
	auditDetail(w, fmt.Sprintf("reset authenticator for %s (sessions ended)", target.Username))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) DisableUser(w http.ResponseWriter, r *http.Request) {
	me, _ := userFromContext(r)
	target, ok := h.loadTargetUser(w, r)
	if !ok {
		return
	}
	if target.ID == me.ID {
		writeError(w, http.StatusConflict, "You cannot disable yourself.")
		return
	}
	if err := store.SetDisabled(h.db, target.ID, true); err != nil {
		h.writeUserError(w, "disable user", err)
		return
	}
	auditDetail(w, fmt.Sprintf("disabled user %s (sessions ended)", target.Username))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) EnableUser(w http.ResponseWriter, r *http.Request) {
	target, ok := h.loadTargetUser(w, r)
	if !ok {
		return
	}
	if err := store.SetDisabled(h.db, target.ID, false); err != nil {
		h.writeUserError(w, "enable user", err)
		return
	}
	auditDetail(w, fmt.Sprintf("enabled user %s", target.Username))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) loadTargetUser(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "There is no such user.")
		return store.User{}, false
	}
	u, err := store.GetUser(h.db, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "There is no such user.")
		return store.User{}, false
	}
	if err != nil {
		slog.Error("load user", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return store.User{}, false
	}
	return u, true
}

func (h *Handler) writeUserError(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, store.ErrLastAdmin), errors.Is(err, store.ErrUsernameTaken):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrInvalidUsername), errors.Is(err, store.ErrInvalidPassword), errors.Is(err, store.ErrInvalidRole):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "There is no such user.")
	default:
		slog.Error(what, "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
	}
}

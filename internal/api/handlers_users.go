package api

import (
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/internal/store"
)

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	items, err := s.repo.ListUsers(r.Context())
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if items == nil {
		items = []store.User{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	name, err := auth.NormalizeUsername(body.Username)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	role := strings.ToUpper(strings.TrimSpace(body.Role))
	if !auth.ValidRole(role) {
		writeErr(w, http.StatusBadRequest, "role must be ADMIN, OPERATOR, or VIEWER")
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.repo.CreateUser(r.Context(), name, hash, role); err != nil {
		s.mapStore(w, err)
		return
	}
	user, err := s.repo.GetUser(r.Context(), name)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "user.create", user.Username)
	writeJSON(w, http.StatusCreated, user)
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Role     string `json:"role"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	cur, err := s.repo.GetUserByID(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	role := strings.ToUpper(strings.TrimSpace(body.Role))
	if role == "" {
		role = cur.Role
	}
	if !auth.ValidRole(role) {
		writeErr(w, http.StatusBadRequest, "role must be ADMIN, OPERATOR, or VIEWER")
		return
	}
	hash := ""
	if body.Password != "" {
		hash, err = auth.HashPassword(body.Password)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	user, err := s.repo.UpdateUser(r.Context(), id, hash, role)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "user.update", user.Username)
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	cur, err := s.repo.GetUserByID(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if err := s.repo.DeleteUser(r.Context(), id); err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "user.delete", cur.Username)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	claims, ok := userFrom(r.Context())
	if !ok {
		writeErr(w, http.StatusUnauthorized, "login required")
		return
	}
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	user, err := s.repo.GetUser(r.Context(), claims.Sub)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if err := auth.CheckPassword(user.PasswordHash, body.CurrentPassword); err != nil {
		writeErr(w, http.StatusUnauthorized, "current password is wrong")
		return
	}
	hash, err := auth.HashPassword(body.NewPassword)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.repo.UpdateUser(r.Context(), user.ID, hash, user.Role); err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "user.password", user.Username)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) limitLogin(r *http.Request, username string) (bool, error) {
	if s.state == nil {
		return false, nil
	}
	ipLimit, accountLimit, window := s.loginIPLimit, s.loginAccountLimit, s.loginWindow
	if ipLimit <= 0 {
		ipLimit = 30
	}
	if accountLimit <= 0 {
		accountLimit = 10
	}
	if window <= 0 {
		window = time.Minute
	}
	ip := clientIP(r)
	if ip != "" {
		ok, err := s.state.Allow(r.Context(), "login:ip:"+ip, ipLimit, window)
		if err != nil || !ok {
			return !ok, err
		}
	}
	account := strings.ToLower(strings.TrimSpace(username))
	if account != "" {
		ok, err := s.state.Allow(r.Context(), "login:user:"+account, accountLimit, window)
		if err != nil || !ok {
			return !ok, err
		}
	}
	return false, nil
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return host
}

func (s *Server) audit(r *http.Request, action, target string) {
	claims, _ := userFrom(r.Context())
	s.log.Info("audit",
		"audit", true,
		"actor", claims.Sub,
		"role", claims.Role,
		"action", action,
		"target", target,
	)
}

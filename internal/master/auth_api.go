package master

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/vexpaas/vexpaas/internal/auth"
	"github.com/vexpaas/vexpaas/internal/model"
)

type ctxKeySession struct{}

func sessionFromContext(ctx context.Context) *model.Session {
	s, _ := ctx.Value(ctxKeySession{}).(*model.Session)
	return s
}

func (s *Server) registerAuthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/login", s.handleAuthLogin)
	mux.HandleFunc("GET /api/v1/auth/me", s.handleAuthMe)
	mux.HandleFunc("POST /api/v1/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("POST /api/v1/auth/logout-all", s.handleAuthLogoutAll)
	mux.HandleFunc("POST /api/v1/auth/change-password", s.handleAuthChangePassword)
	mux.HandleFunc("GET /api/v1/auth/sessions", s.handleAuthListSessions)
	mux.HandleFunc("DELETE /api/v1/auth/sessions/{id}", s.handleAuthRevokeSession)

	mux.HandleFunc("GET /api/v1/users", s.handleListUsers)
	mux.HandleFunc("POST /api/v1/users", s.handleCreateUser)
	mux.HandleFunc("DELETE /api/v1/users/{id}", s.handleDeleteUser)
}

// authMiddleware enforces OWASP session authentication, automatic session rotation,
// CSRF verification on mutating requests, and strict no-store cache headers on /api/v1/*.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Security response headers
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

		if !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			next.ServeHTTP(w, r)
			return
		}

		// OWASP Session Management: prevent browser/proxy caching of authenticated API responses
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
		w.Header().Set("Pragma", "no-cache")

		// Public auth endpoints
		if r.URL.Path == "/api/v1/auth/login" || r.URL.Path == "/api/v1/auth/me" {
			next.ServeHTTP(w, r)
			return
		}

		rawToken := auth.ExtractSessionCookie(r)
		sess, rotatedToken, ok := s.auth.ValidateSession(rawToken)
		if !ok {
			writeErr(w, http.StatusUnauthorized, auth.ErrSessionInvalid.Error())
			return
		}
		if rotatedToken != "" {
			auth.SetSessionCookie(w, r, rotatedToken)
		}

		// Enforce CSRF token on all state-changing HTTP methods
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			csrfHeader := r.Header.Get(auth.CSRFHeaderName)
			if !s.auth.ValidateCSRF(sess, csrfHeader) {
				writeErr(w, http.StatusForbidden, auth.ErrCSRFInvalid.Error())
				return
			}
		}

		ctx := context.WithValue(r.Context(), ctxKeySession{}, sess)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid login request")
		return
	}

	priorToken := auth.ExtractSessionCookie(r)
	rawToken, sess, user, err := s.auth.Login(
		body.Username,
		body.Password,
		auth.ClientIP(r),
		r.UserAgent(),
		priorToken,
	)
	if err != nil {
		if errors.Is(err, auth.ErrRateLimited) {
			writeErr(w, http.StatusTooManyRequests, err.Error())
			return
		}
		// Generic anti-enumeration 401 message per OWASP Authentication Cheat Sheet
		writeErr(w, http.StatusUnauthorized, auth.ErrInvalidCredentials.Error())
		return
	}

	auth.SetSessionCookie(w, r, rawToken)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user.Public(),
		"csrf_token":    sess.CSRFToken,
		"session": model.SessionPublic{
			ID:             sess.ID,
			IPAddress:      sess.IPAddress,
			UserAgent:      sess.UserAgent,
			Current:        true,
			CreatedAt:      sess.CreatedAt,
			LastActivityAt: sess.LastActivityAt,
			ExpiresAt:      sess.ExpiresAt,
		},
	})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	rawToken := auth.ExtractSessionCookie(r)
	sess, rotatedToken, ok := s.auth.ValidateSession(rawToken)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"authenticated": false,
		})
		return
	}
	if rotatedToken != "" {
		auth.SetSessionCookie(w, r, rotatedToken)
	}
	user, uOk := s.store.GetUserByID(sess.UserID)
	if !uOk {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"authenticated": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user.Public(),
		"csrf_token":    sess.CSRFToken,
		"session": model.SessionPublic{
			ID:             sess.ID,
			IPAddress:      sess.IPAddress,
			UserAgent:      sess.UserAgent,
			Current:        true,
			CreatedAt:      sess.CreatedAt,
			LastActivityAt: sess.LastActivityAt,
			ExpiresAt:      sess.ExpiresAt,
		},
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.Logout(auth.ExtractSessionCookie(r))
	auth.ClearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAuthLogoutAll(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if sess != nil {
		_ = s.auth.LogoutAllSessions(sess.UserID)
	}
	auth.ClearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAuthChangePassword(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, auth.ErrSessionInvalid.Error())
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}

	newRawToken, newSess, err := s.auth.ChangePassword(sess, body.CurrentPassword, body.NewPassword)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	// Renew session cookie with newly rotated session ID
	auth.SetSessionCookie(w, r, newRawToken)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"csrf_token": newSess.CSRFToken,
		"session_id": newSess.ID,
	})
}

func (s *Server) handleAuthListSessions(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, auth.ErrSessionInvalid.Error())
		return
	}
	list := s.store.ListSessionsForUser(sess.UserID)
	out := make([]model.SessionPublic, 0, len(list))
	for _, item := range list {
		out = append(out, model.SessionPublic{
			ID:             item.ID,
			IPAddress:      item.IPAddress,
			UserAgent:      item.UserAgent,
			Current:        item.TokenHash == sess.TokenHash,
			CreatedAt:      item.CreatedAt,
			LastActivityAt: item.LastActivityAt,
			ExpiresAt:      item.ExpiresAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAuthRevokeSession(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, auth.ErrSessionInvalid.Error())
		return
	}
	id := r.PathValue("id")
	if err := s.store.DeleteSessionByIDForUser(sess.UserID, id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if id == sess.ID {
		auth.ClearSessionCookie(w, r)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

// --- Admin User Management ---

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if sess == nil || sess.Role != "admin" {
		writeErr(w, http.StatusForbidden, auth.ErrForbidden.Error())
		return
	}
	users := s.store.ListUsers()
	out := make([]model.UserPublic, 0, len(users))
	for _, u := range users {
		out = append(out, u.Public())
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if sess == nil || sess.Role != "admin" {
		writeErr(w, http.StatusForbidden, auth.ErrForbidden.Error())
		return
	}
	var body struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	u, err := s.auth.CreateUser(body.Username, body.Email, body.Password, body.Role)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, u.Public())
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if sess == nil || sess.Role != "admin" {
		writeErr(w, http.StatusForbidden, auth.ErrForbidden.Error())
		return
	}
	id := r.PathValue("id")
	if id == sess.UserID {
		writeErr(w, http.StatusBadRequest, "cannot delete your own active admin account")
		return
	}
	if err := s.store.DeleteUser(id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

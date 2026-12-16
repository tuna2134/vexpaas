package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/vexpaas/vexpaas/internal/model"
	"github.com/vexpaas/vexpaas/internal/store"
)

const (
	// Generic non-fingerprinting session cookie name per OWASP Session Management Cheat Sheet.
	SessionCookieName = "sid"
	CSRFHeaderName    = "X-CSRF-Token"

	// Session lifecycle timeouts per OWASP Session Management Cheat Sheet.
	SessionIdleTimeout     = 30 * time.Minute
	SessionAbsoluteTimeout = 12 * time.Hour
	SessionRotationPeriod  = 2 * time.Hour
	SessionActivityTouch   = 30 * time.Second

	// Account lockout & throttling per OWASP Authentication Cheat Sheet.
	LockoutThreshold      = 5
	LockoutWindow         = 15 * time.Minute
	LockoutBaseDuration   = 5 * time.Minute
	LockoutMaxDuration    = 30 * time.Minute
	IPRateLimitWindow     = 5 * time.Minute
	IPRateLimitMaxAttemps = 30
)

var (
	// Generic anti-enumeration login failure message per OWASP Authentication Cheat Sheet.
	ErrInvalidCredentials = errors.New("Invalid username or password.")
	ErrRateLimited        = errors.New("Too many login attempts. Please try again later.")
	ErrSessionInvalid     = errors.New("Authentication required.")
	ErrCSRFInvalid        = errors.New("Invalid or missing CSRF token.")
	ErrForbidden          = errors.New("Admin privileges required.")
)

type Service struct {
	store *store.Store

	ipMu       sync.Mutex
	ipAttempts map[string][]time.Time
}

func NewService(st *store.Store) *Service {
	return &Service{
		store:      st,
		ipAttempts: make(map[string][]time.Time),
	}
}

// StartReaper periodically removes expired or idle sessions from bbolt.
func (s *Service) StartReaper(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if n := s.store.PurgeExpiredSessions(SessionIdleTimeout); n > 0 {
					log.Printf("[auth] purged %d expired session(s) from bbolt", n)
				}
			}
		}
	}()
}

// BootstrapAdmin ensures the initial "admin" user exists in bbolt.
// If envPassword (from ADMIN_BOOTSTRAP_PASSWORD) is provided, it is used to bootstrap the admin password.
// Otherwise, on first run, a CSPRNG 24-character password is generated and logged once.
func (s *Service) BootstrapAdmin(envPassword string) (generatedPassword string, err error) {
	existing, ok := s.store.GetUserByUsername("admin")
	if ok {
		if envPassword != "" && existing.BootstrapManaged {
			if len(envPassword) > MaxPasswordBytes {
				return "", ErrPasswordTooLong
			}
			if !VerifyPassword(envPassword, existing.PasswordHash) {
				hash, err := HashPassword(envPassword)
				if err != nil {
					return "", err
				}
				existing.PasswordHash = hash
				existing.FailedLoginCount = 0
				existing.LockedUntil = nil
				existing.FirstFailedAt = nil
				if err := s.store.UpdateUser(existing); err != nil {
					return "", err
				}
				// Revoke existing sessions when bootstrap password rotates
				_ = s.store.RevokeUserSessions(existing.ID, "")
				log.Printf("[auth] synced bootstrap admin password from ADMIN_BOOTSTRAP_PASSWORD")
			}
		}
		return "", nil
	}

	pw := envPassword
	fromEnv := pw != ""
	if !fromEnv {
		pw, err = GenerateRandomPassword(24)
		if err != nil {
			return "", fmt.Errorf("generate admin bootstrap password: %w", err)
		}
		generatedPassword = pw
	} else {
		if len(pw) > MaxPasswordBytes {
			return "", ErrPasswordTooLong
		}
		if len(pw) < MinPasswordLength {
			log.Printf("[auth] WARNING: ADMIN_BOOTSTRAP_PASSWORD is shorter than OWASP recommended %d characters", MinPasswordLength)
		}
	}

	hash, err := HashPassword(pw)
	if err != nil {
		return "", fmt.Errorf("hash admin bootstrap password: %w", err)
	}

	adminUser := &model.User{
		ID:               "usr-" + uuid.NewString(),
		Username:         "admin",
		Email:            "admin@vexpaas.local",
		Role:             "admin",
		PasswordHash:     hash,
		BootstrapManaged: true,
		CreatedAt:        time.Now().UTC(),
	}
	if err := s.store.CreateUser(adminUser); err != nil {
		return "", fmt.Errorf("create bootstrap admin user: %w", err)
	}

	if fromEnv {
		log.Printf("[auth] bootstrapped 'admin' user in bbolt using ADMIN_BOOTSTRAP_PASSWORD")
	} else {
		log.Printf("[auth] ====================================================================")
		log.Printf("[auth] Initial 'admin' user created (ADMIN_BOOTSTRAP_PASSWORD was not set)")
		log.Printf("[auth] Username : admin")
		log.Printf("[auth] Password : %s", generatedPassword)
		log.Printf("[auth] ====================================================================")
	}
	return generatedPassword, nil
}

// Login authenticates a user with OWASP anti-enumeration, timing equalization,
// per-IP rate limiting, per-account exponential lockout, and fresh session ID generation.
func (s *Service) Login(username, password, ipAddr, userAgent, priorRawToken string) (string, *model.Session, *model.User, error) {
	if !s.allowIPAttempt(ipAddr) {
		log.Printf("[auth] rate limit exceeded for login from ip=%s", ipAddr)
		return "", nil, nil, ErrRateLimited
	}

	// Prevent session fixation: always invalidate any previous session cookie on login attempt.
	if priorRawToken != "" {
		_ = s.store.DeleteSessionByTokenHash(HashToken(priorRawToken))
	}

	cleanUser := strings.TrimSpace(username)
	if cleanUser == "" || password == "" || len(password) > MaxPasswordBytes {
		VerifyDummy(password)
		log.Printf("[auth] login failed (empty/oversized input) ip=%s", ipAddr)
		return "", nil, nil, ErrInvalidCredentials
	}

	user, found := s.store.GetUserByUsername(cleanUser)
	if !found {
		// Timing equalization: execute Argon2id even when user does not exist
		VerifyDummy(password)
		log.Printf("[auth] login failed (unknown user=%q) ip=%s", cleanUser, ipAddr)
		return "", nil, nil, ErrInvalidCredentials
	}

	now := time.Now().UTC()
	if user.Disabled {
		VerifyDummy(password)
		log.Printf("[auth] login blocked (disabled user=%q) ip=%s", user.Username, ipAddr)
		return "", nil, nil, ErrInvalidCredentials
	}

	if user.LockedUntil != nil && now.Before(*user.LockedUntil) {
		VerifyDummy(password)
		log.Printf("[auth] login blocked (locked user=%q until=%s) ip=%s", user.Username, user.LockedUntil.Format(time.RFC3339), ipAddr)
		return "", nil, nil, ErrInvalidCredentials
	}

	if !VerifyPassword(password, user.PasswordHash) {
		s.recordFailedLogin(user, now, ipAddr)
		return "", nil, nil, ErrInvalidCredentials
	}

	// Successful login: reset failure counters & create brand-new high-entropy session
	user.FailedLoginCount = 0
	user.FirstFailedAt = nil
	user.LockedUntil = nil
	user.LockoutEscalations = 0
	user.LastLoginAt = &now
	_ = s.store.UpdateUser(user)

	rawToken, sess, err := s.createSession(user, ipAddr, userAgent)
	if err != nil {
		return "", nil, nil, err
	}
	log.Printf("[auth] login succeeded user=%q role=%s session=%s ip=%s", user.Username, user.Role, sess.ID, ipAddr)
	return rawToken, sess, user, nil
}

func (s *Service) recordFailedLogin(user *model.User, now time.Time, ipAddr string) {
	if user.FirstFailedAt == nil || now.Sub(*user.FirstFailedAt) > LockoutWindow {
		user.FirstFailedAt = &now
		user.FailedLoginCount = 1
	} else {
		user.FailedLoginCount++
	}

	if user.FailedLoginCount >= LockoutThreshold {
		user.LockoutEscalations++
		dur := LockoutBaseDuration << minInt(user.LockoutEscalations-1, 3)
		if dur > LockoutMaxDuration {
			dur = LockoutMaxDuration
		}
		until := now.Add(dur)
		user.LockedUntil = &until
		user.FailedLoginCount = 0
		user.FirstFailedAt = nil
		log.Printf("[auth] ACCOUNT LOCKED user=%q duration=%s ip=%s", user.Username, dur, ipAddr)
	} else {
		log.Printf("[auth] login failed (bad password) user=%q failures=%d/%d ip=%s", user.Username, user.FailedLoginCount, LockoutThreshold, ipAddr)
	}
	_ = s.store.UpdateUser(user)
}

func (s *Service) createSession(user *model.User, ipAddr, userAgent string) (string, *model.Session, error) {
	rawToken, err := generateOpaqueToken(32) // 256 bits of CSPRNG entropy
	if err != nil {
		return "", nil, err
	}
	csrfToken, err := generateOpaqueToken(32)
	if err != nil {
		return "", nil, err
	}

	now := time.Now().UTC()
	sess := &model.Session{
		ID:             "ses-" + uuid.NewString(),
		TokenHash:      HashToken(rawToken),
		UserID:         user.ID,
		Username:       user.Username,
		Role:           user.Role,
		CSRFToken:      csrfToken,
		IPAddress:      ipAddr,
		UserAgent:      truncate(userAgent, 200),
		CreatedAt:      now,
		LastActivityAt: now,
		LastRotatedAt:  now,
		ExpiresAt:      now.Add(SessionAbsoluteTimeout),
	}
	if err := s.store.SaveSession(sess); err != nil {
		return "", nil, err
	}
	return rawToken, sess, nil
}

// ValidateSession checks idle timeout, absolute timeout, and user status in bbolt.
// Automatically rotates the session token if SessionRotationPeriod has elapsed.
func (s *Service) ValidateSession(rawToken string) (*model.Session, string, bool) {
	if rawToken == "" || len(rawToken) < 20 || len(rawToken) > 256 {
		return nil, "", false
	}
	hash := HashToken(rawToken)
	sess, ok := s.store.GetSessionByTokenHash(hash)
	if !ok {
		return nil, "", false
	}

	now := time.Now().UTC()
	// Enforce absolute and idle timeouts
	if now.After(sess.ExpiresAt) || now.Sub(sess.LastActivityAt) > SessionIdleTimeout {
		_ = s.store.DeleteSessionByTokenHash(hash)
		return nil, "", false
	}

	// Ensure user still exists and is not disabled
	user, uOk := s.store.GetUserByID(sess.UserID)
	if !uOk || user.Disabled {
		_ = s.store.DeleteSessionByTokenHash(hash)
		return nil, "", false
	}
	sess.Role = user.Role
	sess.Username = user.Username

	// Automatic session ID renewal / rotation every SessionRotationPeriod
	var rotatedToken string
	if now.Sub(sess.LastRotatedAt) >= SessionRotationPeriod {
		newRaw, err := generateOpaqueToken(32)
		if err == nil {
			oldHash := sess.TokenHash
			sess.TokenHash = HashToken(newRaw)
			sess.LastRotatedAt = now
			sess.LastActivityAt = now
			if err := s.store.SaveSession(sess); err == nil {
				_ = s.store.DeleteSessionByTokenHash(oldHash)
				rotatedToken = newRaw
			}
		}
	} else if now.Sub(sess.LastActivityAt) >= SessionActivityTouch {
		sess.LastActivityAt = now
		_ = s.store.SaveSession(sess)
	}

	return sess, rotatedToken, true
}

func (s *Service) Logout(rawToken string) {
	if rawToken == "" {
		return
	}
	hash := HashToken(rawToken)
	if sess, ok := s.store.GetSessionByTokenHash(hash); ok {
		log.Printf("[auth] logout user=%q session=%s", sess.Username, sess.ID)
	}
	_ = s.store.DeleteSessionByTokenHash(hash)
}

func (s *Service) LogoutAllSessions(userID string) error {
	log.Printf("[auth] revoking all sessions for user_id=%s", userID)
	return s.store.RevokeUserSessions(userID, "")
}

// ChangePassword requires current password verification (OWASP re-authentication),
// enforces password strength policy, revokes all other sessions, and rotates the active session ID.
func (s *Service) ChangePassword(sess *model.Session, currentPassword, newPassword string) (string, *model.Session, error) {
	user, ok := s.store.GetUserByID(sess.UserID)
	if !ok {
		return "", nil, ErrSessionInvalid
	}
	if !VerifyPassword(currentPassword, user.PasswordHash) {
		log.Printf("[auth] password change failed (invalid current password) user=%q", user.Username)
		return "", nil, errors.New("Current password is incorrect.")
	}
	if err := ValidatePassword(newPassword, user.Username); err != nil {
		return "", nil, err
	}
	if VerifyPassword(newPassword, user.PasswordHash) {
		return "", nil, errors.New("New password must differ from current password.")
	}

	newHash, err := HashPassword(newPassword)
	if err != nil {
		return "", nil, err
	}
	user.PasswordHash = newHash
	user.BootstrapManaged = false
	if err := s.store.UpdateUser(user); err != nil {
		return "", nil, err
	}

	// Revoke ALL sessions for this user and issue a fresh rotated session (OWASP)
	_ = s.store.RevokeUserSessions(user.ID, "")
	newRaw, newSess, err := s.createSession(user, sess.IPAddress, sess.UserAgent)
	if err != nil {
		return "", nil, err
	}
	log.Printf("[auth] password changed & all prior sessions revoked for user=%q", user.Username)
	return newRaw, newSess, nil
}

func (s *Service) CreateUser(username, email, password, role string) (*model.User, error) {
	username = strings.TrimSpace(username)
	if len(username) < 3 || len(username) > 64 {
		return nil, errors.New("username must be between 3 and 64 characters")
	}
	if err := ValidatePassword(password, username); err != nil {
		return nil, err
	}
	if role != "admin" && role != "member" {
		role = "member"
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	u := &model.User{
		ID:           "usr-" + uuid.NewString(),
		Username:     username,
		Email:        strings.TrimSpace(email),
		Role:         role,
		PasswordHash: hash,
		CreatedAt:    time.Now().UTC(),
	}
	if err := s.store.CreateUser(u); err != nil {
		return nil, err
	}
	log.Printf("[auth] created user=%q role=%s id=%s", u.Username, u.Role, u.ID)
	return u, nil
}

func (s *Service) ValidateCSRF(sess *model.Session, token string) bool {
	if sess == nil || token == "" || sess.CSRFToken == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(sess.CSRFToken), []byte(token)) == 1
}

// --- Cookie & Request Helpers ---

func SetSessionCookie(w http.ResponseWriter, r *http.Request, rawToken string) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   IsSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(SessionAbsoluteTimeout.Seconds()),
	})
}

func ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   IsSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
	w.Header().Set("Clear-Site-Data", `"cookies", "storage"`)
}

func ExtractSessionCookie(r *http.Request) string {
	c, err := r.Cookie(SessionCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

func IsSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func ClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		return strings.TrimSpace(first)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateOpaqueToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Service) allowIPAttempt(ip string) bool {
	now := time.Now()
	cutoff := now.Add(-IPRateLimitWindow)

	s.ipMu.Lock()
	defer s.ipMu.Unlock()

	list := s.ipAttempts[ip]
	kept := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= IPRateLimitMaxAttemps {
		s.ipAttempts[ip] = kept
		return false
	}
	kept = append(kept, now)
	s.ipAttempts[ip] = kept
	return true
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

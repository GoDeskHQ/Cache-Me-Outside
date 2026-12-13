package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/auth"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

func (s *Server) sendCode(r *http.Request, u *store.User, purpose, subject string) (string, error) {
	code := auth.Code6()
	id, err := s.DB.CreateEmailCode(r.Context(), u.ID, purpose, auth.Hash(code), codeTTL)
	if err != nil {
		return "", err
	}
	body := fmt.Sprintf("Your Cache Me Outside code is %s. It expires in 10 minutes. If you did not request it, you can ignore this email.", code)
	if err := s.Mailer.Send(r.Context(), u.Email, subject, body); err != nil {
		s.Log.Warn("mail send failed", "purpose", purpose)
		return id, err
	}
	return id, nil
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email      string `json:"email"`
		Password   string `json:"password"`
		SMSConsent bool   `json:"sms_consent"`
		Phone      string `json:"phone"`
	}
	if !decode(w, r, &in) {
		return
	}
	email := config.NormalizeEmail(in.Email)
	if !validEmail(email) {
		writeErr(w, http.StatusBadRequest, "a valid email is required")
		return
	}
	if err := auth.CheckPassword(in.Password); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.SMSConsent && !phoneRe.MatchString(in.Phone) {
		writeErr(w, http.StatusBadRequest, "a phone number in +E.164 form is required for text messages")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	// Everyone registers as a regular user; admin is granted only after the
	// configured admin email is verified.
	u := &store.User{Email: email, PasswordHash: hash, Role: "user"}
	if err := s.DB.CreateUser(r.Context(), u); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, http.StatusConflict, "an account with this email already exists")
			return
		}
		s.storeErr(w, err)
		return
	}
	if in.SMSConsent {
		if err := s.DB.SetSMSConsent(r.Context(), u.ID, true, s.clientIP(r), in.Phone); err != nil {
			s.storeErr(w, err)
			return
		}
	}
	vid, _ := s.sendCode(r, u, "verify", "Verify your Cache Me Outside email")
	u, _ = s.DB.UserByID(r.Context(), u.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "verification_id": vid})
}

func (s *Server) verifyEmail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email          string `json:"email"`
		VerificationID string `json:"verification_id"`
		Code           string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	u, err := s.DB.UserByEmail(r.Context(), config.NormalizeEmail(in.Email))
	if err == nil {
		_, err = s.DB.CheckEmailCode(r.Context(), in.VerificationID, u.ID, "verify", func(h string) bool { return auth.Equal(h, auth.Hash(in.Code)) })
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid or expired code")
		return
	}
	role := u.Role
	email := config.NormalizeEmail(u.Email)
	if email == s.Cfg.AdminEmail && email != config.ForbiddenAdminEmail {
		role = "admin"
	}
	if err := s.DB.SetUserFlags(r.Context(), u.ID, role, true, u.TwoFA); err != nil {
		s.storeErr(w, err)
		return
	}
	u, _ = s.DB.UserByID(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func (s *Server) resendVerification(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	out := map[string]any{"ok": true}
	if u, err := s.DB.UserByEmail(r.Context(), config.NormalizeEmail(in.Email)); err == nil && !u.EmailVerified {
		if id, err := s.sendCode(r, u, "verify", "Verify your Cache Me Outside email"); err == nil {
			out["verification_id"] = id
		}
	}
	writeJSON(w, http.StatusOK, out) // same answer for unknown emails
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u *store.User, issueToken bool, tokenName string) {
	via := "session"
	if issueToken {
		via = "token"
	}
	s.record(r, u, "", "auth.login", "", "ok", map[string]any{"via": via})
	if issueToken {
		if tokenName == "" {
			tokenName = "cli"
		}
		tok, h := auth.NewToken(tokenPrefix)
		t, err := s.DB.CreateAPIToken(r.Context(), u.ID, tokenName, h, time.Now().Add(90*24*time.Hour).Unix())
		if err != nil {
			s.storeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"user": u, "token": tok, "token_info": t})
		return
	}
	sid, h := auth.NewToken("")
	csrf := auth.RandomHex(24)
	exp := time.Now().Add(sessionTTL)
	if err := s.DB.CreateSession(r.Context(), h, u.ID, csrf, exp.Unix()); err != nil {
		s.storeErr(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: sid, Path: "/", Expires: exp, HttpOnly: true, Secure: s.Cfg.SecureCookies, SameSite: http.SameSiteLaxMode})
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "csrf_token": csrf})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email      string `json:"email"`
		Password   string `json:"password"`
		IssueToken bool   `json:"issue_token"`
		TokenName  string `json:"token_name"`
	}
	if !decode(w, r, &in) {
		return
	}
	u, err := s.DB.UserByEmail(r.Context(), config.NormalizeEmail(in.Email))
	if err != nil {
		auth.Equalize(in.Password)
		s.record(r, nil, in.Email, "auth.login", "", "failed", map[string]any{"reason": "credentials"})
		writeErr(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	if !auth.VerifyPassword(u.PasswordHash, in.Password) || u.Disabled {
		s.record(r, u, "", "auth.login", "", "failed", map[string]any{"reason": "credentials"})
		writeErr(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	if u.TwoFA {
		id, err := s.sendCode(r, u, "login", "Your Cache Me Outside sign-in code")
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "could not send the sign-in code; try again later")
			return
		}
		s.record(r, u, "", "auth.2fa_challenge", "", "ok", nil)
		writeJSON(w, http.StatusAccepted, map[string]any{"two_factor_required": true, "challenge_id": id})
		return
	}
	s.startSession(w, r, u, in.IssueToken, in.TokenName)
}

func (s *Server) login2FA(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email       string `json:"email"`
		ChallengeID string `json:"challenge_id"`
		Code        string `json:"code"`
		IssueToken  bool   `json:"issue_token"`
		TokenName   string `json:"token_name"`
	}
	if !decode(w, r, &in) {
		return
	}
	u, err := s.DB.UserByEmail(r.Context(), config.NormalizeEmail(in.Email))
	if err == nil {
		_, err = s.DB.CheckEmailCode(r.Context(), in.ChallengeID, u.ID, "login", func(h string) bool { return auth.Equal(h, auth.Hash(in.Code)) })
	}
	if err != nil || u.Disabled {
		s.record(r, nil, in.Email, "auth.2fa_verify", "", "failed", nil)
		writeErr(w, http.StatusUnauthorized, "invalid or expired code")
		return
	}
	s.record(r, u, "", "auth.2fa_verify", "", "ok", nil)
	s.startSession(w, r, u, in.IssueToken, in.TokenName)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		_ = s.DB.DeleteSession(r.Context(), auth.Hash(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.Cfg.SecureCookies, SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(ctxKey{}).(*principal)
	out := map[string]any{"user": p.User, "is_admin": IsAdmin(p.User)}
	if p.CSRF != "" {
		out["csrf_token"] = p.CSRF // lets the web app resume a session after a reload
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SMSConsent *bool   `json:"sms_consent"`
		Phone      *string `json:"phone"`
	}
	if !decode(w, r, &in) {
		return
	}
	u := userFrom(r)
	consent, phone := u.SMSConsent, u.Phone
	if in.Phone != nil {
		phone = strings.TrimSpace(*in.Phone)
		if phone != "" && !phoneRe.MatchString(phone) {
			writeErr(w, http.StatusBadRequest, "phone must be in +E.164 form")
			return
		}
	}
	if in.SMSConsent != nil {
		consent = *in.SMSConsent
	}
	if consent && phone == "" {
		writeErr(w, http.StatusBadRequest, "a phone number is required to opt in to text messages")
		return
	}
	if err := s.DB.SetSMSConsent(r.Context(), u.ID, consent, s.clientIP(r), phone); err != nil {
		s.storeErr(w, err)
		return
	}
	u, _ = s.DB.UserByID(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func (s *Server) get2FA(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"enabled": userFrom(r).TwoFA, "method": "email", "available": s.Mailer.Configured()})
}

func (s *Server) put2FA(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &in) {
		return
	}
	u := userFrom(r)
	if in.Enabled && !s.Mailer.Configured() {
		writeErr(w, http.StatusConflict, "email delivery is not configured, so email two-factor cannot be turned on")
		return
	}
	if in.Enabled && !u.EmailVerified {
		writeErr(w, http.StatusConflict, "verify your email before turning on two-factor")
		return
	}
	if err := s.DB.SetUserFlags(r.Context(), u.ID, u.Role, u.EmailVerified, in.Enabled); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": in.Enabled, "method": "email"})
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	ts, err := s.DB.ListAPITokens(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": ts})
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name    string `json:"name"`
		TTLDays int    `json:"ttl_days"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.TTLDays == 0 {
		in.TTLDays = 90
	}
	if in.Name == "" || len(in.Name) > 64 || in.TTLDays < 1 || in.TTLDays > 365 {
		writeErr(w, http.StatusBadRequest, "name (1-64 chars) and ttl_days (1-365) required")
		return
	}
	tok, h := auth.NewToken(tokenPrefix)
	t, err := s.DB.CreateAPIToken(r.Context(), userFrom(r).ID, in.Name, h, time.Now().Add(time.Duration(in.TTLDays)*24*time.Hour).Unix())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"token": tok, "token_info": t, "note": "shown once; store it securely"})
}

func (s *Server) deleteToken(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.DeleteAPIToken(r.Context(), userFrom(r).ID, r.PathValue("id")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// forgotPassword emails a reset code to a verified account. The answer is the
// same for unknown emails so it cannot be used to discover accounts.
func (s *Server) forgotPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	if u, err := s.DB.UserByEmail(r.Context(), config.NormalizeEmail(in.Email)); err == nil && u.EmailVerified && !u.Disabled {
		_, _ = s.sendCode(r, u, "reset", "Reset your Cache Me Outside password")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// resetPassword sets a new password with an emailed code and signs the
// account out everywhere.
func (s *Server) resetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := auth.CheckPassword(in.Password); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	u, err := s.DB.UserByEmail(r.Context(), config.NormalizeEmail(in.Email))
	if err == nil {
		_, err = s.DB.CheckEmailCode(r.Context(), "", u.ID, "reset", func(h string) bool { return auth.Equal(h, auth.Hash(strings.TrimSpace(in.Code))) })
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid or expired code")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if err := s.DB.SetPassword(r.Context(), u.ID, hash); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r, u, u.Email, "auth.password_reset", u.ID, "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

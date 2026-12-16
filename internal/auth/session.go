package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"
)

type Manager struct {
	Secret string
	Secure bool
}

// PasswordSession derives a binding that invalidates sessions after a password change.
func (m Manager) PasswordSession(hash string) string {
	return m.sign("purecho:password-session:" + hash)
}

func (m Manager) sign(value string) string {
	mac := hmac.New(sha256.New, []byte(m.Secret))
	mac.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (m Manager) CookieValue(name, value string) string {
	value = name + ":" + value
	return base64.RawURLEncoding.EncodeToString([]byte(value)) + "." + m.sign(value)
}
func (m Manager) Set(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: m.CookieValue(name, value), Path: "/", HttpOnly: true, Secure: m.Secure, SameSite: http.SameSiteLaxMode, MaxAge: maxAge, Expires: time.Now().Add(time.Duration(maxAge) * time.Second)})
}
func (m Manager) Get(r *http.Request, name string) string {
	c, e := r.Cookie(name)
	if e != nil {
		return ""
	}
	a := strings.SplitN(c.Value, ".", 2)
	if len(a) != 2 {
		return ""
	}
	b, e := base64.RawURLEncoding.DecodeString(a[0])
	if e != nil || !hmac.Equal([]byte(a[1]), []byte(m.sign(string(b)))) {
		return ""
	}
	value, ok := strings.CutPrefix(string(b), name+":")
	if !ok {
		return ""
	}
	return value
}
func (m Manager) Clear(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: m.Secure, SameSite: http.SameSiteLaxMode})
}
func (m Manager) NewToken() string {
	b := make([]byte, 24)
	if _, e := rand.Read(b); e != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func (m Manager) CSRFToken(r *http.Request) string {
	if v := m.Get(r, "purecho_csrf"); v != "" {
		return v
	}
	return ""
}

package apiserver

import (
	"bytes"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	"github.com/DarlingGoose/credentials/user"
)

var loginPage = template.Must(template.New("login").Parse(`<!doctype html><html lang="en"><meta charset="utf-8"><title>Sign in to LMA</title><h1>Sign in to LMA</h1>{{if .Error}}<p role="alert">{{.Error}}</p>{{end}}{{if .ChallengeID}}<form method="post"><input type="hidden" name="next" value="{{.Next}}"><input type="hidden" name="session_id" value="{{.ChallengeID}}"><label>Authenticator code <input name="totp_code" inputmode="numeric" autocomplete="one-time-code" required></label><button type="submit">Verify</button></form>{{else}}<form method="post"><input type="hidden" name="next" value="{{.Next}}"><label>Username <input name="username" autocomplete="username" required></label><label>Password <input type="password" name="password" autocomplete="current-password" required></label><button type="submit">Sign in</button></form>{{end}}</html>`))

func browserLogin(login DurableLoginService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next := r.URL.Query().Get("next")
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			if err := r.ParseForm(); err != nil {
				http.Error(w, "invalid form", http.StatusBadRequest)
				return
			}
			next = r.PostForm.Get("next")
		}
		if !strings.HasPrefix(next, "authorize?") || len(next) > 2048 {
			http.Error(w, "invalid return path", http.StatusBadRequest)
			return
		}
		callback, err := url.Parse(next)
		if err != nil || callback.Path != "authorize" || callback.Host != "" || callback.Scheme != "" {
			http.Error(w, "invalid return path", http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodPost {
			if challengeID := strings.TrimSpace(r.PostForm.Get("session_id")); challengeID != "" {
				payload, _ := json.Marshal(user.TOTPLoginRequest{
					SessionID: challengeID,
					TOTPCode:  r.PostForm.Get("totp_code"),
				})
				totpReq := r.Clone(r.Context())
				totpReq.Body = ioNopCloser{bytes.NewReader(payload)}
				recorder := httptest.NewRecorder()
				login.LoginTOTPHandler(recorder, totpReq)
				if recorder.Code == http.StatusOK {
					for _, cookie := range recorder.Result().Cookies() {
						http.SetCookie(w, cookie)
					}
					http.Redirect(w, r, next, http.StatusSeeOther)
					return
				}
				renderLogin(w, next, challengeID, "Invalid or expired authenticator code.")
				return
			}

			payload, _ := json.Marshal(user.LoginRequest{Username: r.PostForm.Get("username"), Password: r.PostForm.Get("password")})
			loginReq := r.Clone(r.Context())
			loginReq.Body = ioNopCloser{bytes.NewReader(payload)}
			recorder := httptest.NewRecorder()
			login.LoginPasswordHandler(recorder, loginReq)
			if recorder.Code == http.StatusOK {
				for _, cookie := range recorder.Result().Cookies() {
					http.SetCookie(w, cookie)
				}
				http.Redirect(w, r, next, http.StatusSeeOther)
				return
			}
			if recorder.Code == http.StatusAccepted {
				var challenge struct {
					SessionID string `json:"sessionId"`
				}
				if err := json.Unmarshal(recorder.Body.Bytes(), &challenge); err == nil && challenge.SessionID != "" {
					renderLogin(w, next, challenge.SessionID, "")
					return
				}
				renderLogin(w, next, "", "TOTP challenge could not be started.")
				return
			}
			renderLogin(w, next, "", "Invalid username or password.")
			return
		}
		renderLogin(w, next, "", "")
	}
}

type ioNopCloser struct{ *bytes.Reader }

func (ioNopCloser) Close() error { return nil }

func renderLogin(w http.ResponseWriter, next, challengeID, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	_ = loginPage.Execute(w, struct{ Next, ChallengeID, Error string }{next, challengeID, message})
}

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

var loginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Sign in to LMA — Local Model Anywhere</title>
<style>
  :root {
    --bg: #f3f5f4; --surface: #fbfcfb; --muted-bg: #e8ecea;
    --border: rgba(27,32,34,.16); --text: #1b2022; --muted: #515d5a;
    --primary: #2d6a57; --primary-hover: #225243; --on-primary: #ffffff;
    --danger-bg: rgba(185,28,28,.08); --danger-text: #b91c1c; --danger-border: rgba(185,28,28,.22);
    --shadow: 0 2px 6px rgba(27,32,34,.05), 0 14px 32px rgba(27,32,34,.08);
  }
  @media (prefers-color-scheme: dark) {
    :root {
      --bg: #151719; --surface: #202428; --muted-bg: #1a1d20;
      --border: rgba(231,233,231,.16); --text: #e7e9e7; --muted: #a8b1b0;
      --primary: #8ac6ac; --primary-hover: #a0d4be; --on-primary: #151719;
      --danger-bg: rgba(248,113,113,.12); --danger-text: #fca5a5; --danger-border: rgba(248,113,113,.28);
      --shadow: 0 4px 12px rgba(0,0,0,.32), 0 18px 42px rgba(0,0,0,.38);
    }
  }
  * { box-sizing: border-box; }
  body {
    margin: 0; min-height: 100vh; display: flex; align-items: center; justify-content: center;
    padding: 1.25rem; background: var(--bg); color: var(--text);
    font-family: ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
    line-height: 1.5;
  }
  .card {
    width: 100%; max-width: 24rem; background: var(--surface);
    border: 1px solid var(--border); border-radius: 0.9rem;
    box-shadow: var(--shadow); padding: 1.75rem;
  }
  .badge {
    display: inline-flex; align-items: center;
    font-size: 0.75rem; font-weight: 600; color: var(--primary);
    background: var(--muted-bg); padding: 0.25rem 0.6rem; border-radius: 999px;
    margin-bottom: 0.85rem;
  }
  h1 { margin: 0 0 0.4rem; font-size: 1.35rem; font-weight: 650; letter-spacing: -0.015em; }
  .sub { margin: 0 0 1.25rem; font-size: 0.875rem; color: var(--muted); }
  .alert {
    margin: 0 0 1rem; padding: 0.65rem 0.85rem; border-radius: 0.55rem;
    background: var(--danger-bg); color: var(--danger-text); border: 1px solid var(--danger-border);
    font-size: 0.8125rem;
  }
  form { display: flex; flex-direction: column; gap: 0.9rem; }
  label { display: flex; flex-direction: column; gap: 0.35rem; font-size: 0.8125rem; font-weight: 500; }
  input {
    width: 100%; padding: 0.55rem 0.75rem; border-radius: 0.5rem;
    border: 1px solid var(--border); background: var(--bg); color: var(--text);
    font: inherit; font-size: 0.9rem;
  }
  input:focus { outline: 2px solid var(--primary); outline-offset: 1px; border-color: var(--primary); }
  button {
    width: 100%; cursor: pointer; font: inherit; font-size: 0.9rem; font-weight: 600;
    padding: 0.65rem 1rem; border-radius: 0.55rem; border: none;
    background: var(--primary); color: var(--on-primary); margin-top: 0.25rem;
  }
  button:hover { background: var(--primary-hover); }
  button:focus-visible { outline: 2px solid var(--primary); outline-offset: 2px; }
</style>
</head>
<body>
  <main class="card">
    <div class="badge">Local Model Anywhere</div>
    <h1>Sign in to LMA</h1>
    <p class="sub">Sign in to approve your CLI device connection.</p>
    {{if .Error}}<p class="alert" role="alert">{{.Error}}</p>{{end}}
    {{if .ChallengeID}}
    <form method="post">
      <input type="hidden" name="next" value="{{.Next}}">
      <input type="hidden" name="session_id" value="{{.ChallengeID}}">
      <label>Authenticator code
        <input name="totp_code" inputmode="numeric" autocomplete="one-time-code" placeholder="6-digit code" autofocus required>
      </label>
      <button type="submit">Verify</button>
    </form>
    {{else}}
    <form method="post">
      <input type="hidden" name="next" value="{{.Next}}">
      <label>Username
        <input name="username" autocomplete="username" placeholder="Enter username" autofocus required>
      </label>
      <label>Password
        <input type="password" name="password" autocomplete="current-password" placeholder="Enter password" required>
      </label>
      <button type="submit">Sign in</button>
    </form>
    {{end}}
  </main>
</body>
</html>`))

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

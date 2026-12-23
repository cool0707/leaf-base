package httpapi

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coreos/go-oidc/v3/oidc/oidctest"

	"github.com/cool0707/leaf-base/internal/extauth"
	"github.com/cool0707/leaf-base/internal/service"
)

// idp はテスト用の認証サーバー。edit でIDトークンの中身を変えられる。
type idp struct {
	*httptest.Server
	edit     func(map[string]any)
	key      *rsa.PrivateKey
	verifier string
	nonce    string
}

func newIDP(t *testing.T) *idp {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	meta := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k", Algorithm: "RS256"}}}
	p := &idp{key: key, edit: func(map[string]any) {}}
	mux := http.NewServeMux()
	mux.Handle("/", meta)
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		p.verifier = r.FormValue("code_verifier")
		c := map[string]any{"iss": p.URL, "aud": "leaf", "sub": "alice", "nonce": p.nonce, "exp": time.Now().Add(time.Hour).Unix(),
			"email": "alice@example.com", "name": "Alice"}
		p.edit(c)
		b, _ := json.Marshal(c)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"x","token_type":"Bearer","id_token":%q}`, oidctest.SignIDToken(p.key, "k", "RS256", string(b)))
	})
	p.Server = httptest.NewServer(mux)
	meta.SetIssuer(p.URL)
	t.Cleanup(p.Close)
	return p
}

func TestOIDC(t *testing.T) {
	svc, err := service.Open(t.Context(), service.Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if err := svc.Setup(t.Context(), svc.SetupToken(), "admin@example.com", "管理者", "correct horse"); err != nil {
		t.Fatal(err)
	}
	p := newIDP(t)
	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	defer srv.Close()
	o, err := extauth.NewOIDC(extauth.OIDCConfig{Issuer: p.URL, ClientID: "leaf", Scopes: []string{"openid"}}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	h = New(svc, fstest.MapFS{"index.html": {Data: []byte("<html>")}}, false, Auth{OIDC: o, OIDCLabel: "会社", PublicURL: srv.URL}, nil)

	browser := func() *http.Client {
		jar, _ := cookiejar.New(nil)
		return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	do := func(c *http.Client, method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	// start は認証サーバーへ移動し、戻り先のパスを返す。
	start := func(c *http.Client, link bool) string {
		t.Helper()
		status, b := do(c, "POST", "/api/auth/oidc", fmt.Sprintf(`{"link":%v}`, link))
		var v struct{ URL string }
		json.Unmarshal([]byte(b), &v)
		u, err := url.Parse(v.URL)
		if status != 200 || err != nil {
			t.Fatal(status, b)
		}
		q := u.Query()
		if q.Get("redirect_uri") != srv.URL+extauth.CallbackPath || q.Get("code_challenge_method") != "S256" {
			t.Fatal(v.URL)
		}
		p.nonce = q.Get("nonce")
		return extauth.CallbackPath + "?code=c&state=" + q.Get("state")
	}
	me := func(c *http.Client) string {
		t.Helper()
		_, b := do(c, "GET", "/api/me", "")
		var v struct{ Email string }
		json.Unmarshal([]byte(b), &v)
		return v.Email
	}

	alice := browser()
	back := start(alice, false)
	if status, b := do(alice, "GET", back, ""); status != 303 || me(alice) != "alice@example.com" || len(p.verifier) < 43 {
		t.Fatal(status, b)
	}
	if status, _ := do(alice, "GET", back, ""); status != 400 { // 戻り先のURLは1回しか使えない
		t.Fatal(status)
	}
	// 他人が始めたログインの戻り先を開かされても、その人としてログインしない
	victim := browser()
	if status, _ := do(victim, "GET", start(browser(), false), ""); status != 400 || me(victim) != "" {
		t.Fatal(status)
	}
	start(victim, false)
	if status, b := do(victim, "GET", extauth.CallbackPath+"?code=c&state=x", ""); status != 400 || me(victim) != "" {
		t.Fatal(status, b)
	}

	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	good := p.key
	for name, edit := range map[string]func(map[string]any){
		"nonce": func(c map[string]any) { c["nonce"] = "x" },
		"aud":   func(c map[string]any) { c["aud"] = "other" },
		"iss":   func(c map[string]any) { c["iss"] = "https://evil.example" },
		"exp":   func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() },
		"署名":    func(map[string]any) { p.key = other },
	} {
		c := browser()
		p.edit = edit
		if status, _ := do(c, "GET", start(c, false), ""); status != 502 || me(c) != "" {
			t.Errorf("%s: %d", name, status)
		}
		p.key = good
	}

	// ログイン中の管理者への連携。始めたときのログインが切れていれば連携しない
	p.edit = func(c map[string]any) { c["sub"], c["email"] = "boss", "boss@example.com" }
	admin := browser()
	if status, _ := do(admin, "GET", start(admin, true), ""); status != 401 {
		t.Fatal(status)
	}
	do(admin, "POST", "/api/login", `{"email":"admin@example.com","password":"correct horse"}`)
	if status, b := do(admin, "GET", start(admin, true), ""); status != 303 {
		t.Fatal(status, b)
	}
	c := browser()
	if do(c, "GET", start(c, false), ""); me(c) != "admin@example.com" {
		t.Fatal(me(c))
	}
	// 認証サーバーからのエラーは、内容をそのまま画面に出さない
	if status, b := do(c, "GET", strings.Replace(start(c, false), "code=c", "error=x&error_description=<script>", 1), ""); status != 403 || strings.Contains(b, "script") {
		t.Fatal(status, b)
	}
}

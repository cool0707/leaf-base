package extauth

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/cool0707/leaf-base/internal/service"
)

const CallbackPath = "/api/auth/oidc/callback"

// OIDC は認可コードフロー(PKCE付き)で本人を確認する。
type OIDC struct {
	cfg      OIDCConfig
	redirect string
	client   *http.Client

	mu       sync.Mutex
	provider *oidc.Provider
}

func NewOIDC(cfg OIDCConfig, publicURL string) (*OIDC, error) {
	t, err := tlsConfig(cfg.CAFile)
	if err != nil {
		return nil, fmt.Errorf("oidc.caFile: %w", err)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = t
	return &OIDC{cfg: cfg, redirect: publicURL + CallbackPath, client: &http.Client{Timeout: networkTimeout, Transport: tr}}, nil
}

func unavailable(err error) error {
	slog.Error("OIDCで認証できません", "error", err)
	return &service.Error{Code: service.CodeUnavailable, Message: "認証サーバーで確認できませんでした。時間をおいて試すか、管理者に連絡してください"}
}

// setup は最初に使うときに認証サーバーの情報を取る。認証サーバーが止まっていても leaf-base は起動できるようにするため。
func (o *OIDC) setup() (*oidc.Provider, *oauth2.Config, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider == nil {
		// この文脈は後の公開鍵の取得にも使われるので、リクエストの文脈は渡さない
		p, err := oidc.NewProvider(oidc.ClientContext(context.Background(), o.client), o.cfg.Issuer)
		if err != nil {
			return nil, nil, unavailable(err)
		}
		o.provider = p
	}
	return o.provider, &oauth2.Config{ClientID: o.cfg.ClientID, ClientSecret: o.cfg.ClientSecret, RedirectURL: o.redirect,
		Endpoint: o.provider.Endpoint(), Scopes: o.cfg.Scopes}, nil
}

// Start は認証サーバーのURLと、戻ってきたときに照合する値を返す。
// 値は始めたブラウザの HttpOnly Cookie に預け、他人が始めたログインを押し付けられないようにする。
func (o *OIDC) Start() (url, flow string, err error) {
	_, conf, err := o.setup()
	if err != nil {
		return "", "", err
	}
	state, nonce, verifier := rand.Text(), rand.Text(), oauth2.GenerateVerifier()
	return conf.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), state + "." + nonce + "." + verifier, nil
}

// Finish は認証サーバーから戻ってきたリクエストを検証する。
func (o *OIDC) Finish(r *http.Request, flow string) (id service.Identity, err error) {
	expired := &service.Error{Code: service.CodeInvalid, Message: "ログインの手続きが途中で切れました。もう一度お試しください"}
	parts := strings.Split(flow, ".")
	q := r.URL.Query()
	if len(parts) != 3 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(parts[0])) != 1 {
		return id, expired
	}
	if e := q.Get("error"); e != "" {
		slog.Warn("認証サーバーがログインを拒否しました", "error", e, "description", q.Get("error_description"))
		return id, &service.Error{Code: service.CodeForbidden, Message: "認証サーバーでログインできませんでした。もう一度試すか、管理者に連絡してください"}
	}
	provider, conf, err := o.setup()
	if err != nil {
		return id, err
	}
	ctx := oidc.ClientContext(r.Context(), o.client)
	token, err := conf.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(parts[2]))
	if err != nil {
		return id, unavailable(err)
	}
	raw, _ := token.Extra("id_token").(string)
	idt, err := provider.Verifier(&oidc.Config{ClientID: o.cfg.ClientID}).Verify(ctx, raw)
	if err != nil {
		return id, unavailable(err)
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(parts[1])) != 1 {
		return id, unavailable(errors.New("nonce が一致しません"))
	}
	type claims struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Username string `json:"preferred_username"`
		UPN      string `json:"upn"` // AD FS
	}
	var c claims
	if err := idt.Claims(&c); err != nil {
		return id, unavailable(err)
	}
	if c.Email == "" && provider.UserInfoEndpoint() != "" { // IDトークンに載せない認証サーバーもある
		info, err := provider.UserInfo(ctx, oauth2.StaticTokenSource(token))
		if err != nil || info.Subject != idt.Subject {
			slog.Warn("UserInfo を取得できません", "error", err)
		} else {
			var more claims
			if err := info.Claims(&more); err != nil {
				return id, unavailable(err)
			}
			c = claims{more.Email, cmp.Or(c.Name, more.Name), cmp.Or(c.Username, more.Username), cmp.Or(c.UPN, more.UPN)}
		}
	}
	for _, alt := range []string{c.Username, c.UPN} {
		if c.Email == "" && strings.Contains(alt, "@") {
			c.Email = alt
		}
	}
	return service.Identity{Provider: service.ProviderOIDC, Issuer: idt.Issuer, Subject: idt.Subject, Email: c.Email, Name: cmp.Or(c.Name, c.Username)}, nil
}

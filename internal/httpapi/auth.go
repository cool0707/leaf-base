package httpapi

import (
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strings"

	"github.com/cool0707/leaf-base/internal/extauth"
	"github.com/cool0707/leaf-base/internal/service"
)

// Auth はログイン画面に出す、社内の認証基盤でのログイン方法。使わないものは空にする。
type Auth struct {
	OIDC      *extauth.OIDC
	OIDCLabel string
	PublicURL string // OIDCの戻り先。Cookieを引き継ぐため、このアドレスで開いてからログインを始める
	ADLabel   string
}

const flowCookie = "leaf_oidc"

func (a Auth) methods() map[string]any {
	out := map[string]any{}
	if a.OIDC != nil {
		out["oidc"] = map[string]string{"label": a.OIDCLabel, "url": a.PublicURL}
	}
	if a.ADLabel != "" {
		out["ad"] = map[string]string{"label": a.ADLabel}
	}
	return out
}

func (h *api) setExternalCookie(w http.ResponseWriter, token string) {
	h.setCookie(w, token, int(service.ExternalSessionTTL.Seconds()))
}

func (h *api) setFlowCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: flowCookie, Value: value, Path: extauth.CallbackPath, MaxAge: maxAge,
		HttpOnly: true, Secure: h.secureCookie, SameSite: http.SameSiteLaxMode})
}

func (h *api) loginAD(w http.ResponseWriter, r *http.Request) (any, error) {
	in, err := body[struct{ Username, Password string }](r)
	if err != nil {
		return nil, err
	}
	token, err := h.svc.LoginDirectory(r.Context(), in.Username, in.Password)
	if err != nil {
		return nil, err
	}
	h.setExternalCookie(w, token)
	return nil, nil
}

func (h *api) linkAD(w http.ResponseWriter, r *http.Request, a service.Actor) (any, error) {
	in, err := body[struct{ Username, Password string }](r)
	if err != nil {
		return nil, err
	}
	token, err := h.svc.LinkDirectory(r.Context(), a, in.Username, in.Password)
	if err != nil {
		return nil, err
	}
	h.setExternalCookie(w, token)
	return nil, nil
}

// startOIDC は認証サーバーのURLを返す。link なら、戻ってきたときにログイン中の利用者へ連携する。
func (h *api) startOIDC(w http.ResponseWriter, r *http.Request) (any, error) {
	in, err := body[struct{ Link bool }](r)
	if err != nil {
		return nil, err
	}
	if h.auth.OIDC == nil {
		return nil, &service.Error{Code: service.CodeNotFound, Message: "ログイン方法が見つかりません"}
	}
	url, flow, err := h.auth.OIDC.Start()
	if err != nil {
		return nil, err
	}
	mode := "login:"
	if in.Link {
		mode = "link:"
	}
	h.setFlowCookie(w, mode+flow, 600)
	return map[string]string{"url": url}, nil
}

// finishOIDC は認証サーバーからブラウザが戻ってくる先。APIと違い、結果は画面で返す。
func (h *api) finishOIDC(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer") // URLに認可コードが含まれる
	token, err := h.completeOIDC(r)
	h.setFlowCookie(w, "", -1)
	if err == nil {
		h.setExternalCookie(w, token)
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	var e *service.Error
	if !errors.As(err, &e) {
		slog.Error("内部エラー", "path", r.URL.Path, "error", err)
		e = &service.Error{Message: "サーバー内部でエラーが発生しました"}
	}
	status, ok := statusOf[e.Code]
	if !ok {
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	errorPage.Execute(w, e.Message)
}

func (h *api) completeOIDC(r *http.Request) (string, error) {
	if h.auth.OIDC == nil {
		return "", &service.Error{Code: service.CodeNotFound, Message: "ログイン方法が見つかりません"}
	}
	var value string
	if c, err := r.Cookie(flowCookie); err == nil {
		value = c.Value
	}
	flow, link := strings.CutPrefix(value, "link:")
	if !link {
		flow, _ = strings.CutPrefix(value, "login:")
	}
	id, err := h.auth.OIDC.Finish(r, flow)
	if err != nil {
		return "", err
	}
	if !link {
		return h.svc.LoginExternal(r.Context(), id)
	}
	a, err := h.actor(r)
	if err != nil {
		return "", err
	}
	return h.svc.LinkExternal(r.Context(), a, id)
}

var errorPage = template.Must(template.New("").Parse(`<!DOCTYPE html>
<html lang="ja"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>ログインできませんでした - leaf-base</title>
<body style="max-width:32rem;margin:15vh auto;padding:0 1rem;font-family:sans-serif;line-height:1.7">
<h1 style="font-size:1.25rem">ログインできませんでした</h1><p>{{.}}</p><p><a href="/">leaf-base に戻る</a></p>
`))

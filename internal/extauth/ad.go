package extauth

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"time"

	"crypto/tls"

	"github.com/go-ldap/ldap/v3"

	"github.com/cool0707/leaf-base/internal/service"
)

// AD は、入力されたIDとパスワードをドメインコントローラーに確認してもらう(LDAPバインド)。
// パスワードはその場で使うだけで、保存もログ出力もしない。検索も本人の権限で行うため、サービス用アカウントは要らない。
type AD struct {
	cfg ADConfig
	tls *tls.Config
}

func NewAD(cfg ADConfig) (*AD, error) {
	t, err := tlsConfig(cfg.CAFile)
	if err != nil {
		return nil, fmt.Errorf("ad.caFile: %w", err)
	}
	return &AD{cfg, t}, nil
}

// Account は入力をログオン名(sAMAccountName)にそろえる。
// UPN(alice@corp.example)は、同じ人に別の名前ができて失敗回数の制限をすり抜けられるため受け付けない。
func (d *AD) Account(input string) (string, error) {
	bad := func(msg string) (string, error) {
		return "", &service.Error{Code: service.CodeInvalid, Message: msg}
	}
	name := strings.TrimSpace(input)
	if domain, rest, ok := strings.Cut(name, `\`); ok {
		if !strings.EqualFold(domain, d.cfg.Domain) {
			return bad("このドメインのアカウントではログインできません")
		}
		name = rest
	}
	if strings.Contains(name, "@") {
		return bad("Windowsにログオンするときのユーザー名を、@以降を付けずに入力してください")
	}
	if name == "" || len(name) > 256 || strings.ContainsAny(name, `"/\[]:;|=,+*?<>`) || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		return bad("ユーザー名の形式が正しくありません")
	}
	return name, nil
}

var adErrorCode = regexp.MustCompile(`\bdata ([0-9a-f]+)\b`)

// bindError はバインドの失敗を、利用者に見せる内容に置き換える。
func bindError(account string, err error) error {
	if !ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
		return err
	}
	code := ""
	if m := adErrorCode.FindStringSubmatch(err.Error()); m != nil {
		code = m[1]
	}
	reason := map[string]string{ // パスワードが合っているときにだけ返る理由
		"530": "この時間帯はログインが許可されていません",
		"531": "このアカウントは、サーバーからのログインが許可されていません",
		"532": "パスワードの期限が切れています。Windowsで変更してからログインしてください",
		"533": "このアカウントは無効です",
		"701": "アカウントの有効期限が切れています",
		"773": "パスワードの変更が必要です。Windowsで変更してからログインしてください",
	}[code]
	if reason != "" {
		slog.Info("ADがログインを拒否しました", "account", account, "code", code)
		return &service.Error{Code: service.CodeForbidden, Message: reason}
	}
	if code == "775" { // 有無を推測されないよう、画面では区別しない
		slog.Warn("ADでアカウントがロックされています", "account", account)
	}
	return service.ErrBadCredentials
}

func (d *AD) dial() (*ldap.Conn, error) {
	var errs []error
	for _, u := range d.cfg.URLs {
		c, err := ldap.DialURL(u, ldap.DialWithTLSDialer(d.tls, &net.Dialer{Timeout: networkTimeout / 2}))
		if err == nil {
			c.SetTimeout(networkTimeout)
			return c, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", u, err))
	}
	return nil, errors.Join(errs...)
}

// Authenticate は account(Account の戻り値)の本人確認をする。
func (d *AD) Authenticate(ctx context.Context, account, password string) (service.Identity, error) {
	if password == "" || len(password) > 1024 { // 空のパスワードは匿名バインドになり、成功してしまう
		return service.Identity{}, service.ErrBadCredentials
	}
	id, err := d.authenticate(ctx, account, password)
	var shown *service.Error
	if err != nil && !errors.Is(err, service.ErrBadCredentials) && !errors.As(err, &shown) {
		slog.Error("ADで認証できません", "error", err)
		err = &service.Error{Code: service.CodeUnavailable, Message: "Windowsの認証サーバーで確認できませんでした。時間をおいて試すか、管理者に連絡してください"}
	}
	return id, err
}

func (d *AD) authenticate(ctx context.Context, account, password string) (id service.Identity, err error) {
	c, err := d.dial()
	if err != nil {
		return id, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if err := c.Bind(d.cfg.Domain+`\`+account, password); err != nil {
		return id, bindError(account, err)
	}

	// 信頼関係のある別ドメインの同名の人と取り違えないよう、接続先が自分のドメインであることと、
	// 「誰として認証されたか」をサーバーに確かめてから、その名前で検索する。
	who, err := c.WhoAmI(nil)
	if err != nil {
		return id, err
	}
	domain, name, ok := strings.Cut(strings.TrimPrefix(who.AuthzID, "u:"), `\`)
	if !ok || !strings.EqualFold(domain, d.cfg.Domain) {
		return id, fmt.Errorf("認証された名前 %q が ad.domain と一致しません", who.AuthzID)
	}
	root, err := one(c, "", ldap.ScopeBaseObject, "(objectClass=*)", "defaultNamingContext", "configurationNamingContext")
	if err != nil {
		return id, err
	}
	base := root.GetAttributeValue("defaultNamingContext")
	ref, err := one(c, "CN=Partitions,"+root.GetAttributeValue("configurationNamingContext"), ldap.ScopeSingleLevel,
		"(nCName="+ldap.EscapeFilter(base)+")", "nETBIOSName")
	if err != nil {
		return id, err
	}
	if got := ref.GetAttributeValue("nETBIOSName"); !strings.EqualFold(got, d.cfg.Domain) {
		return id, fmt.Errorf("接続先のドメインは %q で、ad.domain と一致しません", got)
	}
	user, err := one(c, base, ldap.ScopeWholeSubtree, "(&(objectCategory=person)(objectClass=user)(sAMAccountName="+ldap.EscapeFilter(name)+"))",
		"objectGUID", "mail", "displayName", "userPrincipalName")
	if err != nil {
		return id, err
	}
	guid := user.GetRawAttributeValue("objectGUID")
	if len(guid) != 16 {
		return id, errors.New("objectGUID を読めません")
	}
	if g := d.cfg.RequiredGroup; g != "" { // 1.2.840.113556.1.4.1941 は入れ子のグループもたどる指定
		_, err := one(c, user.DN, ldap.ScopeBaseObject, "(memberOf:1.2.840.113556.1.4.1941:="+ldap.EscapeFilter(g)+")", "objectGUID")
		if errors.Is(err, errNotOne) {
			slog.Info("ad.requiredGroup に入っていないためログインを拒否しました", "account", name)
			return id, &service.Error{Code: service.CodeForbidden, Message: "leaf-base の利用が許可されていません。管理者に連絡してください"}
		}
		if err != nil {
			return id, err
		}
	}
	id = service.Identity{Provider: service.ProviderAD, Issuer: "ad", Subject: hex.EncodeToString(guid),
		Email: user.GetAttributeValue("mail"), Name: user.GetAttributeValue("displayName")}
	if id.Email == "" {
		id.Email = user.GetAttributeValue("userPrincipalName")
	}
	if id.Name == "" {
		id.Name = name
	}
	return id, nil
}

var errNotOne = errors.New("該当する項目が1件に決まりません")

func one(c *ldap.Conn, base string, scope int, filter string, attrs ...string) (*ldap.Entry, error) {
	res, err := c.Search(ldap.NewSearchRequest(base, scope, ldap.NeverDerefAliases, 2, int(networkTimeout/time.Second), false, filter, attrs, nil))
	if err != nil {
		return nil, fmt.Errorf("%s の検索: %w", base, err)
	}
	if len(res.Entries) != 1 {
		return nil, fmt.Errorf("%s の %s: %w", base, filter, errNotOne)
	}
	return res.Entries[0], nil
}

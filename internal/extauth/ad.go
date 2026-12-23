package extauth

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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

// session は、本人としてドメインコントローラーにつないだ状態。
type session struct {
	*ldap.Conn
	base string // ドメインの識別名
	name string // 認証された本人のログオン名
}

// as は account(Account の戻り値)として接続し、fn を実行する。
func (d *AD) as(ctx context.Context, account, password string, fn func(*session) error) error {
	if password == "" || len(password) > 1024 { // 空のパスワードは匿名バインドになり、成功してしまう
		return service.ErrBadCredentials
	}
	err := func() error {
		s, err := d.open(ctx, account, password)
		if err != nil {
			return err
		}
		defer s.Close()
		defer context.AfterFunc(ctx, func() { s.Close() })()
		return fn(s)
	}()
	var shown *service.Error
	if err != nil && !errors.Is(err, service.ErrBadCredentials) && !errors.As(err, &shown) {
		slog.Error("ADに問い合わせできません", "error", err)
		err = &service.Error{Code: service.CodeUnavailable, Message: "Windowsの認証サーバーで確認できませんでした。時間をおいて試すか、管理者に連絡してください"}
	}
	return err
}

func (d *AD) open(ctx context.Context, account, password string) (_ *session, err error) {
	c, err := d.dial()
	if err != nil {
		return nil, err
	}
	defer context.AfterFunc(ctx, func() { c.Close() })()
	defer func() {
		if err != nil {
			c.Close()
		}
	}()
	if err := c.Bind(d.cfg.Domain+`\`+account, password); err != nil {
		return nil, bindError(account, err)
	}

	// 信頼関係のある別ドメインの同名の人と取り違えないよう、接続先が自分のドメインであることと、
	// 「誰として認証されたか」をサーバーに確かめてから、その名前で検索する。
	who, err := c.WhoAmI(nil)
	if err != nil {
		return nil, err
	}
	domain, name, ok := strings.Cut(strings.TrimPrefix(who.AuthzID, "u:"), `\`)
	if !ok || !strings.EqualFold(domain, d.cfg.Domain) {
		return nil, fmt.Errorf("認証された名前 %q が ad.domain と一致しません", who.AuthzID)
	}
	root, err := one(c, "", ldap.ScopeBaseObject, "(objectClass=*)", "defaultNamingContext", "configurationNamingContext")
	if err != nil {
		return nil, err
	}
	base := root.GetAttributeValue("defaultNamingContext")
	ref, err := one(c, "CN=Partitions,"+root.GetAttributeValue("configurationNamingContext"), ldap.ScopeSingleLevel,
		"(nCName="+ldap.EscapeFilter(base)+")", "nETBIOSName")
	if err != nil {
		return nil, err
	}
	if got := ref.GetAttributeValue("nETBIOSName"); !strings.EqualFold(got, d.cfg.Domain) {
		return nil, fmt.Errorf("接続先のドメインは %q で、ad.domain と一致しません", got)
	}
	return &session{c, base, name}, nil
}

// Authenticate は account の本人確認をする。
func (d *AD) Authenticate(ctx context.Context, account, password string, q service.DirectoryQuery) (id service.Identity, err error) {
	err = d.as(ctx, account, password, func(s *session) error {
		id, err = d.identity(s, s.name, q, true)
		return err
	})
	return
}

// Lookup は account の権限で target を調べる。
func (d *AD) Lookup(ctx context.Context, account, password, target string, q service.DirectoryQuery) (id service.Identity, err error) {
	err = d.as(ctx, account, password, func(s *session) error {
		id, err = d.identity(s, target, q, strings.EqualFold(target, s.name))
		if errors.Is(err, errNotOne) {
			return &service.Error{Code: service.CodeNotFound, Message: "調べるユーザーがADに見つかりません"}
		}
		return err
	})
	return
}

// identity は利用者1人を読む。self は、接続している本人かどうか。
func (d *AD) identity(s *session, name string, q service.DirectoryQuery, self bool) (id service.Identity, err error) {
	want := append([]string{"objectGUID", "mail", "displayName", "userPrincipalName"}, q.Attrs...)
	user, err := one(s.Conn, s.base, ldap.ScopeWholeSubtree, "(&(objectCategory=person)(objectClass=user)(sAMAccountName="+ldap.EscapeFilter(name)+"))", want...)
	if err != nil {
		return id, err
	}
	guid := user.GetRawAttributeValue("objectGUID")
	if len(guid) != 16 {
		return id, errors.New("objectGUID を読めません")
	}
	if g := d.cfg.RequiredGroup; g != "" { // 1.2.840.113556.1.4.1941 は入れ子のグループもたどる指定
		_, err := one(s.Conn, user.DN, ldap.ScopeBaseObject, "(memberOf:1.2.840.113556.1.4.1941:="+ldap.EscapeFilter(g)+")", "objectGUID")
		if errors.Is(err, errNotOne) {
			slog.Info("ad.requiredGroup に入っていないためログインを拒否しました", "account", name)
			return id, &service.Error{Code: service.CodeForbidden, Message: "leaf-base の利用が許可されていません。管理者に連絡してください"}
		}
		if err != nil {
			return id, err
		}
	}
	id = service.Identity{Provider: service.ProviderAD, Issuer: "ad", Subject: hex.EncodeToString(guid),
		Email: user.GetAttributeValue("mail"), Name: user.GetAttributeValue("displayName"), Attrs: map[string][]string{}}
	if id.Email == "" {
		id.Email = user.GetAttributeValue("userPrincipalName")
	}
	if id.Name == "" {
		id.Name = name
	}

	writable := map[string]bool{}
	if self {
		e, err := one(s.Conn, user.DN, ldap.ScopeBaseObject, "(objectClass=*)", "allowedAttributesEffective")
		if err != nil {
			return id, err
		}
		for _, a := range e.GetAttributeValues("allowedAttributesEffective") {
			writable[strings.ToLower(a)] = true
		}
		if writable["useraccountcontrol"] { // アカウントそのものを管理できる人は、もともと何でも変えられる
			clear(writable)
		}
	}
	for _, a := range q.Attrs {
		key := strings.ToLower(a)
		if writable[key] {
			slog.Warn("本人がADで書き換えられる属性なので無視します", "attribute", a, "account", name)
			continue
		}
		for _, v := range user.GetEqualFoldAttributeValues(a) {
			if utf8.ValidString(v) {
				id.Attrs[key] = append(id.Attrs[key], v)
			}
		}
	}
	if q.Groups { // 入れ子を含むグループの一覧。検索では返らず、本人の項目を直接読んだときだけ得られる
		e, err := one(s.Conn, user.DN, ldap.ScopeBaseObject, "(objectClass=*)", "tokenGroups")
		if err != nil {
			return id, err
		}
		for _, b := range e.GetRawAttributeValues("tokenGroups") {
			sid, err := sidString(b)
			if err != nil {
				return id, err
			}
			id.Groups = append(id.Groups, sid)
		}
		if len(id.Groups) == 0 { // 誰でも1つは入っているので、読む権限がない。グループなしとして扱うと、黙ってロールが外れる
			slog.Error("ADで所属グループ(tokenGroups)を読めません", "account", name)
			return id, &service.Error{Code: service.CodeUnavailable, Message: "ADで所属グループを読む権限がないため、ロールを決められません。管理者に連絡してください"}
		}
	}
	return id, nil
}

// sidString はバイナリのSIDを S-1-5-... の形にする。
func sidString(b []byte) (string, error) {
	if len(b) < 8 || b[0] != 1 || len(b) != 8+4*int(b[1]) {
		return "", fmt.Errorf("SIDの形式が正しくありません: %x", b)
	}
	var authority uint64
	for _, x := range b[2:8] {
		authority = authority<<8 | uint64(x)
	}
	out := fmt.Sprintf("S-1-%d", authority)
	for i := 8; i < len(b); i += 4 {
		out += fmt.Sprintf("-%d", binary.LittleEndian.Uint32(b[i:]))
	}
	return out, nil
}

const (
	browseLimit = 10000 // 候補として読むグループと利用者の、それぞれの上限
	valueLimit  = 300   // 1つの属性で候補にする値の数
)

// Browse は、対応付けの画面で選ぶ候補を読む。
func (d *AD) Browse(ctx context.Context, account, password string, attrs []string) (*service.DirectoryCatalog, error) {
	out := &service.DirectoryCatalog{Groups: []service.DirectoryGroup{}, Values: map[string][]service.DirectoryValue{}, Attributes: []string{}}
	err := d.as(ctx, account, password, func(s *session) error {
		// 2147483648 はセキュリティグループ。配布リストは tokenGroups に出ないので候補にしない
		more, err := pages(s, "(&(objectCategory=group)(groupType:1.2.840.113556.1.4.803:=2147483648))", []string{"objectSid", "sAMAccountName", "description"}, func(e *ldap.Entry) error {
			sid, err := sidString(e.GetRawAttributeValue("objectSid"))
			if err == nil {
				out.Groups = append(out.Groups, service.DirectoryGroup{SID: sid, Name: e.GetAttributeValue("sAMAccountName"), Description: e.GetAttributeValue("description")})
			}
			return err
		})
		if err != nil {
			return err
		}
		out.Truncated = more

		counts := map[string]map[string]int{}
		// 2 は無効なアカウント
		more, err = pages(s, "(&(objectCategory=person)(objectClass=user)(!(userAccountControl:1.2.840.113556.1.4.803:=2)))", attrs, func(e *ldap.Entry) error {
			out.Users++
			for _, a := range attrs {
				key := strings.ToLower(a)
				for _, v := range e.GetEqualFoldAttributeValues(a) {
					if v = strings.TrimSpace(v); v == "" || !utf8.ValidString(v) {
						continue
					}
					if counts[key] == nil {
						counts[key] = map[string]int{}
					}
					counts[key][v]++
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		out.Truncated = out.Truncated || more
		for a, m := range counts {
			vs := make([]service.DirectoryValue, 0, len(m))
			for v, n := range m {
				vs = append(vs, service.DirectoryValue{Value: v, Count: n})
			}
			slices.SortFunc(vs, func(a, b service.DirectoryValue) int {
				return cmp.Or(b.Count-a.Count, strings.Compare(a.Value, b.Value))
			})
			out.Values[a] = vs[:min(len(vs), valueLimit)]
		}

		me, err := one(s.Conn, s.base, ldap.ScopeWholeSubtree, "(&(objectCategory=person)(objectClass=user)(sAMAccountName="+ldap.EscapeFilter(s.name)+"))", "allowedAttributes")
		if err != nil {
			return err
		}
		for _, a := range me.GetAttributeValues("allowedAttributes") {
			if !service.SelfWritable(a) {
				out.Attributes = append(out.Attributes, a)
			}
		}
		slices.SortFunc(out.Attributes, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
		slices.SortFunc(out.Groups, func(a, b service.DirectoryGroup) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
		return nil
	})
	return out, err
}

// pages は該当する項目を分割して読む。上限に達したら more を返す。
func pages(s *session, filter string, attrs []string, each func(*ldap.Entry) error) (more bool, err error) {
	page := ldap.NewControlPaging(500)
	for n := 0; ; {
		res, err := s.Search(ldap.NewSearchRequest(s.base, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 0, int(networkTimeout/time.Second), false, filter, attrs, []ldap.Control{page}))
		if err != nil {
			return false, err
		}
		for _, e := range res.Entries {
			if err := each(e); err != nil {
				return false, err
			}
		}
		n += len(res.Entries)
		c, _ := ldap.FindControl(res.Controls, ldap.ControlTypePaging).(*ldap.ControlPaging)
		if c == nil || len(c.Cookie) == 0 {
			return false, nil
		}
		if n >= browseLimit {
			return true, nil
		}
		page.SetCookie(c.Cookie)
	}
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

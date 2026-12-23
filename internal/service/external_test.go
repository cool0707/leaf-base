package service

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

type stubDirectory struct {
	asked int
	err   error // 正しいパスワードのときに返す
}

func (d *stubDirectory) Account(s string) (string, error) {
	return strings.TrimPrefix(strings.TrimSpace(s), `CORP\`), nil
}

func (d *stubDirectory) Authenticate(_ context.Context, account, password string) (Identity, error) {
	d.asked++
	if password != pw {
		return Identity{}, ErrBadCredentials
	}
	return ad(foldAccount(account)), d.err
}

func ad(name string) Identity {
	return Identity{Provider: ProviderAD, Issuer: "ad", Subject: "guid-" + name, Email: name + "@example.com", Name: name}
}

func (e *env) external(id Identity) Actor {
	e.Helper()
	tok, err := e.LoginExternal(e.ctx, id)
	e.ok(err)
	a, err := e.Authenticate(e.ctx, tok)
	e.ok(err)
	return a
}

func (e *env) logins(id string) []string {
	e.Helper()
	us, err := e.ListUsers(e.ctx, e.admin)
	e.ok(err)
	i := slices.IndexFunc(us, func(u User) bool { return u.ID == id })
	return us[i].Logins
}

func TestExternalRegistration(t *testing.T) {
	t.Run("初期設定の前は登録しない", func(t *testing.T) {
		s, err := Open(t.Context(), Options{DataDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.LoginExternal(t.Context(), ad("alice")); err == nil {
			t.Fatal("登録できてしまう")
		}
		if need, _ := s.NeedsSetup(t.Context()); !need {
			t.Fatal("管理者を作れなくなった")
		}
	})

	e := setup(t)
	a := e.external(ad("alice"))
	if len(a.Perms) != 0 || a.Email != "alice@example.com" || !slices.Equal(e.logins(a.ID), []string{"ad"}) {
		t.Fatalf("%+v", a)
	}
	renamed := ad("alice")
	renamed.Email, renamed.Name = "married@example.com", "改姓"
	if b := e.external(renamed); b.ID != a.ID || b.Email != a.Email {
		t.Fatalf("%+v", b)
	}
	// パスワードのない利用者には、どんなパスワードでも入れない
	for _, p := range []string{"", pw} {
		_, err := e.Login(e.ctx, a.Email, p)
		e.code(err, CodeUnauthorized)
	}
	e.code(e.ChangePassword(e.ctx, a, "", pw), CodeInvalid)

	// 同じメールアドレスを名乗っても、既存の利用者にはなれない
	evil := ad("mallory")
	evil.Email = strings.ToUpper(e.admin.Email)
	_, err := e.LoginExternal(e.ctx, evil)
	e.code(err, CodeConflict)
	evil.Email = "なし"
	_, err = e.LoginExternal(e.ctx, evil)
	e.code(err, CodeForbidden)

	// 発行元が違えば、同じIDでも別人
	x := Identity{Provider: ProviderOIDC, Issuer: "https://a", Subject: "1", Email: "x@example.com"}
	y := x
	y.Issuer, y.Email = "https://b", "y@example.com"
	if e.external(x).ID == e.external(y).ID {
		t.Fatal("発行元の違う人を取り違えた")
	}

	e.ok(e.UpdateUser(e.ctx, e.admin, a.ID, UserInput{Email: a.Email, DisplayName: "a"}))
	_, err = e.LoginExternal(e.ctx, ad("alice"))
	e.code(err, CodeForbidden)

	// 自動で付けるロールに、システム管理は含めない
	e.opts.NewUserRoles = []string{"一般", "管理者", "ない"}
	if b := e.external(ad("bob")); !b.Can(ActionRecordWrite, "x") || b.IsAdmin() {
		t.Fatalf("%+v", b)
	}
}

func TestExternalLink(t *testing.T) {
	e := setup(t)
	u := e.user("alice@example.com", "member")
	old, err := e.Login(e.ctx, u.Email, pw)
	e.ok(err)
	tok, err := e.LinkExternal(e.ctx, u, ad("alice"))
	e.ok(err)
	_, err = e.Authenticate(e.ctx, old)
	e.code(err, CodeUnauthorized)
	b, err := e.Authenticate(e.ctx, tok)
	e.ok(err)
	if b.ID != u.ID || e.external(ad("alice")).ID != u.ID {
		t.Fatal("別の利用者になった")
	}
	_, err = e.Login(e.ctx, u.Email, pw) // 退職後もパスワードで入れてしまわないように
	e.code(err, CodeUnauthorized)

	// 管理者はパスワードを残す。使用中の社内アカウントは奪えず、2つ目も連携できない
	_, err = e.LinkExternal(e.ctx, e.admin, ad("alice"))
	e.code(err, CodeConflict)
	_, err = e.LinkExternal(e.ctx, e.admin, ad("boss"))
	e.ok(err)
	e.admin = e.login(e.admin.Email)
	if l := e.logins(e.admin.ID); !slices.Equal(l, []string{"ad", "password"}) {
		t.Fatal(l)
	}
	_, err = e.LinkExternal(e.ctx, e.admin, ad("other"))
	e.code(err, CodeConflict)

	e.code(e.Unlink(e.ctx, b, u.ID, ProviderAD), CodeForbidden)
	e.ok(e.Unlink(e.ctx, e.admin, u.ID, ProviderAD))
	e.code(e.Unlink(e.ctx, e.admin, u.ID, ProviderAD), CodeNotFound)
	_, err = e.Authenticate(e.ctx, tok)
	e.code(err, CodeUnauthorized)
}

func TestDirectoryLogin(t *testing.T) {
	e := setup(t)
	_, err := e.LoginDirectory(e.ctx, "alice", pw)
	e.code(err, CodeNotFound)
	d := &stubDirectory{}
	e.opts.Directory = &DirectoryOptions{d, 3, 30 * time.Minute}
	_, err = e.LoginDirectory(e.ctx, "alice", pw)
	e.ok(err)

	// 書き方を変えても、ADに届く失敗は合計3回まで。その後は正しいパスワードもADに送らない
	d.asked = 0
	for _, name := range []string{"alice", `CORP\ALICE`, " ａｌｉｃｅ ", "álice", "Alice"} {
		_, err = e.LoginDirectory(e.ctx, name, "wrong")
	}
	e.code(err, CodeRateLimited)
	_, err = e.LoginDirectory(e.ctx, "alice", pw)
	e.code(err, CodeRateLimited)
	if d.asked != 3 {
		t.Fatal(d.asked)
	}

	// パスワードの誤りでない失敗は数えない
	d.err = fail(CodeUnavailable, "接続できない")
	for range 5 {
		_, err = e.LoginDirectory(e.ctx, "bob", pw)
		e.code(err, CodeUnavailable)
	}
	// 連携画面での誤りは、ログイン切れとして扱わない
	_, err = e.LinkDirectory(e.ctx, e.admin, "bob", "wrong")
	e.code(err, CodeInvalid)
}

// ADのロック(最後の失敗から30分で回数が0に戻る、5回でロック)を、間隔を空けた失敗でも起こさないこと。
func TestLockGuardNeverLocksAD(t *testing.T) {
	const window = 30 * time.Minute
	for _, every := range []time.Duration{time.Second, 9 * time.Minute, 11 * time.Minute, 29 * time.Minute, 31 * time.Minute} {
		var g lockGuard
		now, last, count := time.Now(), time.Time{}, 0
		for range 500 {
			now = now.Add(every)
			if g.begin("a", 3, window, now) > 0 {
				continue
			}
			if now.Sub(last) >= window {
				count = 0
			}
			if count, last = count+1, now; count >= 5 {
				t.Fatalf("%v 間隔の失敗でロックされる", every)
			}
		}
	}
}

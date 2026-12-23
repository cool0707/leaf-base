package extauth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cool0707/leaf-base/internal/service"
)

func load(t *testing.T, s string) (*Config, error) {
	p := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(p)
}

func TestLoad(t *testing.T) {
	c, err := load(t, "\xef\xbb\xbf"+`{"publicUrl":"https://leaf.example/","oidc":{"issuer":"https://idp.example/x","clientId":"a"},
		"ad":{"urls":["ldaps://dc1.corp.example"],"domain":"CORP"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL != "https://leaf.example" || c.AD.MaxFailures != 3 || c.AD.FailureWindowMinutes != 30 || len(c.OIDC.Scopes) != 3 {
		t.Fatalf("%+v", c)
	}
	for in, want := range map[string]string{
		`{}`: "oidc か ad",
		`{"ad":{"urls":["ldaps://a"],"domain":"CORP","requireGroup":"x"}}`:                           "requireGroup", // 書き間違いを見逃さない
		`{"ad":{"urls":["ldap://a"],"domain":"CORP"}}`:                                               "ldaps://",
		`{"ad":{"urls":["ldaps://a"],"domain":"corp.example"}}`:                                      "NetBIOS",
		`{"ad":{"urls":["ldaps://a"],"domain":"CORP","requiredGroup":"leaf"}}`:                       "requiredGroup",
		`{"publicUrl":"http://leaf.example","oidc":{"issuer":"https://i","clientId":"a"}}`:           "publicUrl",
		`{"publicUrl":"https://leaf.example/app","oidc":{"issuer":"https://i","clientId":"a"}}`:      "ホスト名まで",
		`{"publicUrl":"https://leaf.example","oidc":{"issuer":"http://idp.example","clientId":"a"}}`: "issuer",
	} {
		if _, err := load(t, in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestAccount(t *testing.T) {
	d := &AD{cfg: ADConfig{Domain: "CORP"}}
	for in, want := range map[string]string{
		"alice": "alice", ` corp\Alice `: "Alice", "山田": "山田",
		"": "", `CORP\`: "", `OTHER\alice`: "", "alice@corp.example": "", "a*": "", `CORP\x\alice`: "", "a\x00": "",
	} {
		if got, err := d.Account(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

// 実際のAD(Samba でもよい)で確かめる。LEAF_TEST_AD_URL などがなければ飛ばす。
// 利用者 alice(グループ leaf-users に、別のグループを経由して入っている)、bob(入っていない)、carol(次回ログオン時に変更が必要)を用意する。
func TestActiveDirectory(t *testing.T) {
	url := os.Getenv("LEAF_TEST_AD_URL")
	if url == "" {
		t.Skip("LEAF_TEST_AD_URL がない")
	}
	cfg := ADConfig{URLs: []string{"ldaps://127.0.0.1:1", url}, Domain: "corp", CAFile: os.Getenv("LEAF_TEST_AD_CA")} // 1台目は停止中
	auth := func(user, password string, edit ...func(*ADConfig)) (service.Identity, string) {
		t.Helper()
		c := cfg
		for _, f := range edit {
			f(&c)
		}
		d, err := NewAD(c)
		if err != nil {
			t.Fatal(err)
		}
		id, err := d.Authenticate(t.Context(), user, password)
		var e *service.Error
		switch {
		case err == nil:
			return id, ""
		case errors.Is(err, service.ErrBadCredentials):
			return id, "bad"
		case errors.As(err, &e):
			return id, e.Code
		}
		t.Fatalf("内部のエラーがそのまま返った: %v", err)
		return id, ""
	}
	group := func(c *ADConfig) { c.RequiredGroup = "CN=leaf-users,CN=Users,DC=corp,DC=example" }

	a, res := auth("alice", "Alice-Pass1", group)
	if res != "" || a.Email != "alice@example.com" || len(a.Subject) != 32 {
		t.Fatalf("%+v %s", a, res)
	}
	if b, res := auth("ALICE", "Alice-Pass1"); res != "" || b != a {
		t.Fatalf("%+v %s", b, res)
	}
	if b, res := auth("bob", "Bob-Pass12"); res != "" || b.Subject == a.Subject {
		t.Fatalf("%+v %s", b, res)
	}
	for _, c := range []struct {
		name, user, pw, want string
		edit                 func(*ADConfig)
	}{
		{"誤り", "alice", "x", "bad", nil},
		{"空", "alice", "", "bad", nil},
		{"いない人", "nobody", "x", "bad", nil},
		{"グループ外", "bob", "Bob-Pass12", service.CodeForbidden, group},
		{"変更が必要", "carol", "Carol-Pass1", service.CodeForbidden, nil},
		{"変更が必要だが誤り", "carol", "x", "bad", nil},
		{"信頼できない証明書", "alice", "Alice-Pass1", service.CodeUnavailable, func(c *ADConfig) { c.CAFile = "" }},
		{"接続できない", "alice", "Alice-Pass1", service.CodeUnavailable, func(c *ADConfig) { c.URLs = c.URLs[:1] }},
	} {
		if c.edit == nil {
			c.edit = func(*ADConfig) {}
		}
		if _, res := auth(c.user, c.pw, c.edit); res != c.want {
			t.Errorf("%s: %q, want %q", c.name, res, c.want)
		}
	}
}

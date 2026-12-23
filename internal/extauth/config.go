// Package extauth は社内の認証基盤(OIDC と Active Directory)で本人を確認する。
// 確認した相手をどの利用者として扱うかは service が決める。
package extauth

import (
	"bytes"
	"cmp"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
)

const networkTimeout = 10 * time.Second

type Config struct {
	// PublicURL は利用者がブラウザで開くアドレス。OIDCの戻り先になる。
	PublicURL string `json:"publicUrl"`
	// NewUserRoles は初回ログインで登録される利用者に付けるロール名。既定では何も付けない。
	NewUserRoles []string    `json:"newUserRoles"`
	OIDC         *OIDCConfig `json:"oidc"`
	AD           *ADConfig   `json:"ad"`
}

type OIDCConfig struct {
	Label        string   `json:"label"`
	Issuer       string   `json:"issuer"`
	ClientID     string   `json:"clientId"`
	ClientSecret string   `json:"clientSecret"`
	Scopes       []string `json:"scopes"`
	CAFile       string   `json:"caFile"`
}

type ADConfig struct {
	Label         string   `json:"label"`
	URLs          []string `json:"urls"`   // ldaps:// のみ。先頭から順に接続する
	Domain        string   `json:"domain"` // NetBIOSドメイン名(CORP\alice の CORP)
	RequiredGroup string   `json:"requiredGroup"`
	CAFile        string   `json:"caFile"`
	// ADのアカウントロックより先に受付を止めるための上限。
	MaxFailures          int `json:"maxFailures"`
	FailureWindowMinutes int `json:"failureWindowMinutes"`
}

// Load は設定ファイルを読む。書き間違いを見逃さないよう、知らない項目はエラーにする。
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))))
	d.DisallowUnknownFields()
	var c Config
	if err := d.Decode(&c); err != nil {
		return nil, fmt.Errorf("認証設定 %s を読めません: %w", path, err)
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("認証設定 %s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) check() error {
	if c.OIDC == nil && c.AD == nil {
		return errors.New("oidc か ad を指定してください")
	}
	if o := c.OIDC; o != nil {
		u, err := webURL(c.PublicURL)
		if err != nil {
			return fmt.Errorf("publicUrl: %w", err)
		}
		if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("publicUrl にはホスト名までを指定してください")
		}
		c.PublicURL = u.Scheme + "://" + u.Host
		if _, err := webURL(o.Issuer); err != nil {
			return fmt.Errorf("oidc.issuer: %w", err)
		}
		if o.ClientID == "" {
			return errors.New("oidc.clientId を指定してください")
		}
		o.Label = cmp.Or(o.Label, "会社アカウントでログイン")
		if len(o.Scopes) == 0 {
			o.Scopes = []string{"openid", "profile", "email"}
		}
		if !slices.Contains(o.Scopes, "openid") {
			return errors.New("oidc.scopes には openid が必要です")
		}
	}
	if a := c.AD; a != nil {
		if len(a.URLs) == 0 {
			return errors.New("ad.urls を指定してください")
		}
		for _, s := range a.URLs {
			if u, err := url.Parse(s); err != nil || u.Scheme != "ldaps" || u.Hostname() == "" {
				return fmt.Errorf("ad.urls には ldaps:// で始まるアドレスを指定してください: %q", s)
			}
		}
		if a.Domain == "" || strings.ContainsAny(a.Domain, `.\/@ `) {
			return errors.New(`ad.domain には NetBIOSドメイン名(CORP\alice の CORP)を指定してください`)
		}
		if a.RequiredGroup != "" {
			if _, err := ldap.ParseDN(a.RequiredGroup); err != nil {
				return fmt.Errorf("ad.requiredGroup には識別名(CN=...,DC=...)を指定してください: %w", err)
			}
		}
		a.Label = cmp.Or(a.Label, "Windowsアカウント")
		a.MaxFailures = cmp.Or(a.MaxFailures, 3)
		a.FailureWindowMinutes = cmp.Or(a.FailureWindowMinutes, 30)
		if a.MaxFailures < 1 || a.FailureWindowMinutes < 1 {
			return errors.New("ad.maxFailures と ad.failureWindowMinutes は1以上にしてください")
		}
	}
	return nil
}

// webURL は https を必須とする。動作確認のため、自分自身への http だけは認める。
func webURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	local := slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname())
	if u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && local)) {
		return nil, fmt.Errorf("https:// で始まるアドレスを指定してください: %q", s)
	}
	return u, nil
}

// tlsConfig は、OSが信頼する認証局に加えて caFile の認証局を信頼する。
func tlsConfig(caFile string) (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile == "" {
		return c, nil
	}
	b, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	if c.RootCAs, err = x509.SystemCertPool(); err != nil {
		return nil, err
	}
	if !c.RootCAs.AppendCertsFromPEM(b) {
		return nil, fmt.Errorf("%s にPEM形式の証明書がありません", caFile)
	}
	return c, nil
}

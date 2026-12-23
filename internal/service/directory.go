package service

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/cool0707/leaf-base/internal/store"
)

// Directory はIDとパスワードを確認し、属性とグループを読める社内の認証基盤(Active Directory)。
// 常に、渡されたIDの権限で読む。
type Directory interface {
	Account(input string) (string, error) // 入力を、1人に1つの名前にそろえる
	Authenticate(ctx context.Context, account, password string, q DirectoryQuery) (Identity, error)
	// Lookup は account の権限で target を調べる。
	Lookup(ctx context.Context, account, password, target string, q DirectoryQuery) (Identity, error)
	Browse(ctx context.Context, account, password string, attrs []string) (*DirectoryCatalog, error)
}

// DirectoryQuery は、本人確認と一緒に読む内容。
type DirectoryQuery struct {
	Attrs  []string
	Groups bool
}

// DirectoryCatalog は、対応付けの画面で選ぶ候補。
type DirectoryCatalog struct {
	Groups     []DirectoryGroup            `json:"groups"`
	Users      int                         `json:"users"`
	Values     map[string][]DirectoryValue `json:"values"`     // 属性名(小文字) -> 使われている値。多い順
	Attributes []string                    `json:"attributes"` // 条件に使える属性の名前
	Truncated  bool                        `json:"truncated"`  // 多すぎるため途中までしか読んでいない
}

type DirectoryGroup struct {
	SID         string `json:"sid"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type DirectoryValue struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// DirectorySettings はADと leaf-base の対応。
type DirectorySettings struct {
	DisplayName string           `json:"displayName"` // 表示名にする属性
	Email       string           `json:"email"`       // メールアドレスにする属性
	Title       string           `json:"title"`       // 役職にする属性。空なら使わない
	Department  DepartmentSource `json:"department"`
	Sync        bool             `json:"sync"` // 登録時だけでなく、ログインのたびに反映する
	Rules       []DirectoryRule  `json:"rules"`
}

// DirectoryRule は、すべての条件に当てはまる人に付けるロール。
type DirectoryRule struct {
	RoleID     string               `json:"roleId"`
	Conditions []DirectoryCondition `json:"conditions"`
}

type DirectoryCondition struct {
	Kind string `json:"kind"` // group / attribute
	// group。名前は変えられるので SID で照合する。Name は表示用
	SID  string `json:"sid,omitempty"`
	Name string `json:"name,omitempty"`
	// attribute
	Attribute string `json:"attribute,omitempty"`
	Op        string `json:"op,omitempty"` // equals / prefix / contains
	Value     string `json:"value,omitempty"`
}

var (
	attributeName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,63}$`)
	sidFormat     = regexp.MustCompile(`^S-1(-\d{1,15}){2,16}$`)
)

// selfWritable はADの既定で本人が書き換えられる属性。条件に使うと、自分にロールを付けられてしまう。
// Samba AD で一般の利用者の allowedAttributesEffective を調べた結果に基づく。
var selfWritable = func() map[string]bool {
	m := map[string]bool{}
	for _, a := range strings.Fields(`assistant c facsimileTelephoneNumber homePhone homePostalAddress info internationalISDNNumber ipPhone l
		mSMQDigests mSMQSignCertificates mobile msDS-ExternalDirectoryObjectId msDS-GeoCoordinatesAltitude msDS-GeoCoordinatesLatitude
		msDS-GeoCoordinatesLongitude msDS-SupportedEncryptionTypes msPKI-CredentialRoamingTokens msPKIAccountCredentials msPKIDPAPIMasterKeys
		msPKIRoamingTimeStamp otherFacsimileTelephoneNumber otherHomePhone otherIpPhone otherMobile otherPager otherTelephone pager personalTitle
		physicalDeliveryOfficeName postOfficeBox postalAddress postalCode preferredDeliveryMethod primaryInternationalISDNNumber primaryTelexNumber
		registeredAddress st street streetAddress telephoneNumber teletexTerminalIdentifier telexNumber thumbnailPhoto url userCert userCertificate
		userSMIMECertificate userSharedFolder userSharedFolderOther wWWHomePage x121Address`) {
		m[strings.ToLower(a)] = true
	}
	return m
}()

// SelfWritable は、ADの既定で本人が書き換えられる属性か。
func SelfWritable(attr string) bool {
	a := strings.ToLower(attr)
	return selfWritable[a] || strings.HasPrefix(a, "msds-cloudextensionattribute")
}

// catalogAttrs は、値を候補として選べるようにする属性。
var catalogAttrs = func() []string {
	out := []string{"department", "title", "company", "division", "employeeType", "departmentNumber", "description"}
	for _, n := range strings.Fields("1 2 3 4 5 6 7 8 9 10 11 12 13 14 15") {
		out = append(out, "extensionAttribute"+n)
	}
	return out
}()

func checkAttribute(name string) error {
	if !attributeName.MatchString(name) {
		return invalid("属性の名前が正しくありません: %q", name)
	}
	if SelfWritable(name) {
		return invalid("属性 %s は、ADの既定で本人が書き換えられるため使えません", name)
	}
	return nil
}

func (d *DirectorySettings) normalize() error {
	d.DisplayName, d.Email = cmp.Or(strings.TrimSpace(d.DisplayName), "displayName"), cmp.Or(strings.TrimSpace(d.Email), "mail")
	if err := cmp.Or(checkAttribute(d.DisplayName), checkAttribute(d.Email)); err != nil {
		return err
	}
	if d.Title = strings.TrimSpace(d.Title); d.Title != "" {
		if err := checkAttribute(d.Title); err != nil {
			return err
		}
	}
	if err := d.Department.normalize(); err != nil {
		return err
	}
	if d.Rules == nil {
		d.Rules = []DirectoryRule{}
	}
	if len(d.Rules) > 200 {
		return invalid("割り当ては200件までです")
	}
	for i := range d.Rules {
		cs := d.Rules[i].Conditions
		if len(cs) == 0 || len(cs) > 10 { // 条件がないと、全員に当てはまってしまう
			return invalid("割り当て%dの条件は1〜10件にしてください", i+1)
		}
		for j, c := range cs {
			switch c.Kind {
			case "group":
				if !sidFormat.MatchString(c.SID) || c.Name == "" || len(c.Name) > 256 {
					return invalid("割り当て%dのグループを選んでください", i+1)
				}
				cs[j] = DirectoryCondition{Kind: c.Kind, SID: c.SID, Name: c.Name}
			case "attribute":
				c.Attribute, c.Value = strings.TrimSpace(c.Attribute), strings.TrimSpace(c.Value)
				if err := checkAttribute(c.Attribute); err != nil {
					return err
				}
				if c.Value == "" || len(c.Value) > 1024 {
					return invalid("割り当て%dの %s の値を入力してください", i+1, c.Attribute)
				}
				if !slices.Contains([]string{"equals", "prefix", "contains"}, c.Op) {
					return invalid("不明な条件です: %s", c.Op)
				}
				cs[j] = DirectoryCondition{Kind: c.Kind, Attribute: c.Attribute, Op: c.Op, Value: c.Value}
			default:
				return invalid("不明な条件です: %s", c.Kind)
			}
		}
	}
	return nil
}

// query は、この対応を調べるのに必要な内容。
func (d *DirectorySettings) query() DirectoryQuery {
	var q DirectoryQuery
	add := func(a string) {
		if a != "" && !slices.ContainsFunc(q.Attrs, func(b string) bool { return strings.EqualFold(a, b) }) {
			q.Attrs = append(q.Attrs, a)
		}
	}
	for _, a := range append([]string{d.DisplayName, d.Email, d.Title}, d.Department.attrs()...) {
		add(a)
	}
	for _, r := range d.Rules {
		for _, c := range r.Conditions {
			if c.Kind == "group" {
				q.Groups = true
			} else {
				add(c.Attribute)
			}
		}
	}
	return q
}

// foldValue は大文字小文字と全角半角の違いだけを無視する。
func foldValue(s string) string { return strings.ToLower(norm.NFKC.String(strings.TrimSpace(s))) }

func (c DirectoryCondition) match(id Identity) bool {
	if c.Kind == "group" {
		return slices.Contains(id.Groups, c.SID)
	}
	want := foldValue(c.Value)
	return want != "" && slices.ContainsFunc(id.Attrs[strings.ToLower(c.Attribute)], func(v string) bool {
		v = foldValue(v)
		switch c.Op {
		case "equals":
			return v == want
		case "prefix":
			return strings.HasPrefix(v, want)
		case "contains":
			return strings.Contains(v, want)
		}
		return false
	})
}

// roles は当てはまるロールのID。
func (d *DirectorySettings) roles(id Identity) []string {
	out := []string{}
	for _, r := range d.Rules {
		if len(r.Conditions) > 0 && !slices.ContainsFunc(r.Conditions, func(c DirectoryCondition) bool { return !c.match(id) }) {
			out = append(out, r.RoleID)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// profile は、選んだ属性の値を表示名とメールアドレスにする。値がなければ認証基盤が決めたものを使う。
func (d *DirectorySettings) profile(id Identity) Identity {
	id.Name, id.Email = cmp.Or(id.attr(d.DisplayName), id.Name), cmp.Or(id.attr(d.Email), id.Email)
	return id
}

// directoryState は、認証基盤に問い合わせる前に読んだ対応。
type directoryState struct {
	raw string
	DirectorySettings
}

func readDirectory(ctx context.Context, q querier) (*directoryState, error) {
	var st directoryState
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'directory'").Scan(&st.raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if st.raw != "" {
		if err := json.Unmarshal([]byte(st.raw), &st.DirectorySettings); err != nil {
			return nil, err
		}
	}
	return &st, st.normalize()
}

func (s *Service) directoryState(ctx context.Context) (st *directoryState, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error { st, err = readDirectory(ctx, tx); return err })
	return
}

// DirectorySettings はADと leaf-base の対応を返す。
func (s *Service) DirectorySettings(ctx context.Context, a Actor) (*DirectorySettings, error) {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return nil, err
	}
	st, err := s.directoryState(ctx)
	if err != nil {
		return nil, err
	}
	return &st.DirectorySettings, nil
}

// SaveDirectorySettings は対応を保存する。各利用者には次のログインで反映するが、
// どの割り当てからも外れたロールは、すぐに全員から外す。
func (s *Service) SaveDirectorySettings(ctx context.Context, a Actor, d DirectorySettings) error {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return err
	}
	if err := d.normalize(); err != nil {
		return err
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		for i, r := range d.Rules {
			var ok bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM roles WHERE id = ?)", r.RoleID).Scan(&ok); err != nil {
				return err
			} else if !ok {
				return invalid("割り当て%dのロールを選んでください", i+1)
			}
		}
		levels, err := orgLevels(ctx, tx)
		if err != nil {
			return err
		}
		for id := range d.Department.Levels {
			if levelIndex(levels, id) < 0 {
				return fail(CodeConflict, "部署の段階が変更されました。開き直してください")
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings VALUES ('directory',?,?,?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
			string(raw), a.ID, store.Now()); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM user_roles WHERE source = 'directory'
			AND role_id NOT IN (SELECT value ->> 'roleId' FROM json_each(?, '$.rules'))`, string(raw))
		return err
	})
}

// applyDirectory は、確認した本人の属性とグループを利用者に反映する。created は、今登録したばかりか。
func applyDirectory(ctx context.Context, tx *sql.Tx, userID string, id Identity, st *directoryState, created bool) error {
	now, err := readDirectory(ctx, tx)
	if err != nil {
		return err
	}
	if now.raw != st.raw { // 古い対応で権限を付けない
		return fail(CodeConflict, "設定が変更されました。もう一度お試しください")
	}
	before, err := stringList(ctx, tx, "SELECT role_id FROM user_roles WHERE user_id = ? AND source = 'directory' ORDER BY role_id", userID)
	if err != nil {
		return err
	}
	if after := st.roles(id); !slices.Equal(before, after) {
		if _, err := tx.ExecContext(ctx, "DELETE FROM user_roles WHERE user_id = ? AND source = 'directory'", userID); err != nil {
			return err
		}
		for _, r := range after {
			if _, err := tx.ExecContext(ctx, "INSERT INTO user_roles SELECT ?, id, 'directory' FROM roles WHERE id = ?", userID, r); err != nil {
				return err
			}
		}
		slog.Info("ADに基づいてロールを変更しました", "user", userID, "before", before, "after", after)
	}
	if created || st.Sync {
		if err := applyProfile(ctx, tx, userID, id, st); err != nil {
			return err
		}
	}
	if !st.Sync {
		return nil
	}
	p := st.profile(id)
	in := UserInput{Email: p.Email, DisplayName: p.Name}
	if in.normalize() != nil {
		slog.Warn("ADの表示名かメールアドレスが正しくないため、反映しません", "user", userID)
		return nil
	}
	if _, err := tx.ExecContext(ctx, "UPDATE users SET display_name = ?, updated_at = ? WHERE id = ? AND display_name <> ?",
		in.DisplayName, store.Now(), userID, in.DisplayName); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE OR IGNORE users SET email = ?, updated_at = ? WHERE id = ? AND email <> ?`, in.Email, store.Now(), userID, in.Email)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var cur string
		if err := tx.QueryRowContext(ctx, "SELECT email FROM users WHERE id = ?", userID).Scan(&cur); err != nil {
			return err
		}
		if !strings.EqualFold(cur, in.Email) {
			slog.Warn("ADのメールアドレスは別のユーザーが使っているため、反映しません", "user", userID)
		}
	}
	return nil
}

// askDirectory は、IDとパスワードを使う問い合わせの回数を制限する。
func (s *Service) askDirectory(username, password string, ask func(d Directory, account string) error) error {
	d := s.opts.Directory
	if d == nil {
		return notFound("ログイン方法")
	}
	account, err := d.Account(username)
	if err != nil {
		return err
	}
	key := foldAccount(account)
	if wait := s.directoryFails.begin(key, d.MaxFailures, d.FailureWindow, time.Now()); wait > 0 {
		return fail(CodeRateLimited, "ログインの失敗が続いたため、しばらく受け付けません。%d分後に再度お試しください", int(wait/time.Minute)+1)
	}
	err = ask(d, account)
	switch {
	case err == nil:
		s.directoryFails.succeed(key)
	case errors.Is(err, ErrBadCredentials):
		return fail(CodeUnauthorized, "%s", ErrBadCredentials)
	default:
		s.directoryFails.undo(key)
	}
	return err
}

// signedIn は、ログイン中の人が入力を誤ったことを、ログイン切れと区別する。
func signedIn(err error) error {
	var e *Error
	if errors.As(err, &e) && e.Code == CodeUnauthorized {
		return invalid("%s", e.Message)
	}
	return err
}

// BrowseDirectory は、対応付けの画面で選ぶ候補をADから読む。入力されたパスワードは保存しない。
func (s *Service) BrowseDirectory(ctx context.Context, a Actor, username, password string) (out *DirectoryCatalog, err error) {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return nil, err
	}
	st, err := s.directoryState(ctx)
	if err != nil {
		return nil, err
	}
	attrs := slices.Clone(catalogAttrs)
	for _, r := range st.Rules {
		for _, c := range r.Conditions {
			if c.Kind == "attribute" && !slices.ContainsFunc(attrs, func(x string) bool { return strings.EqualFold(x, c.Attribute) }) {
				attrs = append(attrs, c.Attribute)
			}
		}
	}
	err = s.askDirectory(username, password, func(d Directory, account string) error {
		out, err = d.Browse(ctx, account, password, attrs)
		return err
	})
	return out, signedIn(err)
}

// DirectoryTest は、ある人がログインしたときの結果。
type DirectoryTest struct {
	DisplayName string              `json:"displayName"`
	Email       string              `json:"email"`
	Title       string              `json:"title"`
	Department  []OrgPart           `json:"department"`
	RoleIDs     []string            `json:"roleIds"`
	Attributes  map[string][]string `json:"attributes"`
}

// TestDirectory は、保存前の対応で target がどうなるかを調べる。何も変更しない。
func (s *Service) TestDirectory(ctx context.Context, a Actor, username, password, target string, set DirectorySettings) (*DirectoryTest, error) {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return nil, err
	}
	if err := set.normalize(); err != nil {
		return nil, err
	}
	var id Identity
	err := s.askDirectory(username, password, func(d Directory, account string) error {
		to, err := d.Account(target)
		if err != nil {
			return err
		}
		id, err = d.Lookup(ctx, account, password, to, set.query())
		return err
	})
	if err != nil {
		return nil, signedIn(err)
	}
	o, err := s.Org(ctx)
	if err != nil {
		return nil, err
	}
	p, attrs := set.profile(id), map[string][]string{}
	for _, name := range set.query().Attrs {
		attrs[name] = append([]string{}, id.Attrs[strings.ToLower(name)]...)
	}
	return &DirectoryTest{DisplayName: p.Name, Email: p.Email, Title: id.attr(set.Title), Department: set.Department.path(id, o.Levels),
		RoleIDs: set.roles(id), Attributes: attrs}, nil
}

package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/cool0707/leaf-base/internal/store"
)

const (
	ProviderOIDC = "oidc"
	ProviderAD   = "ad"

	// ExternalSessionTTL は社内の認証基盤でログインしたときの期限。
	// 認証基盤で無効にされた人が使い続けられる時間の上限になるので、短くする。
	ExternalSessionTTL = 12 * time.Hour
)

// ErrBadCredentials はIDかパスワードの誤り。失敗回数に数える。
var ErrBadCredentials = errors.New("ユーザー名またはパスワードが違います")

// Identity は認証基盤が確認した本人。
// 利用者との対応は Issuer と Subject だけで決める。メールアドレスは変わったり、別の人に付け替えられたりするため使わない。
type Identity struct {
	Provider, Issuer, Subject string
	Email, Name               string // 初回の登録と、設定された場合の更新にだけ使う

	// AD だけ。問い合わせた属性(名前は小文字)と、入れ子を含めて所属するグループのSID
	Attrs  map[string][]string
	Groups []string
}

// DirectoryOptions の上限は、ADのアカウントロックより先に受付を止めるためのもの。
type DirectoryOptions struct {
	Directory
	MaxFailures   int
	FailureWindow time.Duration
}

// lockGuard は、ADと同じ数え方(最後の失敗から window 過ぎたら0に戻る)で失敗を数える。
// 一定時間内の件数で数えると、間隔を空けた失敗でADの回数だけが増え、他人のアカウントをロックできてしまう。
type lockGuard struct {
	mu    sync.Mutex
	fails map[string]failure
}

type failure struct {
	n    int
	last time.Time
}

// begin は試行を先に失敗として数える。受け付けないときは、待つ時間を返す。
func (g *lockGuard) begin(key string, limit int, window time.Duration, now time.Time) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fails == nil {
		g.fails = map[string]failure{}
	}
	if len(g.fails) > 10000 {
		for k, f := range g.fails {
			if now.Sub(f.last) >= window {
				delete(g.fails, k)
			}
		}
	}
	f := g.fails[key]
	if now.Sub(f.last) >= window {
		f.n = 0
	}
	if f.n >= limit {
		return window - now.Sub(f.last)
	}
	g.fails[key] = failure{f.n + 1, now}
	return 0
}

// undo は、失敗ではなかった試行(パスワードは合っていた、または確認できなかった)を取り消す。
func (g *lockGuard) undo(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if f := g.fails[key]; f.n > 0 {
		f.n--
		g.fails[key] = f
	}
}

func (g *lockGuard) succeed(key string) {
	g.mu.Lock()
	delete(g.fails, key)
	g.mu.Unlock()
}

// foldAccount は、ADが同じ名前とみなす表記(大文字小文字、全角半角、濁点などの記号、かなの種類)をまとめる。
func foldAccount(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		if r >= 'ァ' && r <= 'ヶ' {
			return r - 'ァ' + 'ぁ'
		}
		return unicode.ToLower(r)
	}, norm.NFKD.String(s))
}

func (s *Service) checkDirectory(ctx context.Context, username, password string) (id Identity, st *directoryState, err error) {
	if st, err = s.directoryState(ctx); err != nil {
		return
	}
	err = s.askDirectory(username, password, func(d Directory, account string) error {
		id, err = d.Authenticate(ctx, account, password, st.query())
		return err
	})
	return
}

// LoginDirectory は社内のIDとパスワードでログインし、セッショントークンを返す。
func (s *Service) LoginDirectory(ctx context.Context, username, password string) (string, error) {
	id, st, err := s.checkDirectory(ctx, username, password)
	if err != nil {
		return "", err
	}
	return s.loginExternal(ctx, id, st)
}

// LinkDirectory はログイン中の利用者に、社内のアカウントを連携する。
func (s *Service) LinkDirectory(ctx context.Context, a Actor, username, password string) (string, error) {
	id, st, err := s.checkDirectory(ctx, username, password)
	if err != nil {
		return "", signedIn(err)
	}
	return s.linkExternal(ctx, a, id, st)
}

func identityUser(ctx context.Context, tx *sql.Tx, id Identity) (userID string, active bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT u.id, u.status = 'active' FROM identities i JOIN users u ON u.id = i.user_id
		WHERE i.provider = ? AND i.issuer = ? AND i.subject = ?`, id.Provider, id.Issuer, id.Subject).Scan(&userID, &active)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

func addIdentity(ctx context.Context, tx *sql.Tx, userID string, id Identity) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO identities (provider,issuer,subject,user_id,created_at) VALUES (?,?,?,?,?)",
		id.Provider, id.Issuer, id.Subject, userID, store.Now())
	return err
}

// LoginExternal は確認済みの本人としてログインする。初めての人は利用者として登録する。
func (s *Service) LoginExternal(ctx context.Context, id Identity) (string, error) {
	return s.loginExternal(ctx, id, nil)
}

func (s *Service) loginExternal(ctx context.Context, id Identity, st *directoryState) (token string, err error) {
	if id.Issuer == "" || id.Subject == "" {
		return "", errors.New("本人を特定する情報がありません")
	}
	err = s.core.Write(ctx, func(tx *sql.Tx) error {
		userID, active, err := identityUser(ctx, tx, id)
		if err != nil {
			return err
		}
		created := userID == ""
		if created {
			as := id
			if st != nil {
				as = st.profile(id)
			}
			if userID, err = s.registerExternal(ctx, tx, as); err != nil {
				return err
			}
		} else if !active {
			return fail(CodeForbidden, "このアカウントは無効です。管理者に連絡してください")
		}
		if st != nil {
			if err := applyDirectory(ctx, tx, userID, id, st, created); err != nil {
				return err
			}
		}
		token, err = newSession(ctx, tx, userID, ExternalSessionTTL)
		return err
	})
	return
}

func (s *Service) registerExternal(ctx context.Context, tx *sql.Tx, id Identity) (string, error) {
	if ok, err := hasUsers(ctx, tx); err != nil {
		return "", err
	} else if !ok { // ここで登録すると、最初の管理者を作れなくなる
		return "", fail(CodeConflict, "初期設定が済んでいません。先に管理者を作成してください")
	}
	roles, err := s.newUserRoles(ctx, tx)
	if err != nil {
		return "", err
	}
	in := UserInput{Email: id.Email, DisplayName: cmp.Or(strings.TrimSpace(id.Name), id.Email), RoleIDs: roles}
	if in.normalize() != nil {
		return "", fail(CodeForbidden, "社内アカウントにメールアドレスが登録されていないため、ログインできません。管理者に連絡してください")
	}
	userID := newID()
	err = insertUser(ctx, tx, userID, in, "")
	var e *Error
	if errors.As(err, &e) && e.Code == CodeConflict {
		return "", fail(CodeConflict, "同じメールアドレスのユーザーが登録されています。leaf-baseのパスワードでログインし、右上のメニューの「ログイン方法」から連携してください。パスワードがない場合は管理者に連絡してください")
	}
	if err != nil {
		return "", err
	}
	return userID, addIdentity(ctx, tx, userID, id)
}

// newUserRoles は設定されたロール名をIDにする。システム管理の権限は、自動では決して付けない。
func (s *Service) newUserRoles(ctx context.Context, tx *sql.Tx) (ids []string, err error) {
	for _, name := range s.opts.NewUserRoles {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id FROM roles r WHERE name = ?
			AND NOT EXISTS (SELECT 1 FROM permissions WHERE role_id = r.id AND action = ?)`, name, ActionSystemAdmin).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			slog.Warn("newUserRoles のロールは、存在しないかシステム管理の権限を含むため付けません", "role", name)
			continue
		}
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// LinkExternal はログイン中の利用者に、確認済みの社内アカウントを連携し、新しいセッションを返す。
// 退職などで社内アカウントが止まれば使えなくなるよう、管理者以外はパスワードでのログインをやめる。
func (s *Service) LinkExternal(ctx context.Context, a Actor, id Identity) (string, error) {
	return s.linkExternal(ctx, a, id, nil)
}

func (s *Service) linkExternal(ctx context.Context, a Actor, id Identity, st *directoryState) (token string, err error) {
	if id.Issuer == "" || id.Subject == "" {
		return "", errors.New("本人を特定する情報がありません")
	}
	err = s.core.Write(ctx, func(tx *sql.Tx) error {
		userID, _, err := identityUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if userID != "" && userID != a.ID {
			return fail(CodeConflict, "この社内アカウントは、別のユーザーに連携されています。管理者に連絡してください")
		}
		if userID == "" {
			err := addIdentity(ctx, tx, a.ID, id)
			if store.IsUnique(err) {
				return fail(CodeConflict, "既に別の社内アカウントと連携しています。変更するには、管理者に連携の解除を依頼してください")
			}
			if err != nil {
				return err
			}
		}
		if !a.IsAdmin() {
			if err := setPassword(ctx, tx, a.ID, ""); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", a.ID); err != nil {
			return err
		}
		if st != nil {
			if err := applyDirectory(ctx, tx, a.ID, id, st, false); err != nil {
				return err
			}
		}
		token, err = newSession(ctx, tx, a.ID, ExternalSessionTTL)
		return err
	})
	return
}

// Unlink は連携を解除する。システム管理者だけが行える。
func (s *Service) Unlink(ctx context.Context, a Actor, userID, provider string) error {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return err
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM identities WHERE user_id = ? AND provider = ?", userID, provider)
		if err := affected(res, err, "連携"); err != nil {
			return err
		}
		if provider == ProviderAD { // もう更新されないので、自動で付いたロールも外す
			if _, err := tx.ExecContext(ctx, "DELETE FROM user_roles WHERE user_id = ? AND source = 'directory'", userID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", userID)
		return err
	})
}

// loginsSQL は利用者(u)が使えるログイン方法をカンマ区切りで返す。
const loginsSQL = `(SELECT coalesce(group_concat(m), '') FROM (SELECT 'password' m WHERE u.password_hash <> ''
	UNION ALL SELECT provider FROM identities WHERE user_id = u.id))`

func splitList(s string) []string {
	out := strings.FieldsFunc(s, func(r rune) bool { return r == ',' })
	slices.Sort(out)
	return out
}

// Logins は本人が使えるログイン方法。
func (s *Service) Logins(ctx context.Context, a Actor) (out []string, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		var v string
		err := tx.QueryRowContext(ctx, "SELECT "+loginsSQL+" FROM users u WHERE id = ?", a.ID).Scan(&v)
		out = splitList(v)
		return err
	})
	return
}

package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/cool0707/leaf-base/internal/store"
)

const (
	ActionSystemAdmin = "system.admin" // すべての操作
	ActionAppManage   = "app.manage"   // アプリの構造変更(レコード操作を含む)
	ActionRecordRead  = "record.read"
	ActionRecordWrite = "record.write" // 本番レコードの編集(ブランチでの編集を含む)
	ActionBranchWrite = "branch.write" // データブランチでの編集。本番は変更できない
	ActionBranchMerge = "branch.merge" // データブランチの承認と本番反映

	SessionTTL        = 14 * 24 * time.Hour
	minPasswordLength = 10
)

// implied は、ある権限が含む他の権限。
var implied = map[string][]string{
	ActionAppManage:   {ActionRecordRead, ActionRecordWrite, ActionBranchWrite, ActionBranchMerge},
	ActionRecordWrite: {ActionRecordRead, ActionBranchWrite},
	ActionBranchWrite: {ActionRecordRead},
	ActionBranchMerge: {ActionRecordRead},
}

type Permission struct {
	AppID  string `json:"appId"` // "*" は全アプリ
	Action string `json:"action"`
}

// Actor は操作の主体。
type Actor struct {
	ID    string       `json:"id"`
	Email string       `json:"email"`
	Name  string       `json:"displayName"`
	Perms []Permission `json:"permissions"`
}

func (a Actor) IsAdmin() bool { return a.Can(ActionSystemAdmin, "*") }

func (a Actor) Can(action, appID string) bool {
	if base, _, ok := strings.Cut(appID, "@"); ok { // 開発ブランチの中では、何をするにもアプリの管理権限が要る
		action, appID = ActionAppManage, base
	}
	for _, p := range a.Perms {
		if p.Action == ActionSystemAdmin {
			return true
		}
		if (p.AppID == "*" || p.AppID == appID) && (p.Action == action || slices.Contains(implied[p.Action], action)) {
			return true
		}
	}
	return false
}

func (a Actor) require(action, appID string) error {
	if a.Can(action, appID) {
		return nil
	}
	return fail(CodeForbidden, "この操作を行う権限がありません")
}

// --- パスワード ---

const argonTime, argonMemory, argonThreads = 2, 19 * 1024, 1

// hash は同時実行数を絞り、ログイン試行の集中でメモリを使い切らないようにする。
func (s *Service) hash(password string, salt []byte) []byte {
	s.hashSlots <- struct{}{}
	defer func() { <-s.hashSlots }()
	return argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, 32)
}

func (s *Service) hashPassword(password string) (string, error) {
	if utf8.RuneCountInString(password) < minPasswordLength {
		return "", invalid("パスワードは%d文字以上にしてください", minPasswordLength)
	}
	if len(password) > 1024 {
		return "", invalid("パスワードが長すぎます")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		enc.EncodeToString(salt), enc.EncodeToString(s.hash(password, salt))), nil
}

func (s *Service) checkPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || len(password) > 1024 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(s.hash(password, salt), want) == 1
}

// loginLimiter はアカウント単位で連続失敗を制限する。
type loginLimiter struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

const loginWindow, loginMaxFails = 15 * time.Minute, 10

// begin は試行を先に失敗として数える。並行した試行で上限をすり抜けられないようにするため。
func (l *loginLimiter) begin(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.fails == nil {
		l.fails = map[string][]time.Time{}
	}
	if len(l.fails) > 10000 {
		for k, v := range l.fails {
			if now.Sub(v[len(v)-1]) > loginWindow {
				delete(l.fails, k)
			}
		}
	}
	recent := l.fails[key][:0]
	for _, t := range l.fails[key] {
		if now.Sub(t) < loginWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) >= loginMaxFails {
		l.fails[key] = recent
		return false
	}
	l.fails[key] = append(recent, now)
	return true
}

func (l *loginLimiter) succeed(key string) {
	l.mu.Lock()
	delete(l.fails, key)
	l.mu.Unlock()
}

// --- 初期設定 ---

func hasUsers(ctx context.Context, q querier) (ok bool, err error) {
	err = q.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM users)").Scan(&ok)
	return
}

func (s *Service) initSetupToken(ctx context.Context) error {
	return s.core.Read(ctx, func(tx *sql.Tx) error {
		if ok, err := hasUsers(ctx, tx); ok || err != nil {
			return err
		}
		s.setupToken = rand.Text()
		return nil
	})
}

// SetupToken は初期管理者の作成に必要な合言葉。利用者が既にいれば空。
func (s *Service) SetupToken() string { return s.setupToken }

func (s *Service) NeedsSetup(ctx context.Context) (need bool, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		ok, err := hasUsers(ctx, tx)
		need = !ok
		return err
	})
	return
}

// Setup は最初の管理者を作る。
func (s *Service) Setup(ctx context.Context, token, email, name, password string) error {
	if s.setupToken == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.setupToken)) != 1 {
		return fail(CodeForbidden, "セットアップトークンが正しくありません。起動したときに表示されたアドレスを開き直すか、ログにあるトークンを入力してください")
	}
	hash, err := s.hashPassword(password)
	if err != nil {
		return err
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		if ok, err := hasUsers(ctx, tx); err != nil {
			return err
		} else if ok {
			return fail(CodeConflict, "初期設定は完了しています")
		}
		return insertUser(ctx, tx, newID(), UserInput{Email: email, DisplayName: name, RoleIDs: []string{"admin"}}, hash)
	})
}

// --- セッション ---

func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// Login は認証に成功するとセッショントークンを返す。
func (s *Service) Login(ctx context.Context, email, password string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(email))
	if !s.logins.begin(key) {
		return "", fail(CodeRateLimited, "ログインの失敗が続いたため、しばらく受け付けません。15分後に再度お試しください")
	}
	var id, hash string
	err := s.core.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT id, password_hash FROM users WHERE email = ? AND status = 'active'", key).Scan(&id, &hash)
	})
	if errors.Is(err, sql.ErrNoRows) || err == nil && hash == "" { // 社内アカウントだけの利用者には、パスワードがない
		s.hash(password[:min(len(password), 1024)], make([]byte, 16)) // 応答時間から利用者の有無を推測させない
		return "", fail(CodeUnauthorized, "メールアドレスまたはパスワードが違います")
	}
	if err != nil {
		return "", err
	}
	if !s.checkPassword(hash, password) {
		return "", fail(CodeUnauthorized, "メールアドレスまたはパスワードが違います")
	}
	s.logins.succeed(key)
	var token string
	err = s.core.Write(ctx, func(tx *sql.Tx) (err error) {
		token, err = newSession(ctx, tx, id, SessionTTL)
		return err
	})
	return token, err
}

func newSession(ctx context.Context, tx *sql.Tx, userID string, ttl time.Duration) (string, error) {
	token, now := rand.Text(), time.Now()
	if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at < ?", store.Time(now)); err != nil {
		return "", err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO sessions VALUES (?,?,?,?)",
		tokenHash(token), userID, store.Time(now), store.Time(now.Add(ttl)))
	return token, err
}

func (s *Service) Logout(ctx context.Context, token string) error {
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash = ?", tokenHash(token))
		return err
	})
}

// Authenticate はセッショントークンから操作主体を得る。権限変更は次のリクエストから効く。
func (s *Service) Authenticate(ctx context.Context, token string) (a Actor, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT u.id, u.email, u.display_name FROM sessions s JOIN users u ON u.id = s.user_id
			WHERE s.token_hash = ? AND s.expires_at > ? AND u.status = 'active'`, tokenHash(token), store.Now()).
			Scan(&a.ID, &a.Email, &a.Name)
		if errors.Is(err, sql.ErrNoRows) {
			return fail(CodeUnauthorized, "ログインしてください")
		}
		if err != nil {
			return err
		}
		a.Perms, err = collect(ctx, tx, scanPermission, `SELECT DISTINCT p.app_id, p.action FROM user_roles r
			JOIN permissions p ON p.role_id = r.role_id WHERE r.user_id = ?`, a.ID)
		return err
	})
	return
}

func scanPermission(r *sql.Rows) (p Permission, err error) {
	err = r.Scan(&p.AppID, &p.Action)
	return
}

// ChangePassword は本人によるパスワード変更。すべてのセッションを無効にする。
func (s *Service) ChangePassword(ctx context.Context, a Actor, current, next string) error {
	if !s.logins.begin(strings.ToLower(a.Email)) {
		return fail(CodeRateLimited, "失敗が続いたため、しばらく受け付けません")
	}
	var old string
	if err := s.core.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT password_hash FROM users WHERE id = ?", a.ID).Scan(&old)
	}); err != nil {
		return err
	}
	if old == "" {
		return invalid("社内アカウントでログインしているため、変更するパスワードはありません")
	}
	if !s.checkPassword(old, current) {
		return invalid("現在のパスワードが違います")
	}
	s.logins.succeed(strings.ToLower(a.Email))
	hash, err := s.hashPassword(next)
	if err != nil {
		return err
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error { return setPassword(ctx, tx, a.ID, hash) })
}

func setPassword(ctx context.Context, tx *sql.Tx, userID, hash string) error {
	if _, err := tx.ExecContext(ctx, "UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?", hash, store.Now(), userID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", userID)
	return err
}

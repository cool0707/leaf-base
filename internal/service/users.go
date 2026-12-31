package service

import (
	"context"
	"database/sql"
	"net/mail"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cool0707/leaf-base/internal/store"
)

// UserRef は全利用者に公開してよい情報だけを持つ。
type UserRef struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Active      bool   `json:"active"`

	DepartmentID string `json:"departmentId"` // 所属なしは空
	Title        string `json:"title"`        // 役職

	AvatarColor string `json:"avatarColor"` // 丸いアイコンの背景色。空なら標準の色
	AvatarFile  string `json:"avatarFile"`  // プロフィール画像のファイル名。なければ空
}

type User struct {
	UserRef
	Email     string   `json:"email"`
	RoleIDs   []string `json:"roleIds"`
	AutoRoles []string `json:"autoRoleIds"` // ADから自動で付いたロール
	Logins    []string `json:"logins"`      // password / oidc / ad
	CreatedAt string   `json:"createdAt"`
}

type UserInput struct {
	Email       string   `json:"email"`
	DisplayName string   `json:"displayName"`
	RoleIDs     []string `json:"roleIds"`
	Password    string   `json:"password"` // 更新時は空なら変更しない
	Active      bool     `json:"active"`

	DepartmentID string `json:"departmentId"`
	Title        string `json:"title"`
}

func (in *UserInput) normalize() error {
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if addr, err := mail.ParseAddress(in.Email); err != nil || addr.Address != in.Email {
		return invalid("メールアドレスの形式が正しくありません")
	}
	if in.DisplayName == "" {
		return invalid("表示名を入力してください")
	}
	if in.Title = strings.TrimSpace(in.Title); utf8.RuneCountInString(in.Title) > maxOrgName {
		return invalid("役職は%d文字以内にしてください", maxOrgName)
	}
	return nil
}

// ListUserRefs は担当者選択などに使う全社員の一覧。
func (s *Service) ListUserRefs(ctx context.Context) (out []UserRef, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		out, err = collect(ctx, tx, func(r *sql.Rows) (u UserRef, err error) {
			err = r.Scan(&u.ID, &u.DisplayName, &u.Active, &u.DepartmentID, &u.Title, &u.AvatarColor, &u.AvatarFile)
			return
		}, "SELECT id, display_name, status = 'active', coalesce(department_id, ''), title, avatar_color, avatar_file FROM users ORDER BY display_name, id")
		return err
	})
	return
}

func (s *Service) ListUsers(ctx context.Context, a Actor) (out []User, err error) {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return nil, err
	}
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		out, err = collect(ctx, tx, func(r *sql.Rows) (u User, err error) {
			var roles, auto, logins string
			err = r.Scan(&u.ID, &u.DisplayName, &u.Active, &u.DepartmentID, &u.Title, &u.AvatarColor, &u.AvatarFile, &u.Email, &u.CreatedAt, &roles, &auto, &logins)
			u.Logins = splitList(logins)
			u.RoleIDs, u.AutoRoles = splitList(roles), splitList(auto)
			return
		}, `SELECT id, display_name, status = 'active', coalesce(department_id, ''), title, avatar_color, avatar_file, email, created_at,
			coalesce((SELECT group_concat(role_id) FROM user_roles WHERE user_id = u.id AND source = 'manual'), ''),
			coalesce((SELECT group_concat(role_id) FROM user_roles WHERE user_id = u.id AND source = 'directory'), ''), `+loginsSQL+` FROM users u ORDER BY display_name, id`)
		return err
	})
	return
}

func insertUser(ctx context.Context, tx *sql.Tx, id string, in UserInput, hash string) error {
	if err := in.normalize(); err != nil {
		return err
	}
	if in.DepartmentID != "" {
		if err := departmentExists(ctx, tx, in.DepartmentID); err != nil {
			return err
		}
	}
	now := store.Now()
	_, err := tx.ExecContext(ctx, `INSERT INTO users (id,email,display_name,password_hash,created_at,updated_at,department_id,title) VALUES (?,?,?,?,?,?,?,?)`,
		id, in.Email, in.DisplayName, hash, now, now, null(in.DepartmentID), in.Title)
	if store.IsUnique(err) {
		return fail(CodeConflict, "このメールアドレスは既に登録されています")
	}
	if err != nil {
		return err
	}
	return setRoles(ctx, tx, id, in.RoleIDs)
}

func setRoles(ctx context.Context, tx *sql.Tx, userID string, roleIDs []string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM user_roles WHERE user_id = ? AND source = 'manual'", userID); err != nil {
		return err
	}
	for _, r := range roleIDs {
		res, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO user_roles SELECT ?, id, 'manual' FROM roles WHERE id = ?", userID, r)
		if err := affected(res, err, "ロール"); err != nil {
			return err
		}
	}
	return nil
}

// ensureAdmin は管理者が1人もいなくなる変更を拒否する。
// ADから自動で付いた管理者は、ADの変更でいなくなり得るので数えない。
func ensureAdmin(ctx context.Context, tx *sql.Tx) error {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users u JOIN user_roles r ON r.user_id = u.id
		JOIN permissions p ON p.role_id = r.role_id WHERE u.status = 'active' AND r.source = 'manual' AND p.action = ?`, ActionSystemAdmin).Scan(&n)
	if err == nil && n == 0 {
		return fail(CodeConflict, "有効な管理者が1人以上必要です(ADから自動で付いた管理者は数えません)")
	}
	return err
}

func (s *Service) CreateUser(ctx context.Context, a Actor, in UserInput) (string, error) {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return "", err
	}
	hash, err := s.hashPassword(in.Password)
	if err != nil {
		return "", err
	}
	id := newID()
	return id, s.core.Write(ctx, func(tx *sql.Tx) error { return insertUser(ctx, tx, id, in, hash) })
}

func (s *Service) UpdateUser(ctx context.Context, a Actor, id string, in UserInput) error {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return err
	}
	if err := in.normalize(); err != nil {
		return err
	}
	var hash string
	if in.Password != "" {
		var err error
		if hash, err = s.hashPassword(in.Password); err != nil {
			return err
		}
	}
	status := "active"
	if !in.Active {
		status = "disabled"
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		if in.DepartmentID != "" {
			if err := departmentExists(ctx, tx, in.DepartmentID); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, "UPDATE users SET email = ?, display_name = ?, status = ?, department_id = ?, title = ?, updated_at = ? WHERE id = ?",
			in.Email, in.DisplayName, status, null(in.DepartmentID), in.Title, store.Now(), id)
		if store.IsUnique(err) {
			return fail(CodeConflict, "このメールアドレスは既に登録されています")
		}
		if err := affected(res, err, "ユーザー"); err != nil {
			return err
		}
		if err := setRoles(ctx, tx, id, in.RoleIDs); err != nil {
			return err
		}
		if hash != "" {
			if err := setPassword(ctx, tx, id, hash); err != nil {
				return err
			}
		}
		if !in.Active {
			if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", id); err != nil {
				return err
			}
		}
		return ensureAdmin(ctx, tx)
	})
}

type Role struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Permissions []Permission `json:"permissions"`
}

func (s *Service) ListRoles(ctx context.Context, a Actor) (out []Role, err error) {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return nil, err
	}
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		out, err = collect(ctx, tx, func(r *sql.Rows) (v Role, err error) { err = r.Scan(&v.ID, &v.Name); return },
			"SELECT id, name FROM roles ORDER BY rowid")
		if err != nil {
			return err
		}
		for i := range out {
			if out[i].Permissions, err = collect(ctx, tx, scanPermission,
				"SELECT app_id, action FROM permissions WHERE role_id = ? ORDER BY app_id, action", out[i].ID); err != nil {
				return err
			}
		}
		return nil
	})
	return
}

// SaveRole はロールを作成または置換する。role.ID が空なら作成。
func (s *Service) SaveRole(ctx context.Context, a Actor, role Role) (string, error) {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return "", err
	}
	role.Name = strings.TrimSpace(role.Name)
	if role.Name == "" {
		return "", invalid("ロール名を入力してください")
	}
	err := s.core.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if role.ID == "" {
			role.ID = newID()
			_, err = tx.ExecContext(ctx, "INSERT INTO roles VALUES (?,?)", role.ID, role.Name)
		} else {
			var res sql.Result
			res, err = tx.ExecContext(ctx, "UPDATE roles SET name = ? WHERE id = ?", role.Name, role.ID)
			if err == nil {
				err = affected(res, nil, "ロール")
			}
		}
		if store.IsUnique(err) {
			return fail(CodeConflict, "同じ名前のロールがあります")
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM permissions WHERE role_id = ?", role.ID); err != nil {
			return err
		}
		for _, p := range role.Permissions {
			if !slices.Contains([]string{ActionSystemAdmin, ActionAppManage, ActionRecordRead, ActionRecordWrite, ActionBranchWrite, ActionBranchMerge}, p.Action) {
				return invalid("不明な権限です: %s", p.Action)
			}
			if p.Action == ActionSystemAdmin && p.AppID != "*" {
				return invalid("システム管理権限はアプリ単位では付与できません")
			}
			if p.AppID != "*" {
				if _, err := s.mainApp(p.AppID); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO permissions VALUES (?,?,?)", role.ID, p.AppID, p.Action); err != nil {
				return err
			}
		}
		return ensureAdmin(ctx, tx)
	})
	return role.ID, err
}

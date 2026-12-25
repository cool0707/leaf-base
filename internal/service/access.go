package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/cool0707/leaf-base/internal/store"
)

// テーブルと項目ごとの権限。
//
// 設定のないテーブル・項目には、アプリの権限がそのまま効く。設定があれば、挙げたロールの人だけが、決めた範囲で使える。
// アプリの権限より広がることはない。アプリの管理者は構造そのものを変えられるため、制限の対象にしない。
//
// 読み取りは visible が返す「その人に見える定義」だけを使って組み立てる。見えない項目は定義にないのと同じになり、
// 一覧・検索・絞り込み・並べ替え・履歴のどれからも漏れない。書き込みは全項目の検証が要るため元の定義を使い、
// 項目の hidden と ReadOnly を見て断る。

type access int

const (
	accessNone access = iota
	accessRead
	accessWrite
)

var accessLevels = map[string]access{"read": accessRead, "write": accessWrite}

type accessKey struct{ app, object, field string } // field が空ならテーブル全体

// AccessRule は1つの対象への設定。Grants にないロールは使えない。
type AccessRule struct {
	ObjectID string            `json:"objectId"`
	FieldID  string            `json:"fieldId"`
	Grants   map[string]string `json:"grants"` // ロールID -> read, write
}

// AccessRole はロールと、このアプリに対して持つ権限。
type AccessRole struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Actions []string `json:"actions"`
}

type AccessSettings struct {
	Roles []AccessRole `json:"roles"`
	Rules []AccessRule `json:"rules"`
}

// loadActor は権限を含めて操作主体を組み立てる。Actor は必ずここで作る。
func loadActor(ctx context.Context, tx *sql.Tx, id string) (a Actor, err error) {
	if err = tx.QueryRowContext(ctx, "SELECT id, email, display_name FROM users WHERE id = ?", id).Scan(&a.ID, &a.Email, &a.Name); err != nil {
		return
	}
	if a.Perms, err = collect(ctx, tx, scanPermission, `SELECT DISTINCT p.app_id, p.action FROM user_roles r
		JOIN permissions p ON p.role_id = r.role_id WHERE r.user_id = ?`, id); err != nil {
		return
	}
	a.limits = map[accessKey]access{}
	_, err = collect(ctx, tx, func(r *sql.Rows) (struct{}, error) {
		var k accessKey
		var v access
		err := r.Scan(&k.app, &k.object, &k.field, &v)
		a.limits[k] = v
		return struct{}{}, err
	}, `SELECT app_id, object_id, field_id, coalesce((SELECT max(CASE g.value WHEN 'write' THEN 2 WHEN 'read' THEN 1 ELSE 0 END)
		FROM json_each(access_rules.grants) g JOIN user_roles u ON u.role_id = g.key WHERE u.user_id = ?), 0) FROM access_rules`, id)
	return
}

func (a Actor) limit(appID, objectID, fieldID string) access {
	if a.Can(ActionAppManage, appID) {
		return accessWrite
	}
	if v, ok := a.limits[accessKey{appID, objectID, fieldID}]; ok {
		return v
	}
	return accessWrite
}

// canIn は、アプリの権限とテーブルの設定の両方で action が許されているかを返す。
// 承認は内容を見て判断する操作なので、テーブルを閲覧できればよい。
func (a Actor) canIn(action, appID, objectID string) bool {
	need := accessRead
	if action == ActionRecordWrite || action == ActionBranchWrite {
		need = accessWrite
	}
	return a.Can(action, appID) && a.limit(appID, objectID, "") >= need
}

func (a Actor) requireIn(action, appID, objectID string) error {
	if a.canIn(action, appID, objectID) {
		return nil
	}
	return fail(CodeForbidden, "この操作を行う権限がありません")
}

// restrict は、a に見えない・編集できないテーブルと項目に印を付ける。
func (sc *Schema) restrict(a Actor, appID string) {
	if a.Can(ActionAppManage, appID) {
		return
	}
	for i, o := range sc.Objects {
		sc.Objects[i] = o.markedFor(a, appID)
	}
	for _, o := range sc.Objects {
		for i := range o.Fields {
			// 参照先のテーブルが見えなければ、選ぶこともできない
			if t, err := sc.object(o.Fields[i].Options.TargetObjectID); err == nil && t.hidden {
				o.Fields[i].ReadOnly = true
			}
		}
	}
}

func (o *Object) markedFor(a Actor, appID string) *Object {
	out := *o
	out.Fields = slices.Clone(o.Fields)
	table := a.limit(appID, o.ID, "")
	if !a.Can(ActionRecordRead, appID) {
		table = accessNone
	}
	out.hidden, out.ReadOnly = table == accessNone, table == accessRead
	for i := range out.Fields {
		f := &out.Fields[i]
		v := min(table, a.limit(appID, o.ID, f.ID))
		f.hidden, f.ReadOnly = v == accessNone, v == accessRead
	}
	for again := true; again; { // 見えない項目から決まる値も見せない。数式は別の数式からも使われる
		again = false
		for i := range out.Fields {
			if f := &out.Fields[i]; !f.hidden && (out.usesHidden(f.Options.Formula) || f.Options.Auto != nil && out.usesHidden(f.Options.Auto.Formula)) {
				f.hidden, again = true, true
			}
		}
	}
	return &out
}

func (o *Object) usesHidden(formula string) bool {
	return formula != "" && slices.ContainsFunc(o.Fields, func(f Field) bool {
		return f.hidden && strings.Contains(formula, "{"+f.ID+"}")
	})
}

// visible は、見えないテーブルと項目を取り除いた定義を返す。
func (sc *Schema) visible() *Schema {
	out := &Schema{Version: sc.Version, Objects: []*Object{}}
	for _, o := range sc.Objects {
		if !o.hidden {
			out.Objects = append(out.Objects, o.visible())
		}
	}
	return out
}

func (o *Object) visible() *Object {
	if !slices.ContainsFunc(o.Fields, func(f Field) bool { return f.hidden }) {
		return o
	}
	out := *o
	out.Fields, out.Views = []Field{}, []View{}
	for _, f := range o.Fields {
		if f.hidden {
			continue
		}
		if r := f.Options.Rule; r != nil && o.usesHidden(r.Formula) {
			f.Options.Rule = nil
			if r := (Rule{Min: r.Min, Max: r.Max, MinLength: r.MinLength, MaxLength: r.MaxLength, Pattern: r.Pattern, Message: r.Message}); r != (Rule{Message: r.Message}) {
				f.Options.Rule = &r
			}
		}
		out.Fields = append(out.Fields, f)
	}
	if _, ok := out.field(o.TitleFieldID); !ok {
		out.TitleFieldID = ""
	}
	for _, v := range o.Views {
		// 絞り込みを外して見せるとビューの名前と中身が合わなくなるため、ビューごと見せない
		if slices.ContainsFunc(v.Config.Filters, func(x Filter) bool { _, ok := out.field(x.Field); return !ok }) {
			continue
		}
		v.Config = v.Config.clean(&out)
		out.Views = append(out.Views, v)
	}
	return &out
}

// seenBy は、通知を受け取る人に見える定義を返す。テーブルが見えなければ nil。
func (s *Service) seenBy(ctx context.Context, userID, appID string, o *Object) (seen *Object, err error) {
	var to Actor
	if err = s.core.Read(ctx, func(tx *sql.Tx) (err error) { to, err = loadActor(ctx, tx, userID); return }); err != nil {
		return nil, err
	}
	if m := o.markedFor(to, appID); !m.hidden {
		seen = m.visible()
	}
	return
}

// Access はアプリのテーブル・項目ごとの権限の設定を返す。
func (s *Service) Access(ctx context.Context, a Actor, appID string) (out AccessSettings, err error) {
	if err := a.require(ActionAppManage, appID); err != nil {
		return out, err
	}
	if _, err := s.mainApp(appID); err != nil {
		return out, err
	}
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		if out.Roles, err = collect(ctx, tx, func(r *sql.Rows) (v AccessRole, err error) {
			var actions string
			if err = r.Scan(&v.ID, &v.Name, &actions); err == nil {
				err = json.Unmarshal([]byte(actions), &v.Actions)
			}
			return
		}, `SELECT id, name, (SELECT json_group_array(DISTINCT action) FROM permissions WHERE role_id = roles.id AND app_id IN ('*', ?))
			FROM roles ORDER BY rowid`, appID); err != nil {
			return err
		}
		out.Rules, err = collect(ctx, tx, func(r *sql.Rows) (v AccessRule, err error) {
			var grants string
			if err = r.Scan(&v.ObjectID, &v.FieldID, &grants); err == nil {
				err = json.Unmarshal([]byte(grants), &v.Grants)
			}
			return
		}, "SELECT object_id, field_id, grants FROM access_rules WHERE app_id = ? ORDER BY object_id, field_id", appID)
		return err
	})
	return
}

// SaveAccess はテーブルとその項目の設定をまとめて置き換える。rules にない対象は、制限のない状態に戻る。
func (s *Service) SaveAccess(ctx context.Context, a Actor, appID, objectID string, rules []AccessRule) error {
	if err := a.require(ActionAppManage, appID); err != nil {
		return err
	}
	db, err := s.mainApp(appID) // 開発ブランチには設定を持たせず、常に本番のものを使う
	if err != nil {
		return err
	}
	var o *Object
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		sc, err := loadSchema(ctx, tx)
		if err == nil {
			o, err = sc.object(objectID)
		}
		return err
	}); err != nil {
		return err
	}
	targets := []string{""}
	for _, f := range o.Fields {
		targets = append(targets, f.ID)
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		// 今はない項目の設定は残す。復元で項目が戻ったときに、制限が外れた状態にしないため
		if _, err := tx.ExecContext(ctx, `DELETE FROM access_rules WHERE app_id = ? AND object_id = ?
			AND field_id IN (SELECT value FROM json_each(?))`, appID, objectID, jsonOf(targets)); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, r := range rules {
			if !slices.Contains(targets, r.FieldID) {
				return fail(CodeConflict, "項目が変更されています。再読み込みしてください")
			}
			if seen[r.FieldID] {
				return invalid("同じ対象の設定が重複しています")
			}
			seen[r.FieldID] = true
			for role, level := range r.Grants {
				if accessLevels[level] == accessNone {
					return invalid("不明な権限です: %s", level)
				}
				var ok bool
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM roles WHERE id = ?)", role).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return notFound("ロール")
				}
			}
			if r.Grants == nil {
				r.Grants = map[string]string{}
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO access_rules VALUES (?,?,?,?,?,?)",
				appID, objectID, r.FieldID, jsonOf(r.Grants), a.ID, store.Now()); err != nil {
				return fmt.Errorf("save access: %w", err)
			}
		}
		return nil
	})
}

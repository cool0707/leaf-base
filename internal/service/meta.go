package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/cool0707/leaf-base/internal/store"
)

type FieldType string

const (
	TypeText        FieldType = "text"
	TypeLongText    FieldType = "longtext"
	TypeInteger     FieldType = "integer"
	TypeDecimal     FieldType = "decimal"
	TypeBoolean     FieldType = "boolean"
	TypeDate        FieldType = "date"
	TypeDateTime    FieldType = "datetime"
	TypeSelect      FieldType = "select"
	TypeMultiSelect FieldType = "multiselect"
	TypeUser        FieldType = "user"
	TypeRelation    FieldType = "relation"
	TypeFormula     FieldType = "formula" // 他の項目から計算する。DBに列はない
)

func (t FieldType) sqlType() string {
	switch t {
	case TypeInteger, TypeDecimal, TypeBoolean:
		return "INTEGER"
	case TypeText, TypeLongText, TypeDate, TypeDateTime, TypeSelect, TypeMultiSelect, TypeUser, TypeRelation:
		return "TEXT"
	case TypeFormula: // 列を作らないので使わない
		return "NULL"
	}
	return ""
}

func (t FieldType) canBeUnique() bool {
	return t == TypeText || t == TypeInteger || t == TypeDecimal || t == TypeDate || t == TypeRelation || t == TypeUser
}

type Choice struct {
	ID    string `json:"id"` // 空で送ると新規。レコードにはこのIDを格納するため、ラベルは自由に変えられる
	Label string `json:"label"`
}

type FieldOptions struct {
	Choices        []Choice `json:"choices,omitempty"`        // select, multiselect
	Scale          int      `json:"scale,omitempty"`          // decimal の小数桁数
	TargetObjectID string   `json:"targetObjectId,omitempty"` // relation
	Notify         bool     `json:"notify,omitempty"`         // user: 設定された人へ通知する

	Format  string    `json:"format,omitempty"`  // 表示形式。Excel の書式記号。空なら標準
	Default any       `json:"default,omitempty"` // 初期値
	Rule    *Rule     `json:"rule,omitempty"`    // 入力規則
	Auto    *Auto     `json:"auto,omitempty"`    // 入力せず、保存するときに自動で入れる
	Formula string    `json:"formula,omitempty"` // formula の式。項目は {ID} で表す。scale は結果の小数桁数
	Result  FieldType `json:"result,omitempty"`  // formula の結果の型。式から決まる
}

type Field struct {
	ID       string       `json:"id"`
	Label    string       `json:"label"`
	Type     FieldType    `json:"type"`
	Required bool         `json:"required"`
	Unique   bool         `json:"unique"`
	Options  FieldOptions `json:"options"`
	ReadOnly bool         `json:"readOnly,omitempty"` // 見ている人が編集できない(restrict が付ける)

	hidden             bool // 見ている人には見えない
	objectID, physical string
}

func (f Field) col() string { return `"` + f.physical + `"` }

type Filter struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value,omitempty"`
}

type Sort struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

type ViewConfig struct {
	Columns []string `json:"columns"` // 空なら全フィールド
	Filters []Filter `json:"filters"`
	Sort    []Sort   `json:"sort"`
}

type View struct {
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Config ViewConfig `json:"config"`

	objectID string
}

type Object struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	Description  string  `json:"description"`
	TitleFieldID string  `json:"titleFieldId"` // 空なら最初の文字列フィールド
	Fields       []Field `json:"fields"`
	Views        []View  `json:"views"`
	ReadOnly     bool    `json:"readOnly,omitempty"` // 見ている人が編集できない(restrict が付ける)

	hidden   bool
	physical string
}

func (o *Object) table() string { return `"` + o.physical + `"` }

func (o *Object) field(id string) (Field, bool) {
	i := slices.IndexFunc(o.Fields, func(f Field) bool { return f.ID == id })
	if i < 0 {
		return Field{}, false
	}
	return o.Fields[i], true
}

func (o *Object) titleField() (Field, bool) {
	if f, ok := o.field(o.TitleFieldID); ok {
		return f, true
	}
	i := slices.IndexFunc(o.Fields, func(f Field) bool { return f.Type == TypeText })
	if i < 0 {
		return Field{}, false
	}
	return o.Fields[i], true
}

func (o *Object) titleOf(raw map[string]any) string {
	f, ok := o.titleField()
	if !ok {
		return ""
	}
	s, _ := raw[f.ID].(string)
	return s
}

type Schema struct {
	Version int       `json:"version"`
	Objects []*Object `json:"objects"`
}

func (s *Schema) object(id string) (*Object, error) {
	for _, o := range s.Objects {
		if o.ID == id {
			return o, nil
		}
	}
	return nil, notFound("テーブル")
}

// loadSchema は操作と同じトランザクション内で定義を読む。並行する構造変更と食い違わないようにするため。
func loadSchema(ctx context.Context, tx *sql.Tx) (*Schema, error) {
	s := &Schema{}
	if err := tx.QueryRowContext(ctx, "SELECT schema_version FROM _meta_app").Scan(&s.Version); err != nil {
		return nil, err
	}
	var err error
	s.Objects, err = collect(ctx, tx, func(r *sql.Rows) (*Object, error) {
		o := &Object{Fields: []Field{}, Views: []View{}}
		return o, r.Scan(&o.ID, &o.physical, &o.Label, &o.Description, &o.TitleFieldID)
	}, "SELECT id, physical_name, label, description, coalesce(title_field_id,'') FROM _meta_objects ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	fields, err := collect(ctx, tx, func(r *sql.Rows) (f Field, err error) {
		var opts string
		if err = r.Scan(&f.ID, &f.objectID, &f.physical, &f.Label, &f.Type, &f.Required, &f.Unique, &opts); err == nil {
			err = unmarshal(opts, &f.Options)
		}
		return
	}, "SELECT id, object_id, physical_name, label, type, required, is_unique, options FROM _meta_fields ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	views, err := collect(ctx, tx, func(r *sql.Rows) (v View, err error) {
		var cfg string
		if err = r.Scan(&v.ID, &v.objectID, &v.Name, &cfg); err == nil {
			err = unmarshal(cfg, &v.Config)
		}
		return
	}, "SELECT id, object_id, name, config FROM _meta_views ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	for _, o := range s.Objects {
		for _, f := range fields {
			if f.objectID == o.ID {
				o.Fields = append(o.Fields, f)
			}
		}
		for _, v := range views {
			if v.objectID == o.ID {
				o.Views = append(o.Views, v)
			}
		}
	}
	return s, nil
}

func (s *Service) Schema(ctx context.Context, a Actor, appID string) (out *Schema, err error) {
	if err := a.require(ActionRecordRead, appID); err != nil {
		return nil, err
	}
	db, err := s.app(appID)
	if err != nil {
		return nil, err
	}
	err = db.Read(ctx, func(tx *sql.Tx) error {
		sc, err := loadSchema(ctx, tx)
		if err != nil {
			return err
		}
		sc.restrict(a, appID)
		out = sc.visible()
		return nil
	})
	return
}

// alter は構造変更を1トランザクションで行い、成功すれば schema_version を進める。
func (s *Service) alter(ctx context.Context, a Actor, appID string, fn func(*sql.Tx, *Schema) error) error {
	if err := a.require(ActionAppManage, appID); err != nil {
		return err
	}
	db, err := s.app(appID)
	if err != nil {
		return err
	}
	return db.Write(ctx, func(tx *sql.Tx) error {
		schema, err := loadSchema(ctx, tx)
		if err != nil {
			return err
		}
		if err := fn(tx, schema); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE _meta_app SET schema_version = schema_version + 1")
		return err
	})
}

// unmarshal は数値を float64 にせずに読む。
func unmarshal(s string, v any) error {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	return d.Decode(v)
}

// physicalName は不変IDの乱数部分から物理名を作る。英数字だけになるため識別子として安全。
func physicalName(prefix, id string) string {
	hex := strings.ReplaceAll(id, "-", "")
	return prefix + hex[len(hex)-16:]
}

type ObjectInput struct {
	Label        string `json:"label"`
	Description  string `json:"description"`
	TitleFieldID string `json:"titleFieldId"`
}

func (s *Service) CreateObject(ctx context.Context, a Actor, appID string, in ObjectInput) (string, error) {
	id := newID()
	return id, s.alter(ctx, a, appID, func(tx *sql.Tx, _ *Schema) error {
		label := strings.TrimSpace(in.Label)
		if label == "" {
			return invalid("テーブル名を入力してください")
		}
		o := &Object{ID: id, physical: physicalName("t_", id)}
		if err := createTable(ctx, tx, o); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO _meta_objects (id,physical_name,label,description,position,created_at)
			VALUES (?,?,?,?,(SELECT coalesce(max(position),0)+1 FROM _meta_objects),?)`, id, o.physical, label, in.Description, store.Now())
		return err
	})
}

func createTable(ctx context.Context, tx *sql.Tx, o *Object) error {
	_, err := tx.ExecContext(ctx, "CREATE TABLE "+o.table()+` (
		_id TEXT PRIMARY KEY, _version INTEGER NOT NULL,
		_created_at TEXT NOT NULL, _created_by TEXT NOT NULL,
		_updated_at TEXT NOT NULL, _updated_by TEXT NOT NULL) STRICT`)
	return err
}

func (s *Service) UpdateObject(ctx context.Context, a Actor, appID, objectID string, in ObjectInput) error {
	return s.alter(ctx, a, appID, func(tx *sql.Tx, sc *Schema) error {
		o, err := sc.object(objectID)
		if err != nil {
			return err
		}
		label := strings.TrimSpace(in.Label)
		if label == "" {
			return invalid("テーブル名を入力してください")
		}
		if in.TitleFieldID != "" {
			if f, ok := o.field(in.TitleFieldID); !ok || f.Type != TypeText {
				return invalid("見出しには文字列(1行)のフィールドを指定してください")
			}
		}
		_, err = tx.ExecContext(ctx, "UPDATE _meta_objects SET label = ?, description = ?, title_field_id = nullif(?,'') WHERE id = ?",
			label, in.Description, in.TitleFieldID, objectID)
		return err
	})
}

func (s *Service) DeleteObject(ctx context.Context, a Actor, appID, objectID string) error {
	return s.alter(ctx, a, appID, func(tx *sql.Tx, sc *Schema) error {
		o, err := sc.object(objectID)
		if err != nil {
			return err
		}
		for _, other := range sc.Objects {
			for _, f := range other.Fields {
				if other.ID != o.ID && f.Options.TargetObjectID == o.ID {
					return fail(CodeConflict, "「%s」の「%s」から参照されているため削除できません", other.Label, f.Label)
				}
			}
		}
		if open, err := openBranches(ctx, tx, o.ID); err != nil {
			return err
		} else if len(open) > 0 {
			return fail(CodeConflict, "データブランチ「%s」が未完了のため、テーブルを削除できません", open[0].Name)
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE "+o.table()); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM _meta_objects WHERE id = ?", o.ID)
		return err
	})
}

// normalizeField は項目の設定を検証してそろえる。o は項目を置くテーブル。
func (sc *Schema) normalizeField(o *Object, f *Field) error {
	f.Label = strings.TrimSpace(f.Label)
	if f.Label == "" {
		return invalid("フィールド名を入力してください")
	}
	if f.Type.sqlType() == "" {
		return invalid("不明なフィールド型です: %s", f.Type)
	}
	if f.Unique && !f.Type.canBeUnique() {
		return invalid("この型のフィールドは重複禁止にできません")
	}
	if f.Type == TypeFormula {
		f.Required = false
	}
	in := f.Options
	f.Options = FieldOptions{} // 型に関係のない設定は保存しない
	switch f.Type {
	case TypeDecimal:
		if in.Scale < 1 || in.Scale > 8 {
			return invalid("小数桁数は1〜8で指定してください")
		}
		f.Options.Scale = in.Scale
	case TypeSelect, TypeMultiSelect:
		if len(in.Choices) == 0 {
			return invalid("選択肢を1つ以上指定してください")
		}
		ids, labels := map[string]bool{}, map[string]bool{}
		for _, c := range in.Choices {
			if c.Label = strings.TrimSpace(c.Label); c.Label == "" {
				return invalid("選択肢の名前を入力してください")
			}
			if c.ID == "" {
				c.ID = newID()
			}
			if ids[c.ID] || labels[c.Label] {
				return invalid("選択肢「%s」が重複しています", c.Label)
			}
			ids[c.ID], labels[c.Label] = true, true
			f.Options.Choices = append(f.Options.Choices, c)
		}
	case TypeUser:
		f.Options.Notify = in.Notify
	case TypeRelation:
		if _, err := sc.object(in.TargetObjectID); err != nil {
			return invalid("参照先のテーブルを指定してください")
		}
		f.Options.TargetObjectID = in.TargetObjectID
	case TypeFormula:
		if in.Scale < 0 || in.Scale > 8 {
			return invalid("小数桁数は0〜8で指定してください")
		}
		f.Options.Scale = in.Scale
		var err error
		if f.Options.Formula, err = normalizeFormula(o.with(*f), in.Formula); err != nil {
			return invalid("式: %s", err)
		}
		p, err := o.with(*f).compile(*f)
		if err != nil {
			return invalid("式: %s", err)
		}
		f.Options.Result = p.resultType(in.Scale)
	}
	return f.normalizeSettings(o.with(*f), in)
}

const maxFields = 500

func uniqueIndex(f Field) string { return `"u_` + f.physical + `"` }

func (s *Service) CreateField(ctx context.Context, a Actor, appID, objectID string, f Field) (string, error) {
	f.ID = newID()
	f.physical = physicalName("f_", f.ID)
	return f.ID, s.alter(ctx, a, appID, func(tx *sql.Tx, sc *Schema) error {
		o, err := sc.object(objectID)
		if err != nil {
			return err
		}
		if err := sc.normalizeField(o, &f); err != nil {
			return err
		}
		if len(o.Fields) >= maxFields {
			return invalid("1つのテーブルに作成できるフィールドは%d個までです", maxFields)
		}
		if err := addColumn(ctx, tx, sc, o, f); err != nil {
			return err
		}
		opts, _ := json.Marshal(f.Options)
		_, err = tx.ExecContext(ctx, `INSERT INTO _meta_fields (id,object_id,physical_name,label,type,required,is_unique,options,position,created_at)
			VALUES (?,?,?,?,?,?,?,?,(SELECT coalesce(max(position),0)+1 FROM _meta_fields WHERE object_id = ?),?)`,
			f.ID, o.ID, f.physical, f.Label, f.Type, f.Required, f.Unique, string(opts), o.ID, store.Now())
		if err != nil || !f.fills(nil) {
			return err
		}
		return s.fillAutos(ctx, tx, o.with(f), func(x Field) bool { return x.ID == f.ID })
	})
}

func addColumn(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, f Field) error {
	if f.Type == TypeFormula {
		return nil
	}
	ddl := "ALTER TABLE " + o.table() + " ADD COLUMN " + f.col() + " " + f.Type.sqlType()
	if f.Type == TypeRelation {
		target, err := sc.object(f.Options.TargetObjectID)
		if err != nil {
			return err
		}
		ddl += " REFERENCES " + target.table() + "(_id)"
	}
	if _, err := tx.ExecContext(ctx, ddl); err != nil {
		return err
	}
	return setUnique(ctx, tx, o, f, false)
}

func dropColumn(ctx context.Context, tx *sql.Tx, o *Object, f Field) error {
	if f.Type == TypeFormula {
		return nil
	}
	was := f.Unique
	f.Unique = false
	if err := setUnique(ctx, tx, o, f, was); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "ALTER TABLE "+o.table()+" DROP COLUMN "+f.col()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM _meta_field_versions WHERE field_id = ?", f.ID)
	return err
}

func setUnique(ctx context.Context, tx *sql.Tx, o *Object, f Field, was bool) error {
	var q string
	switch {
	case f.Unique && !was:
		q = "CREATE UNIQUE INDEX " + uniqueIndex(f) + " ON " + o.table() + "(" + f.col() + ")"
	case !f.Unique && was:
		q = "DROP INDEX " + uniqueIndex(f)
	default:
		return nil
	}
	_, err := tx.ExecContext(ctx, q)
	if store.IsUnique(err) {
		return fail(CodeConflict, "「%s」には重複した値があるため、重複禁止にできません", f.Label)
	}
	return err
}

// UpdateField はフィールドの設定を変更し、既存のデータについての注意を返す。値の変換を伴う型の変更は、開発ブランチでだけ行える。
func (s *Service) UpdateField(ctx context.Context, a Actor, appID, objectID, fieldID string, in Field) (warnings []string, err error) {
	err = s.alter(ctx, a, appID, func(tx *sql.Tx, sc *Schema) error {
		o, err := sc.object(objectID)
		if err != nil {
			return err
		}
		old, ok := o.field(fieldID)
		if !ok {
			return notFound("フィールド")
		}
		in.ID, in.physical = old.ID, old.physical
		if err := sc.normalizeField(o, &in); err != nil {
			return err
		}
		if !sameType(in, old) && !strings.Contains(appID, "@") {
			return invalid("型・小数桁数・参照先は、開発ブランチで変更してください")
		}
		notes, err := checkField(ctx, tx, sc, o, &old, &in)
		if err != nil {
			return err
		}
		if len(notes.Blockers) > 0 {
			return fail(CodeConflict, "%s", notes.Blockers[0])
		}
		if err := alterColumn(ctx, tx, sc, o, old, in); err != nil {
			return err
		}
		opts, _ := json.Marshal(in.Options)
		if _, err = tx.ExecContext(ctx, "UPDATE _meta_fields SET label = ?, type = ?, required = ?, is_unique = ?, options = ? WHERE id = ?",
			in.Label, in.Type, in.Required, in.Unique, string(opts), in.ID); err != nil {
			return err
		}
		warnings = append(notes.Warnings, o.renamedChoices(old, in)...)
		o = o.with(in)
		changed, err := o.refreshFormulas(ctx, tx)
		if err == nil && in.fills(&old) {
			err = s.fillAutos(ctx, tx, o, func(x Field) bool { return x.ID == in.ID })
		}
		if err != nil || in.value().Type == old.value().Type && !changed {
			return err
		}
		return cleanObject(ctx, tx, o)
	})
	return
}

func (s *Service) DeleteField(ctx context.Context, a Actor, appID, objectID, fieldID string) error {
	return s.alter(ctx, a, appID, func(tx *sql.Tx, sc *Schema) error {
		o, err := sc.object(objectID)
		if err != nil {
			return err
		}
		f, ok := o.field(fieldID)
		if !ok {
			return notFound("フィールド")
		}
		if name, err := branchUsing(ctx, tx, o, f, nil); err != nil {
			return err
		} else if name != "" {
			return fail(CodeConflict, "データブランチ「%s」で変更中のため、項目「%s」を削除できません", name, f.Label)
		}
		if name := o.formulaUsing(f.ID); name != "" {
			return fail(CodeConflict, "「%s」の式か入力規則で使われているため、項目「%s」を削除できません", name, f.Label)
		}
		if err := dropColumn(ctx, tx, o, f); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM _meta_fields WHERE id = ?", f.ID); err != nil {
			return err
		}
		o.Fields = slices.DeleteFunc(o.Fields, func(x Field) bool { return x.ID == f.ID })
		return cleanObject(ctx, tx, o)
	})
}

// clean は、なくなった項目や、型が変わって使えなくなった条件を取り除いたビュー設定を返す。
func (c ViewConfig) clean(o *Object) ViewConfig {
	out := ViewConfig{Columns: []string{}, Filters: []Filter{}, Sort: []Sort{}}
	for _, id := range c.Columns {
		if _, ok := o.field(id); ok {
			out.Columns = append(out.Columns, id)
		}
	}
	for _, x := range c.Filters {
		if _, _, err := buildWhere(o, Actor{ID: "me"}, []Filter{x}, ""); err == nil {
			out.Filters = append(out.Filters, x)
		}
	}
	for _, x := range c.Sort {
		if _, _, err := buildOrder(o, []Sort{x}); err == nil {
			out.Sort = append(out.Sort, x)
		}
	}
	return out
}

// cleanObject は、項目の削除や型の変更で成り立たなくなった見出しとビューの設定を直す。
func cleanObject(ctx context.Context, tx *sql.Tx, o *Object) error {
	if f, ok := o.field(o.TitleFieldID); !ok || f.Type != TypeText {
		if _, err := tx.ExecContext(ctx, "UPDATE _meta_objects SET title_field_id = NULL WHERE id = ?", o.ID); err != nil {
			return err
		}
	}
	for _, v := range o.Views {
		if _, err := tx.ExecContext(ctx, "UPDATE _meta_views SET config = ? WHERE id = ?", jsonOf(v.Config.clean(o)), v.ID); err != nil {
			return err
		}
	}
	return nil
}

// ReorderFields は ids の順に並べ替える。全フィールドを過不足なく渡すこと。
func (s *Service) ReorderFields(ctx context.Context, a Actor, appID, objectID string, ids []string) error {
	return s.alter(ctx, a, appID, func(tx *sql.Tx, sc *Schema) error {
		o, err := sc.object(objectID)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for i, id := range ids {
			if _, ok := o.field(id); !ok || seen[id] {
				return invalid("並び順の指定が正しくありません")
			}
			seen[id] = true
			if _, err := tx.ExecContext(ctx, "UPDATE _meta_fields SET position = ? WHERE id = ?", i+1, id); err != nil {
				return err
			}
		}
		if len(ids) != len(o.Fields) {
			return fail(CodeConflict, "フィールドが変更されています。再読み込みしてください")
		}
		return nil
	})
}

// SaveView はビューを作成(viewID が空)または更新する。
func (s *Service) SaveView(ctx context.Context, a Actor, appID, objectID, viewID, name string, cfg ViewConfig) (string, error) {
	creating := viewID == ""
	if creating {
		viewID = newID()
	}
	return viewID, s.alter(ctx, a, appID, func(tx *sql.Tx, sc *Schema) error {
		o, err := sc.object(objectID)
		if err != nil {
			return err
		}
		if name = strings.TrimSpace(name); name == "" {
			return invalid("ビュー名を入力してください")
		}
		for _, id := range cfg.Columns {
			if _, ok := o.field(id); !ok {
				return notFound("ビューのフィールド")
			}
		}
		// 保存時に一度組み立て、実行できない条件を保存させない
		if _, _, err := buildWhere(o, a, cfg.Filters, ""); err != nil {
			return err
		}
		if _, _, err := buildOrder(o, cfg.Sort); err != nil {
			return err
		}
		b, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		if creating {
			_, err = tx.ExecContext(ctx, `INSERT INTO _meta_views (id,object_id,name,config,position,created_at)
				VALUES (?,?,?,?,(SELECT coalesce(max(position),0)+1 FROM _meta_views WHERE object_id = ?),?)`, viewID, o.ID, name, string(b), o.ID, store.Now())
			return err
		}
		res, err := tx.ExecContext(ctx, "UPDATE _meta_views SET name = ?, config = ? WHERE id = ? AND object_id = ?", name, string(b), viewID, o.ID)
		return affected(res, err, "ビュー")
	})
}

func (s *Service) DeleteView(ctx context.Context, a Actor, appID, objectID, viewID string) error {
	return s.alter(ctx, a, appID, func(tx *sql.Tx, _ *Schema) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM _meta_views WHERE id = ? AND object_id = ?", viewID, objectID)
		return affected(res, err, "ビュー")
	})
}

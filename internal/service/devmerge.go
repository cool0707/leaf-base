package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/cool0707/leaf-base/internal/store"
)

// 構造の3-wayマージ。基準(ブランチ作成時)・本番・ブランチの定義を不変IDで突き合わせ、
// 反映後の定義を組み立ててから、本番をその定義に合わせる。

const (
	takeMain   = "main"
	takeBranch = "branch"
)

// SchemaChange はブランチでの変更1件。競合の選択は Key で、項目ごとの競合は「Key/項目」で指定する。
type SchemaChange struct {
	Key      string       `json:"key"`
	Kind     string       `json:"kind"` // object, field, view
	Object   string       `json:"object"`
	Name     string       `json:"name"`
	Action   string       `json:"action"` // CREATE, UPDATE, DELETE
	Detail   string       `json:"detail,omitempty"`
	Props    []PropChange `json:"props"`
	Conflict string       `json:"conflict,omitempty"` // deleted: 本番で削除された, changed: 削除対象が本番で変更された
	Take     string       `json:"take,omitempty"`
	notes
}

type PropChange struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Base     string `json:"base"`
	Main     string `json:"main"`
	Branch   string `json:"branch"`
	Conflict bool   `json:"conflict,omitempty"`
	Take     string `json:"take,omitempty"`
}

type SchemaDiff struct {
	Fingerprint string          `json:"fingerprint"` // 本番とブランチの定義の指紋。確認した内容と同じものを反映するために使う
	Changes     []*SchemaChange `json:"changes"`
	Unresolved  int             `json:"unresolved"` // 選択していない競合の数
	Blocked     int             `json:"blocked"`    // 適用できない理由の数
	notes                       // 特定の変更に結び付かないもの
}

type merger struct {
	base, main, branch *Schema
	takes              map[string]string
	diff               *SchemaDiff
}

func (m *merger) add(c *SchemaChange) *SchemaChange {
	if c.Props == nil {
		c.Props = []PropChange{}
	}
	m.diff.Changes = append(m.diff.Changes, c)
	return c
}

// take は利用者の選択を返す。まだ選んでいなければ空で、未解決として数える。
func (m *merger) take(key string, allowed ...string) string {
	if t := m.takes[key]; slices.Contains(allowed, t) {
		return t
	}
	m.diff.Unresolved++
	return ""
}

// pick は1つの属性を3者で比べ、採用する値を返す。ブランチでの変更があれば c に記録する。
func pick[T any](m *merger, c *SchemaChange, id, name string, base, main, branch T, show func(T) string) T {
	b, mn, r := jsonOf(base), jsonOf(main), jsonOf(branch)
	if r == b || r == mn {
		return main
	}
	p := PropChange{Key: c.Key + "/" + id, Name: name, Base: show(base), Main: show(main), Branch: show(branch)}
	out := branch
	if mn != b {
		p.Conflict = true
		if p.Take = m.take(p.Key, takeMain, takeBranch); p.Take != takeBranch {
			out = main
		}
	}
	c.Props = append(c.Props, p)
	return out
}

func plain(s string) string { return s }
func yesNo(b bool) string {
	if b {
		return "はい"
	}
	return "いいえ"
}

func find[T any](list []T, id string, idOf func(T) string) *T {
	if i := slices.IndexFunc(list, func(v T) bool { return idOf(v) == id }); i >= 0 {
		return &list[i]
	}
	return nil
}

func objectID(o *Object) string { return o.ID }
func fieldID(f Field) string    { return f.ID }
func viewID(v View) string      { return v.ID }
func choiceID(c Choice) string  { return c.ID }

func idsOf[T any](list []T, idOf func(T) string) []string {
	out := []string{}
	for _, v := range list {
		out = append(out, idOf(v))
	}
	return out
}

// union は main の順に並べ、branch だけにあるものを後ろに足したID。
func union(main, branch []string) []string {
	out := slices.Clone(main)
	for _, id := range branch {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// merge3 は、テーブル・フィールド・ビューに共通の追加・削除・変更の判定を行う。
// 両方に残っている場合は update を呼ぶ。返り値が nil なら、反映後には存在しない。
func merge3[T any](m *merger, base, main, branch *T, change SchemaChange, detail func(T) string, update func(*SchemaChange, T, T, T) T) *T {
	same := func(x, y *T) bool { return jsonOf(x) == jsonOf(y) }
	switch {
	case base == nil && branch == nil: // 本番で追加された
		return main
	case base == nil && main == nil:
		change.Action, change.Detail = actionCreate, detail(*branch)
		m.add(&change)
		return branch
	case main == nil && (branch == nil || same(base, branch)): // 本番で削除された
		return nil
	case main == nil:
		change.Action, change.Conflict = actionUpdate, conflictDeleted
		change.Take = m.take(change.Key, takeMain)
		m.add(&change)
		return nil
	case branch == nil:
		change.Action, change.Detail = actionDelete, detail(*main)
		if !same(base, main) {
			change.Conflict = conflictChanged
			change.Take = m.take(change.Key, takeMain, takeBranch)
		}
		m.add(&change)
		if change.Conflict != "" && change.Take != takeBranch {
			return main
		}
		return nil
	}
	if base == nil {
		base = main
	}
	change.Action = actionUpdate
	c := &change
	at := len(m.diff.Changes)
	out := update(c, *base, *main, *branch)
	if len(c.Props) > 0 { // 中の項目の変更より前に置く
		m.diff.Changes = slices.Insert(m.diff.Changes, at, c)
	}
	return &out
}

func mergeSchemas(base, main, branch *Schema, takes map[string]string) (*Schema, *SchemaDiff) {
	m := &merger{base, main, branch, takes, &SchemaDiff{Changes: []*SchemaChange{}}}
	final := &Schema{Version: main.Version}
	for _, id := range union(idsOf(main.Objects, objectID), idsOf(branch.Objects, objectID)) {
		b, mn, r := deref(find(base.Objects, id, objectID)), deref(find(main.Objects, id, objectID)), deref(find(branch.Objects, id, objectID))
		label := labelOf(r, mn, b)
		o := merge3(m, b, mn, r, SchemaChange{Key: "object:" + id, Kind: "object", Object: label, Name: label},
			func(o Object) string {
				return "項目: " + strings.Join(mapped(o.Fields, func(f Field) string { return f.Label }), "、")
			}, m.object)
		if o != nil {
			final.Objects = append(final.Objects, o)
		}
	}
	return final, m.diff
}

func deref[T any](p **T) *T {
	if p == nil {
		return nil
	}
	return *p
}

func mapped[T any](list []T, fn func(T) string) []string {
	out := []string{}
	for _, v := range list {
		out = append(out, fn(v))
	}
	return out
}

func labelOf(os ...*Object) string {
	for _, o := range os {
		if o != nil {
			return o.Label
		}
	}
	return ""
}

func (m *merger) object(c *SchemaChange, base, main, branch Object) Object {
	out := main
	out.Label = pick(m, c, "label", "テーブル名", base.Label, main.Label, branch.Label, plain)
	out.Description = pick(m, c, "description", "説明", base.Description, main.Description, branch.Description, plain)

	out.Fields = []Field{}
	mainIDs, branchIDs := idsOf(main.Fields, fieldID), idsOf(branch.Fields, fieldID)
	for _, id := range union(mainIDs, branchIDs) {
		b, mn, r := find(base.Fields, id, fieldID), find(main.Fields, id, fieldID), find(branch.Fields, id, fieldID)
		name := ""
		for _, f := range []*Field{b, mn, r} {
			if f != nil {
				name = f.Label
			}
		}
		f := merge3(m, b, mn, r, SchemaChange{Key: "field:" + id, Kind: "field", Object: branch.Label, Name: name},
			func(f Field) string {
				d := m.typeName(f)
				if f.Type == TypeFormula {
					d += " = " + showFormula(f.Options.Formula, m.label)
				}
				if f.Options.Auto != nil {
					d += "・" + describeAuto(f.Options.Auto, m.label)
				}
				if f.Required {
					d += "・必須"
				}
				if f.Unique {
					d += "・重複禁止"
				}
				return d
			}, m.field)
		if f != nil {
			out.Fields = append(out.Fields, *f)
		}
	}
	titleName := func(id string) string {
		for _, o := range []Object{branch, main, base} {
			if f, ok := o.field(id); ok {
				return f.Label
			}
		}
		return "自動"
	}
	out.TitleFieldID = pick(m, c, "title", "見出しの項目", base.TitleFieldID, main.TitleFieldID, branch.TitleFieldID, titleName)
	if f, ok := out.field(out.TitleFieldID); !ok || f.Type != TypeText {
		out.TitleFieldID = ""
	}

	for i := range out.Fields { // 結果の型は、合わせた後の項目から決め直す。成り立たない式は check で見つける
		if f := &out.Fields[i]; f.Type == TypeFormula {
			if p, err := out.compile(*f); err == nil {
				f.Options.Result = p.resultType(f.Options.Scale)
			}
		}
	}

	// 並び順は、3者に共通する項目の相対順で比べる
	common := func(o Object) (ids []string) {
		for _, f := range o.Fields {
			if _, ok := base.field(f.ID); ok && slices.Contains(mainIDs, f.ID) && slices.Contains(branchIDs, f.ID) {
				ids = append(ids, f.ID)
			}
		}
		return
	}
	names := func(ids []string) string { return strings.Join(mapped(ids, titleName), "、") }
	bo, mo, ro := common(base), common(main), common(branch)
	chosen := pick(m, c, "order", "項目の並び順", bo, mo, ro, names)
	lead, rest := branchIDs, mainIDs
	if jsonOf(chosen) != jsonOf(ro) {
		lead, rest = mainIDs, branchIDs
	}
	order := union(lead, rest)
	slices.SortStableFunc(out.Fields, func(x, y Field) int { return slices.Index(order, x.ID) - slices.Index(order, y.ID) })

	// 削除した項目や型の変更で使えなくなった条件は、比較の前に3者から取り除く
	clean := func(v *View) *View {
		if v == nil {
			return nil
		}
		c := *v
		c.Config = v.Config.clean(&out)
		return &c
	}
	out.Views = []View{}
	for _, id := range union(idsOf(main.Views, viewID), idsOf(branch.Views, viewID)) {
		b, mn, r := clean(find(base.Views, id, viewID)), clean(find(main.Views, id, viewID)), clean(find(branch.Views, id, viewID))
		name := ""
		for _, v := range []*View{b, mn, r} {
			if v != nil {
				name = v.Name
			}
		}
		show := func(c ViewConfig) string { return describeView(&out, c) }
		v := merge3(m, b, mn, r, SchemaChange{Key: "view:" + id, Kind: "view", Object: branch.Label, Name: name},
			func(v View) string { return show(v.Config) },
			func(c *SchemaChange, b, mn, r View) View {
				v := mn
				v.Name = pick(m, c, "name", "ビュー名", b.Name, mn.Name, r.Name, plain)
				v.Config = pick(m, c, "config", "表示内容", b.Config, mn.Config, r.Config, show)
				return v
			})
		if v != nil {
			out.Views = append(out.Views, *v)
		}
	}
	return out
}

type fieldType struct {
	Type   FieldType
	Scale  int
	Target string
}

func (m *merger) typeName(f Field) string {
	for _, sc := range []*Schema{m.branch, m.main} {
		if _, err := sc.object(f.Options.TargetObjectID); err == nil {
			return typeName(sc, f)
		}
	}
	return typeName(m.main, f)
}

func (m *merger) field(c *SchemaChange, base, main, branch Field) Field {
	out := main
	kind := func(f Field) fieldType { return fieldType{f.Type, f.Options.Scale, f.Options.TargetObjectID} }
	out.Label = pick(m, c, "label", "項目名", base.Label, main.Label, branch.Label, plain)
	t := pick(m, c, "type", "型", kind(base), kind(main), kind(branch), func(t fieldType) string {
		return m.typeName(Field{Type: t.Type, Options: FieldOptions{Scale: t.Scale, TargetObjectID: t.Target}})
	})
	out.Type, out.Options.Scale, out.Options.TargetObjectID = t.Type, t.Scale, t.Target
	out.Required = pick(m, c, "required", "必須", base.Required, main.Required, branch.Required, yesNo)
	out.Unique = pick(m, c, "unique", "重複禁止", base.Unique, main.Unique, branch.Unique, yesNo)
	if out.Type == TypeUser {
		out.Options.Notify = pick(m, c, "notify", "設定された人への通知", base.Options.Notify, main.Options.Notify, branch.Options.Notify, yesNo)
	}
	if out.Type == TypeSelect || out.Type == TypeMultiSelect {
		b, mn, r := base.Options.Choices, main.Options.Choices, branch.Options.Choices
		show := func(cs []Choice) string {
			return strings.Join(mapped(cs, func(c Choice) string {
				if c.Color != "" {
					return c.Label + "(" + choiceColors[c.Color] + ")"
				}
				return c.Label
			}), "、")
		}
		if merged, ok := mergeChoices(b, mn, r); ok { // 両者の追加や改名が両立するなら、合わせたものを採用する
			b, r = mn, merged
		}
		out.Options.Choices = pick(m, c, "choices", "選択肢", b, mn, r, show)
	} else {
		out.Options.Choices = nil
	}
	out.Options.Formula = pick(m, c, "formula", "式", base.Options.Formula, main.Options.Formula, branch.Options.Formula, func(s string) string {
		return showFormula(s, m.label)
	})
	out.Options.Format = pick(m, c, "format", "表示形式", base.Options.Format, main.Options.Format, branch.Options.Format, plain)
	out.Options.Auto = pick(m, c, "auto", "値の入れ方", base.Options.Auto, main.Options.Auto, branch.Options.Auto, func(a *Auto) string {
		return describeAuto(a, m.label)
	})
	// 選択肢の名前などは、その値を設定した側の定義で見せる
	owner := func(same func(Field) bool) Field {
		for _, f := range []Field{branch, main, base} {
			if same(f) {
				return f
			}
		}
		return out
	}
	out.Options.Default = pick(m, c, "default", "初期値", base.Options.Default, main.Options.Default, branch.Options.Default, func(v any) string {
		return describeDefault(owner(func(f Field) bool { return jsonOf(f.Options.Default) == jsonOf(v) }))
	})
	out.Options.Rule = pick(m, c, "rule", "入力規則", base.Options.Rule, main.Options.Rule, branch.Options.Rule, func(r *Rule) string {
		return describeRule(owner(func(f Field) bool { return jsonOf(f.Options.Rule) == jsonOf(r) }), m.label)
	})
	return out
}

// label は、どれかの定義にある項目の名前を返す。
func (m *merger) label(id string) string {
	for _, sc := range []*Schema{m.branch, m.main, m.base} {
		for _, o := range sc.Objects {
			if f, ok := o.field(id); ok {
				return f.Label
			}
		}
	}
	return "(なくなった項目)"
}

// mergeChoices は選択肢を1つずつ突き合わせる。同じ選択肢への両立しない変更があれば false を返す。
func mergeChoices(base, main, branch []Choice) ([]Choice, bool) {
	picked, seen := map[string]Choice{}, map[string]bool{}
	for _, id := range union(idsOf(branch, choiceID), idsOf(main, choiceID)) {
		b, mn, r := find(base, id, choiceID), find(main, id, choiceID), find(branch, id, choiceID)
		var v *Choice
		switch {
		case jsonOf(r) == jsonOf(b) || jsonOf(r) == jsonOf(mn):
			v = mn
		case jsonOf(mn) == jsonOf(b):
			v = r
		default:
			return nil, false
		}
		if v == nil {
			continue
		}
		if seen[v.Label] {
			return nil, false
		}
		picked[id], seen[v.Label] = *v, true
	}
	lead, rest := idsOf(branch, choiceID), idsOf(main, choiceID)
	if slices.Equal(lead, idsOf(base, choiceID)) {
		lead, rest = rest, lead
	}
	out := []Choice{}
	for _, id := range union(lead, rest) {
		if c, ok := picked[id]; ok {
			out = append(out, c)
		}
	}
	return out, true
}

var opNames = map[string]string{"eq": "=", "ne": "≠", "gt": ">", "gte": "≧", "lt": "<", "lte": "≦",
	"contains": "を含む", "starts": "で始まる", "in": "のいずれか", "empty": "が空", "not_empty": "が空でない"}

func describeView(o *Object, c ViewConfig) string {
	label := func(id string) string {
		switch id {
		case "createdAt":
			return "作成日時"
		case "updatedAt":
			return "更新日時"
		}
		f, _ := o.field(id)
		return f.Label
	}
	columns := "すべて"
	if len(c.Columns) > 0 {
		columns = strings.Join(mapped(c.Columns, label), "、")
	}
	parts := []string{"項目: " + columns}
	if len(c.Filters) > 0 {
		parts = append(parts, "条件: "+strings.Join(mapped(c.Filters, func(x Filter) string {
			f, _ := o.field(x.Field)
			value := fmt.Sprint(x.Value)
			switch {
			case x.Value == nil:
				value = ""
			case x.Op == "in":
				items, _ := x.Value.([]any)
				value = strings.Join(mappedText(items, f), "・")
			case x.Value == "@me":
				value = "自分"
			case f.Type == TypeUser:
				value = "指定したユーザー"
			case f.Type == TypeRelation:
				value = "指定したレコード"
			case f.Type == TypeMultiSelect:
				value = f.text(jsonOf([]any{x.Value}))
			default:
				if enc, err := f.encode(x.Value); err == nil {
					value = f.text(enc)
				}
			}
			if x.Op == "contains" || x.Op == "starts" || x.Op == "in" {
				return f.Label + "が「" + value + "」" + opNames[x.Op]
			}
			return strings.TrimSpace(f.Label + " " + opNames[x.Op] + " " + value)
		}), "、"))
	}
	if len(c.Sort) > 0 {
		parts = append(parts, "並べ替え: "+strings.Join(mapped(c.Sort, func(s Sort) string {
			if s.Desc {
				return label(s.Field) + "(降順)"
			}
			return label(s.Field)
		}), "、"))
	}
	return strings.Join(append(parts, c.describeLook(o)...), " / ")
}

// mappedText は「のいずれか」の値の一覧を、人が読む文字列にする。
func mappedText(items []any, f Field) []string {
	out := []string{}
	named := 0
	for _, v := range items {
		switch enc, err := f.encode(v); {
		case v == nil:
			out = append(out, "空")
		case v == "@me":
			out = append(out, "自分")
		case f.Type == TypeUser || f.Type == TypeRelation:
			named++
		case f.Type == TypeMultiSelect:
			out = append(out, f.text(jsonOf([]any{v})))
		case err == nil:
			out = append(out, f.text(enc))
		}
	}
	if named > 0 {
		out = append(out, fmt.Sprintf("指定した%d件", named))
	}
	return out
}

// check は反映後の定義の矛盾と、本番のデータへの影響を調べる。
func (d *SchemaDiff) check(ctx context.Context, tx *sql.Tx, main, final *Schema) error {
	noteOf := func(key string) *notes {
		for _, c := range d.Changes {
			if c.Key == key {
				return &c.notes
			}
		}
		return &d.notes
	}
	for _, o := range main.Objects {
		if _, err := final.object(o.ID); err == nil {
			continue
		}
		n := noteOf("object:" + o.ID)
		var rows int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+o.table()).Scan(&rows); err != nil {
			return err
		}
		if rows > 0 {
			n.warn("%d件のレコードが失われます", rows)
		}
		open, err := openBranches(ctx, tx, o.ID)
		if err != nil {
			return err
		}
		for _, b := range open {
			n.block("データブランチ「%s」が未完了です。先に反映か破棄をしてください", b.Name)
		}
	}
	for _, o := range final.Objects {
		if len(o.Fields) > maxFields {
			noteOf("object:"+o.ID).block("「%s」の項目が%d個を超えます", o.Label, maxFields)
		}
		was, _ := main.object(o.ID)
		valid := true
		for i := range o.Fields {
			f := &o.Fields[i]
			if f.Type == TypeRelation {
				if _, err := final.object(f.Options.TargetObjectID); err != nil {
					n := noteOf("object:" + f.Options.TargetObjectID)
					n.block("「%s」の「%s」が参照しているテーブルがなくなります", o.Label, f.Label)
					continue
				}
			}
			n := noteOf("field:" + f.ID)
			if err := final.normalizeField(o, f); err != nil {
				n.block("「%s」: %s", f.Label, err)
				valid = false
				continue
			}
			if was == nil {
				continue // 新しいテーブルなので、影響するデータがない
			}
			var old *Field
			if x, ok := was.field(f.ID); ok {
				if old = &x; jsonOf(x) == jsonOf(*f) {
					continue
				}
			}
			found, err := checkField(ctx, tx, main, was, old, f)
			if err != nil {
				return err
			}
			n.Warnings, n.Blockers = append(n.Warnings, found.Warnings...), append(n.Blockers, found.Blockers...)
		}
		if _, err := o.autos(); err != nil && valid { // 1つずつは正しくても、互いの結果を必要とすることがある
			d.block("「%s」: %s", o.Label, err)
		}
		if was == nil {
			continue
		}
		for _, f := range was.Fields {
			if _, ok := o.field(f.ID); ok {
				continue
			}
			found, err := checkField(ctx, tx, main, was, &f, nil)
			if err != nil {
				return err
			}
			n := noteOf("field:" + f.ID)
			n.Warnings, n.Blockers = append(n.Warnings, found.Warnings...), append(n.Blockers, found.Blockers...)
		}
	}
	d.Blocked = len(d.Blockers)
	for _, c := range d.Changes {
		d.Blocked += len(c.Blockers)
	}
	return nil
}

// applySchema は from の定義のDBを to に合わせる。check で問題がないことを確かめてから呼ぶ。
func applySchema(ctx context.Context, tx *sql.Tx, from, to *Schema) error {
	// 参照の列を先に落とす。残っていると、参照先のテーブルを削除できないため
	for _, o := range from.Objects {
		now, _ := to.object(o.ID)
		for _, f := range o.Fields {
			if now == nil && f.Type != TypeRelation {
				continue
			}
			if now != nil {
				if _, ok := now.field(f.ID); ok {
					continue
				}
			}
			if err := dropColumn(ctx, tx, o, f); err != nil {
				return err
			}
		}
	}
	for _, o := range from.Objects {
		if _, err := to.object(o.ID); err != nil {
			if _, err := tx.ExecContext(ctx, "DROP TABLE "+o.table()); err != nil {
				return err
			}
		}
	}
	for _, o := range to.Objects {
		if _, err := from.object(o.ID); err != nil {
			if err := createTable(ctx, tx, o); err != nil {
				return err
			}
		}
	}
	for _, o := range to.Objects {
		was, _ := from.object(o.ID)
		for _, f := range o.Fields {
			var err error
			if was == nil {
				err = addColumn(ctx, tx, to, o, f)
			} else if old, ok := was.field(f.ID); ok {
				err = alterColumn(ctx, tx, to, o, old, f)
			} else {
				err = addColumn(ctx, tx, to, o, f)
			}
			if err != nil {
				return err
			}
		}
	}
	return saveSchema(ctx, tx, to)
}

// saveSchema はメタデータを sc と同じ内容にする。並び順は配列の順。
func saveSchema(ctx context.Context, tx *sql.Tx, sc *Schema) error {
	var err error
	exec := func(q string, args ...any) {
		if err == nil {
			_, err = tx.ExecContext(ctx, q, args...)
		}
	}
	now := store.Now()
	var fields, views []string
	for i, o := range sc.Objects {
		exec(`INSERT INTO _meta_objects (id,physical_name,label,description,title_field_id,position,created_at) VALUES (?,?,?,?,nullif(?,''),?,?)
			ON CONFLICT (id) DO UPDATE SET label = excluded.label, description = excluded.description,
			title_field_id = excluded.title_field_id, position = excluded.position`,
			o.ID, o.physical, o.Label, o.Description, o.TitleFieldID, i+1, now)
		for j, f := range o.Fields {
			fields = append(fields, f.ID)
			exec(`INSERT INTO _meta_fields (id,object_id,physical_name,label,type,required,is_unique,options,position,created_at) VALUES (?,?,?,?,?,?,?,?,?,?)
				ON CONFLICT (id) DO UPDATE SET label = excluded.label, type = excluded.type, required = excluded.required,
				is_unique = excluded.is_unique, options = excluded.options, position = excluded.position`,
				f.ID, o.ID, f.physical, f.Label, f.Type, f.Required, f.Unique, jsonOf(f.Options), j+1, now)
		}
		for j, v := range o.Views {
			views = append(views, v.ID)
			exec(`INSERT INTO _meta_views (id,object_id,name,config,position,created_at) VALUES (?,?,?,?,?,?)
				ON CONFLICT (id) DO UPDATE SET name = excluded.name, config = excluded.config, position = excluded.position`,
				v.ID, o.ID, v.Name, jsonOf(v.Config), j+1, now)
		}
	}
	const gone = " WHERE id NOT IN (SELECT value FROM json_each(coalesce(nullif(?,'null'),'[]')))"
	exec("DELETE FROM _meta_views"+gone, jsonOf(views))
	exec("DELETE FROM _meta_fields"+gone, jsonOf(fields))
	exec("DELETE FROM _meta_objects"+gone, jsonOf(idsOf(sc.Objects, objectID)))
	exec("UPDATE _meta_app SET schema_version = schema_version + 1")
	return err
}

func fingerprint(main, branch *Schema) string {
	h := sha256.Sum256([]byte(jsonOf(main.Objects) + "\n" + jsonOf(branch.Objects)))
	return hex.EncodeToString(h[:16])
}

// planMerge は tx の本番に対する反映の計画を作る。
func planMerge(ctx context.Context, tx *sql.Tx, b DevBranch, branch *Schema, takes map[string]string) (main, final *Schema, d *SchemaDiff, err error) {
	if main, err = loadSchema(ctx, tx); err != nil {
		return
	}
	mark := fingerprint(main, branch) // 計画を作る間に定義を整えるので、先に求める
	final, d = mergeSchemas(b.base, main, branch, takes)
	d.Fingerprint = mark
	return main, final, d, d.check(ctx, tx, main, final)
}

func (s *Service) devBranchDB(ctx context.Context, a Actor, appID, id string) (main, dev *store.DB, b DevBranch, err error) {
	if main, err = s.manageApp(a, appID); err != nil {
		return
	}
	if b, err = s.devBranch(ctx, appID, id); err != nil {
		return
	}
	dev, err = s.app(b.key())
	return
}

// DevBranchDiff は本番に反映したときの変更と影響を返す。takes は競合ごとの選択。
func (s *Service) DevBranchDiff(ctx context.Context, a Actor, appID, id string, takes map[string]string) (d *SchemaDiff, err error) {
	main, dev, b, err := s.devBranchDB(ctx, a, appID, id)
	if err != nil {
		return nil, err
	}
	var branch *Schema
	if err := dev.Read(ctx, func(tx *sql.Tx) (err error) { branch, err = loadSchema(ctx, tx); return }); err != nil {
		return nil, err
	}
	err = main.Read(ctx, func(tx *sql.Tx) error {
		_, _, d, err = planMerge(ctx, tx, b, branch, takes)
		return err
	})
	return
}

// MergeDevBranch はブランチの構造を本番に反映する。確認した時点(seen)から定義が変わっていれば適用しない。
func (s *Service) MergeDevBranch(ctx context.Context, a Actor, appID, id, seen string, takes map[string]string) error {
	s.devMu.Lock()
	defer s.devMu.Unlock()
	main, dev, b, err := s.devBranchDB(ctx, a, appID, id)
	if err != nil {
		return err
	}
	var d *SchemaDiff
	merged, point := false, ""
	// ブランチ側も書き込みを止め、読んだ後の変更を取りこぼさないようにする
	err = dev.Write(ctx, func(devTx *sql.Tx) error {
		branch, err := loadSchema(ctx, devTx)
		if err != nil {
			return err
		}
		if err := main.Write(ctx, func(tx *sql.Tx) error {
			var was, final *Schema
			if was, final, d, err = planMerge(ctx, tx, b, branch, takes); err != nil {
				return err
			}
			switch {
			case d.Fingerprint != seen:
				return fail(CodeConflict, "確認した後に構造が変更されています。最新の差分を確認してください")
			case len(d.Changes) == 0:
				return fail(CodeConflict, "反映する変更がありません")
			case d.Unresolved > 0:
				return fail(CodeConflict, "未解決の競合が%d件あります", d.Unresolved)
			case d.Blocked > 0:
				return fail(CodeConflict, "反映できない変更があります。差分を確認してください")
			}
			// 書き込みを止めた状態で取るので、反映の直前までの入力がすべて入る
			if point, err = s.savePoint(ctx, main, appID, pointMerge, b.ID); err != nil {
				return err
			}
			if err := applySchema(ctx, tx, was, final); err != nil {
				return err
			}
			for _, o := range final.Objects {
				if from, err := was.object(o.ID); err != nil {
					continue // 新しいテーブルには、まだレコードがない
				} else if err := s.fillAutos(ctx, tx, o, func(f Field) bool { return f.fills(find(from.Fields, f.ID, fieldID)) }); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		merged = true
		return nil
	})
	if !merged {
		if point != "" {
			os.Remove(point)
		}
		return err
	}
	slog.Info("開発ブランチを本番に反映しました", "app", appID, "branch", b.ID, "changes", len(d.Changes), "by", a.ID)
	s.prunePoints(appID)
	// 本番への反映は済んでいるので、利用者が切断しても台帳は必ず更新する
	return s.closeDevBranch(context.WithoutCancel(ctx), a, b, devMerged, jsonOf(d.Changes))
}

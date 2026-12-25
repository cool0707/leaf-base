package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cool0707/leaf-base/internal/store"
)

// フィールドの型の変更。値はいったん画面に出る文字列にし、新しい型の入力として読み直す。

var typeNames = map[FieldType]string{
	TypeText: "文字列(1行)", TypeLongText: "文字列(複数行)", TypeInteger: "整数", TypeDecimal: "小数・金額", TypeBoolean: "チェック",
	TypeDate: "日付", TypeDateTime: "日時", TypeSelect: "選択(1つ)", TypeMultiSelect: "選択(複数)", TypeUser: "ユーザー", TypeRelation: "他テーブルの参照", TypeFormula: "数式",
}

// sameType は、格納している値を変換せずにそのまま使えるかどうか。
func sameType(a, b Field) bool {
	if a.Type == TypeFormula && b.Type == TypeFormula {
		return true
	}
	return a.Type == b.Type && a.Options.Scale == b.Options.Scale && a.Options.TargetObjectID == b.Options.TargetObjectID
}

func convertible(from, to FieldType) bool {
	isText := func(t FieldType) bool { return t == TypeText || t == TypeLongText }
	isNumber := func(t FieldType) bool { return t == TypeInteger || t == TypeDecimal }
	isChoice := func(t FieldType) bool { return t == TypeSelect || t == TypeMultiSelect }
	if isID := func(t FieldType) bool { return t == TypeUser || t == TypeRelation || t == TypeFormula }; isID(from) || isID(to) {
		return false
	}
	return isText(from) || isText(to) || isNumber(from) && isNumber(to) || isChoice(from) && isChoice(to)
}

// text は DB の値を人が読む文字列にする。
func (f Field) text(raw any) string {
	f = f.value()
	label := func(id string) string {
		for _, c := range f.Options.Choices {
			if c.ID == id {
				return c.Label
			}
		}
		return "(削除された選択肢)"
	}
	if f.Type == TypeBoolean {
		if n, _ := raw.(int64); n != 0 {
			return "はい"
		}
		return "いいえ"
	}
	switch v := raw.(type) {
	case nil:
		return ""
	case int64:
		if f.Type == TypeDecimal {
			return formatDecimal(v, f.Options.Scale)
		}
		return strconv.FormatInt(v, 10)
	case string:
		switch f.Type {
		case TypeSelect:
			return label(v)
		case TypeMultiSelect:
			var labels []string
			for _, id := range choiceIDs(v) {
				labels = append(labels, label(id))
			}
			return strings.Join(labels, "、")
		}
		return v
	}
	return fmt.Sprint(raw)
}

func choiceIDs(raw string) (ids []string) {
	json.Unmarshal([]byte(raw), &ids)
	return
}

// parseText は人が書いた文字列を DB の値にする。
func (f Field) parseText(s string) (any, error) {
	if f.Type == TypeText || f.Type == TypeLongText {
		return f.encode(s)
	}
	s = strings.TrimSpace(s)
	pick := func(label string) (string, error) {
		for _, c := range f.Options.Choices {
			if c.Label == label {
				return c.ID, nil
			}
		}
		return "", errValue("選択肢にない値です")
	}
	if s == "" {
		return f.encode(nil)
	}
	switch f.Type {
	case TypeBoolean:
		switch strings.ToLower(s) {
		case "はい", "true", "1":
			return int64(1), nil
		case "いいえ", "false", "0":
			return int64(0), nil
		}
		return nil, errValue("はい・いいえ以外の値です")
	case TypeInteger:
		if whole, frac, ok := strings.Cut(s, "."); ok && whole != "" && strings.Trim(frac, "0") == "" {
			s = whole // 12.00 -> 12
		}
	case TypeDate:
		if t, err := time.Parse("2006/1/2", strings.ReplaceAll(s, "-", "/")); err == nil {
			s = t.Format(time.DateOnly)
		}
	case TypeSelect:
		id, err := pick(s)
		if err != nil {
			return nil, err
		}
		return id, nil
	case TypeMultiSelect:
		var ids []any
		for _, label := range strings.FieldsFunc(s, func(r rune) bool { return r == '、' || r == ',' }) {
			id, err := pick(strings.TrimSpace(label))
			if err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		return f.encode(ids)
	}
	return f.encode(s)
}

// convert は from の DB の値を to の DB の値にする。
func convert(from, to Field, raw any) (any, error) {
	if raw == nil && from.Type != TypeBoolean {
		return to.encode(nil)
	}
	s, _ := raw.(string)
	switch {
	case from.Type == TypeSelect && to.Type == TypeMultiSelect:
		return to.encode([]any{s})
	case from.Type == TypeMultiSelect && to.Type == TypeSelect:
		ids := choiceIDs(s)
		if len(ids) > 1 {
			return nil, errValue("複数の選択肢が選ばれています")
		}
		return to.encode(ids[0])
	}
	return to.parseText(from.text(raw))
}

type valueCount struct {
	raw any
	n   int
}

// distinctValues は列の値を種類ごとに数える。後から追加したチェック列の NULL は「いいえ」とみなす。
func distinctValues(ctx context.Context, tx *sql.Tx, o *Object, f Field) ([]valueCount, error) {
	return collect(ctx, tx, func(r *sql.Rows) (v valueCount, err error) { err = r.Scan(&v.raw, &v.n); return },
		"SELECT "+storedExpr(f)+" AS v, count(*) FROM "+o.table()+" GROUP BY 1")
}

func storedExpr(f Field) string {
	if f.Type == TypeBoolean {
		return "coalesce(" + f.col() + ",0)"
	}
	return f.col()
}

// alterColumn は old の列を now の定義に合わせる。
func alterColumn(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, old, now Field) error {
	if sameType(old, now) {
		return setUnique(ctx, tx, o, now, old.Unique)
	}
	values, err := distinctValues(ctx, tx, o, old)
	if err != nil {
		return err
	}
	exec := func(q string, args ...any) {
		if err == nil {
			_, err = tx.ExecContext(ctx, q, args...)
		}
	}
	// 以前の型で書かれた変更ログを読めるように、定義を残す
	exec(`INSERT INTO _meta_field_versions (field_id,until_seq,type,options,created_at)
		VALUES (?,(SELECT coalesce(max(seq),0) FROM record_changes),?,?,?)`, old.ID, old.Type, jsonOf(old.Options), store.Now())
	exec("CREATE TEMP TABLE conversion (old ANY PRIMARY KEY, new ANY) STRICT")
	if err != nil {
		return err
	}
	ins, err := tx.PrepareContext(ctx, "INSERT INTO conversion VALUES (?,?)")
	if err != nil {
		return err
	}
	defer ins.Close()
	for _, v := range values {
		enc, err := convert(old, now, v.raw)
		if err != nil {
			return fail(CodeConflict, "「%s」の値「%s」を変換できません: %s", old.Label, old.text(v.raw), err)
		}
		if v.raw == nil || enc == nil {
			continue
		}
		if _, err := ins.ExecContext(ctx, v.raw, enc); err != nil {
			return err
		}
	}
	ins.Close()
	// SQLite は列の型を変えられないので、新しい列に移し替えて改名する
	tmp, was := now, old.Unique
	tmp.physical, tmp.Unique = old.physical+"_new", false
	if err := addColumn(ctx, tx, sc, o, tmp); err != nil {
		return err
	}
	// 単項の + は列の型による値の変換を止める。付けないと conversion の索引が使われず、件数の2乗の時間がかかる
	exec("UPDATE " + o.table() + " SET " + tmp.col() + " = (SELECT new FROM conversion WHERE old = +" + storedExpr(old) + ")")
	exec("DROP TABLE conversion")
	if err != nil {
		return err
	}
	old.Unique = false
	if err := setUnique(ctx, tx, o, old, was); err != nil {
		return err
	}
	exec("ALTER TABLE " + o.table() + " DROP COLUMN " + old.col())
	exec("ALTER TABLE " + o.table() + " RENAME COLUMN " + tmp.col() + " TO " + now.col())
	if err != nil {
		return err
	}
	return setUnique(ctx, tx, o, now, false)
}

// notes は構造の変更が既存のデータに与える影響。
type notes struct {
	Warnings []string `json:"warnings,omitempty"`
	Blockers []string `json:"blockers,omitempty"` // 1つでもあれば適用できない
}

func (n *notes) warn(format string, a ...any) {
	n.Warnings = append(n.Warnings, fmt.Sprintf(format, a...))
}
func (n *notes) block(format string, a ...any) {
	n.Blockers = append(n.Blockers, fmt.Sprintf(format, a...))
}

// checkField は old を now に変える影響を調べる。old が nil なら追加、now が nil なら削除。
func checkField(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, old, now *Field) (n notes, err error) {
	count := func(q string, args ...any) (c int) {
		if err == nil {
			err = tx.QueryRowContext(ctx, q, args...).Scan(&c)
		}
		return
	}
	if (old == nil || old.Type == TypeFormula) && (now == nil || now.Type == TypeFormula) {
		return // 値を持たない
	}
	from := " FROM " + o.table()
	if old == nil {
		if rows := count("SELECT count(*)" + from); now.Required && rows > 0 {
			n.warn("既存の%d件は空のままです。必須なので、次に編集するときに入力が必要になります", rows)
		} else if now.fills(nil) && rows > 0 {
			n.warn("既存の%d件に、自動で値を入れます", rows)
		} else if now.Options.Auto != nil && rows > 0 {
			n.warn("既存の%d件は空のままです", rows)
		}
		return
	}
	usedBy := func(c *Choice) (name string) {
		if err == nil {
			name, err = branchUsing(ctx, tx, o, *old, c)
		}
		return
	}
	if now == nil {
		if name := usedBy(nil); name != "" {
			n.block("データブランチ「%s」で「%s」を変更中です。先に反映か破棄をしてください", name, old.Label)
		}
		if c := count("SELECT count(*)" + from + " WHERE " + old.col() + " IS NOT NULL"); c > 0 {
			n.warn("%d件の値が失われます", c)
		}
		return
	}
	if now.Options.Auto != nil {
		if name := usedBy(nil); old.Options.Auto == nil && sameType(*old, *now) && name != "" {
			n.block("データブランチ「%s」で「%s」を変更中です。先に反映か破棄をしてください", name, old.Label)
		}
		if empty := count("SELECT count(*)" + from + " WHERE " + old.col() + " IS NULL"); now.fills(old) && empty > 0 {
			n.warn("値が空の既存の%d件に、自動で値を入れます", empty)
		}
		if used := count("SELECT count(*)" + from + " WHERE " + old.col() + " IS NOT NULL"); old.Options.Auto == nil && used > 0 && usesSequence(now.Options.Auto.Formula) {
			n.warn("既存の%d件の値はそのまま残します。連番が重ならないように、開始番号を確認してください", used)
		} else if a := old.Options.Auto; a != nil && used > 0 {
			if groups := sequenceGroups(now.Options.Auto.Formula); len(groups) > 0 && !slices.Equal(groups, sequenceGroups(a.Formula)) {
				n.warn("番号を数える範囲が変わりました。新しい範囲では開始番号から数えます。既存の%d件の番号は変わりません", used)
			}
		}
	}
	nulls := 0
	if sameType(*old, *now) {
		for _, c := range old.Options.Choices {
			if slices.ContainsFunc(now.Options.Choices, func(x Choice) bool { return x.ID == c.ID }) {
				continue
			}
			cond := old.col() + " = ?"
			if old.Type == TypeMultiSelect {
				cond = "EXISTS (SELECT 1 FROM json_each(" + old.col() + ") WHERE value = ?)"
			}
			if used := count("SELECT count(*)"+from+" WHERE "+cond, c.ID); used > 0 {
				n.block("選択肢「%s」は%d件のレコードで使用中のため削除できません", c.Label, used)
			}
			if name := usedBy(&c); name != "" {
				n.block("選択肢「%s」はデータブランチ「%s」で使用中のため削除できません", c.Label, name)
			}
		}
		if now.Unique && !old.Unique {
			if dup := count("SELECT count(*) FROM (SELECT 1" + from + " WHERE " + old.col() + " IS NOT NULL GROUP BY " + old.col() + " HAVING count(*) > 1)"); dup > 0 {
				n.block("「%s」には重複した値が%d種類あるため、重複禁止にできません", old.Label, dup)
			}
		}
		if now.Options.Rule != nil && jsonOf(now.Options.Rule) != jsonOf(old.Options.Rule) && err == nil {
			var bad int
			if bad, err = countViolations(ctx, tx, o, *now); bad > 0 {
				n.warn("既存の%d件が入力規則に合っていません。次に編集するときに直す必要があります", bad)
			}
		}
		if now.Required && !old.Required {
			nulls = count("SELECT count(*)" + from + " WHERE " + old.col() + " IS NULL")
		}
	} else {
		if !convertible(old.Type, now.Type) || old.Options.TargetObjectID != now.Options.TargetObjectID {
			n.block("「%s」は%sから%sに変更できません。新しい項目を追加してください", old.Label, typeName(sc, *old), typeName(sc, *now))
			return
		}
		if name := usedBy(nil); name != "" {
			n.block("データブランチ「%s」で「%s」を変更中です。先に反映か破棄をしてください", name, old.Label)
		}
		var values []valueCount
		if err == nil {
			values, err = distinctValues(ctx, tx, o, *old)
		}
		converted, failed, dup, samples, seen := 0, 0, 0, []string{}, map[any]int{}
		for _, v := range values {
			enc, convErr := convert(*old, *now, v.raw)
			switch {
			case convErr != nil:
				failed += v.n
				if len(samples) < 3 {
					text := []rune(old.text(v.raw))
					if len(text) > 30 {
						text = append(text[:30], '…')
					}
					samples = append(samples, fmt.Sprintf("「%s」(%s)", string(text), convErr))
				}
			case enc == nil:
				nulls += v.n
			default:
				converted += v.n
				if seen[enc] += v.n; seen[enc] > 1 && seen[enc]-v.n < 2 {
					dup++
				}
			}
		}
		if converted > 0 {
			n.warn("%d件の値を変換します", converted)
		}
		if failed > 0 {
			n.block("%d件の値を変換できません。例: %s", failed, strings.Join(samples, "、"))
		}
		if now.Unique && dup > 0 {
			n.block("変換後の値が%d種類で重複するため、重複禁止にできません", dup)
		}
		if old.Required {
			nulls = 0
		}
	}
	if now.Required && nulls > 0 {
		n.warn("%d件が空です。必須なので、次に編集するときに入力が必要になります", nulls)
	}
	return
}

func typeName(sc *Schema, f Field) string {
	switch f.Type {
	case TypeDecimal:
		return fmt.Sprintf("小数(%d桁)", f.Options.Scale)
	case TypeFormula:
		return fmt.Sprintf("数式(数値は小数%d桁)", f.Options.Scale)
	case TypeRelation:
		if o, err := sc.object(f.Options.TargetObjectID); err == nil {
			return "「" + o.Label + "」の参照"
		}
	}
	return typeNames[f.Type]
}

// --- 型を変える前の値 ---

type formerField struct {
	Field
	untilSeq int64
	changed  string
}

// formerFields はフィールドIDごとの以前の定義。古い順。
type formerFields map[string][]formerField

func loadFormerFields(ctx context.Context, tx *sql.Tx) (formerFields, error) {
	out := formerFields{}
	_, err := collect(ctx, tx, func(r *sql.Rows) (struct{}, error) {
		var f formerField
		var opts string
		err := r.Scan(&f.ID, &f.untilSeq, &f.Type, &opts, &f.changed)
		if err == nil {
			err = unmarshal(opts, &f.Options)
		}
		out[f.ID] = append(out[f.ID], f)
		return struct{}{}, err
	}, "SELECT field_id, until_seq, type, options, created_at FROM _meta_field_versions ORDER BY id")
	return out, err
}

func (fs formerFields) find(id string, in func(formerField) bool) (Field, bool) {
	if i := slices.IndexFunc(fs[id], in); i >= 0 {
		return fs[id][i].Field, true
	}
	return Field{}, false
}

// at は、変更ログの seq の時点での定義が今と違えば返す。
func (fs formerFields) at(id string, seq int64) (Field, bool) {
	return fs.find(id, func(f formerField) bool { return seq <= f.untilSeq })
}

// before は、日時 at の時点での定義が今と違えば返す。
func (fs formerFields) before(id, at string) (Field, bool) {
	return fs.find(id, func(f formerField) bool { return at <= f.changed })
}

// formerValue は以前の型の値。今の型としては読めないため、文字列で見せる。
type formerValue struct {
	Text string `json:"text"`
}

func (f Field) former(raw any) any {
	if raw == nil {
		return nil
	}
	return formerValue{f.text(raw)}
}

// formerChange は変更ログの1項目 {"old":…,"new":…} を、文字列で見せる形にする。
func (f Field) formerChange(raw json.RawMessage) (json.RawMessage, error) {
	m := map[string]any{}
	if err := unmarshal(string(raw), &m); err != nil {
		return nil, err
	}
	for _, k := range slices.Collect(maps.Keys(m)) {
		if m[k] == nil {
			continue
		}
		if enc, err := f.encode(m[k]); err == nil {
			m[k] = f.former(enc)
		} else {
			m[k] = formerValue{fmt.Sprint(m[k])}
		}
	}
	return json.Marshal(m)
}

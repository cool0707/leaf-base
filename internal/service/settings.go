package service

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cool0707/leaf-base/internal/store"
)

// 項目ごとの初期値と入力規則。

// Rule は入力規則。空でない値にだけ適用する。空を許すかどうかは「必須」で決める。
type Rule struct {
	Min       any    `json:"min,omitempty"` // 数値・日付・日時の範囲。項目と同じ形式の値
	Max       any    `json:"max,omitempty"`
	MinLength int    `json:"minLength,omitempty"` // 文字数の範囲
	MaxLength int    `json:"maxLength,omitempty"`
	Pattern   string `json:"pattern,omitempty"` // 値全体に一致すべき正規表現
	Formula   string `json:"formula,omitempty"` // 成り立つべき条件
	Message   string `json:"message,omitempty"` // 合わないときに見せる説明
}

// 入力する人や日によって変わる初期値
var dynamicDefaults = map[FieldType]string{TypeDate: "@today", TypeDateTime: "@now", TypeUser: "@me"}

var dynamicNames = map[string]string{"@today": "今日", "@now": "現在の日時", "@me": "入力した人"}

func (f Field) defaultValue(a Actor) any {
	v := f.Options.Default
	if s, ok := v.(string); ok && s == dynamicDefaults[f.Type] {
		switch s {
		case "@today":
			return time.Now().Format(time.DateOnly)
		case "@now":
			return store.Now()
		case "@me":
			return a.ID
		}
	}
	return v
}

// value は、数式の項目を計算結果の型の項目とみなして返す。
func (f Field) value() Field {
	if f.Type == TypeFormula {
		f.Type = cmp.Or(f.Options.Result, TypeText)
	}
	return f
}

func isNumberType(t FieldType) bool { return t == TypeInteger || t == TypeDecimal }
func isTimeType(t FieldType) bool   { return t == TypeDate || t == TypeDateTime }
func isTextType(t FieldType) bool   { return t == TypeText || t == TypeLongText }

// normalizeSettings は表示形式・初期値・入力規則を検証し、f.Options に入れる。型ごとの設定は済んでいること。
func (f *Field) normalizeSettings(o *Object, in FieldOptions) error {
	t := f.value().Type
	if isNumberType(t) || isTimeType(t) || isTextType(t) {
		if f.Options.Format = strings.TrimSpace(in.Format); f.Options.Format != "" {
			if err := checkFormat(f.Options.Format); err != nil {
				return err
			}
		}
	}
	if f.Type == TypeFormula {
		return nil
	}
	if in.Auto != nil {
		return f.normalizeAuto(o, *in.Auto)
	}
	if in.Rule != nil {
		r, err := f.normalizeRule(o, *in.Rule)
		if err != nil {
			return err
		}
		if r != (Rule{}) {
			f.Options.Rule = &r
		}
	}

	def := in.Default
	if s, ok := def.(string); ok && s != "" && s == dynamicDefaults[f.Type] {
		f.Options.Default = def
	} else {
		// 新しい選択肢はまだIDがないので、名前でも指定できるようにする
		byLabel := func(v any) any {
			for _, c := range f.Options.Choices {
				if v == c.Label {
					return c.ID
				}
			}
			return v
		}
		switch f.Type {
		case TypeSelect:
			def = byLabel(def)
		case TypeMultiSelect:
			if list, ok := def.([]any); ok {
				def = mappedAny(list, byLabel)
			}
		}
		enc, err := f.encode(def)
		if err != nil {
			return invalid("初期値が正しくありません: %s", err)
		}
		if enc == nil || f.Type == TypeBoolean && enc == int64(0) {
			return nil
		}
		if why := f.violation(enc); why != "" {
			return invalid("初期値が入力規則に合っていません: %s", why)
		}
		f.Options.Default = f.decode(enc)
	}
	if f.Type == TypeRelation {
		return invalid("参照の項目には初期値を設定できません")
	}
	if f.Unique {
		return invalid("重複禁止の項目には初期値を設定できません")
	}
	return nil
}

func mappedAny(list []any, fn func(any) any) []any {
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = fn(v)
	}
	return out
}

func (f Field) normalizeRule(o *Object, in Rule) (r Rule, err error) {
	switch {
	case isNumberType(f.Type) || isTimeType(f.Type):
		var bounds [2]any
		for i, v := range []any{in.Min, in.Max} {
			if bounds[i], err = f.encode(v); err != nil {
				return r, invalid("入力規則の範囲が正しくありません: %s", err)
			}
		}
		if bounds[0] != nil && bounds[1] != nil && compareStored(bounds[0], bounds[1]) > 0 {
			return r, invalid("入力規則の最小値が最大値を超えています")
		}
		r.Min, r.Max = f.decode(bounds[0]), f.decode(bounds[1])
	case isTextType(f.Type):
		if in.MinLength < 0 || in.MaxLength < 0 || in.MaxLength > 0 && in.MinLength > in.MaxLength {
			return r, invalid("入力規則の文字数の範囲が正しくありません")
		}
		r.MinLength, r.MaxLength = in.MinLength, in.MaxLength
		if r.Pattern = in.Pattern; r.Pattern != "" {
			if utf8.RuneCountInString(r.Pattern) > 500 {
				return r, invalid("入力規則の形式は500文字以内で指定してください")
			}
			if _, err := compilePattern(r.Pattern); err != nil {
				return r, invalid("入力規則の形式(正規表現)が正しくありません")
			}
		}
	}
	if strings.TrimSpace(in.Formula) != "" {
		if r.Formula, err = normalizeFormula(o, in.Formula); err == nil {
			_, err = o.compileRule(f, r.Formula)
		}
		if err != nil {
			return r, invalid("入力規則の条件: %s", err)
		}
	}
	if r != (Rule{}) {
		if r.Message = strings.TrimSpace(in.Message); utf8.RuneCountInString(r.Message) > 200 {
			return r, invalid("入力規則の説明は200文字以内で入力してください")
		}
	}
	return r, nil
}

func (o *Object) compileRule(f Field, src string) (*program, error) {
	p, err := o.compileSource("", src)
	if err == nil && p.kind != kindBool {
		err = errValue("「[金額] > 0」のように、成り立つかどうかを表す式を入力してください")
	}
	return p, err
}

var patterns sync.Map // 正規表現 -> *regexp.Regexp

func compilePattern(s string) (*regexp.Regexp, error) {
	if re, ok := patterns.Load(s); ok {
		return re.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile("^(?:" + s + ")$")
	if err == nil {
		patterns.Store(s, re)
	}
	return re, err
}

// compareStored は同じ型の DB の値を比べる。日付・日時は文字列のままで時刻順に並ぶ。
func compareStored(a, b any) int {
	if x, ok := a.(int64); ok {
		y, _ := b.(int64)
		return cmp.Compare(x, y)
	}
	x, _ := a.(string)
	y, _ := b.(string)
	return strings.Compare(x, y)
}

// violation は、空でない DB の値が範囲・文字数・形式の規則に合わなければ、その理由を返す。
func (f Field) violation(enc any) string {
	r := f.Options.Rule
	if r == nil || enc == nil {
		return ""
	}
	lo, _ := f.encode(r.Min)
	hi, _ := f.encode(r.Max)
	show := func(v any) string {
		if t, err := time.Parse(time.RFC3339, f.text(v)); err == nil && f.Type == TypeDateTime {
			return t.Local().Format("2006/01/02 15:04")
		}
		return f.text(v)
	}
	why := ""
	if s, ok := enc.(string); ok && isTextType(f.Type) {
		n := utf8.RuneCountInString(s)
		re, err := compilePattern(r.Pattern)
		switch {
		case r.MinLength > 0 && n < r.MinLength:
			why = fmt.Sprintf("%d文字以上で入力してください", r.MinLength)
		case r.MaxLength > 0 && n > r.MaxLength:
			why = fmt.Sprintf("%d文字以内で入力してください", r.MaxLength)
		case r.Pattern != "" && (err != nil || !re.MatchString(s)):
			why = "形式が正しくありません"
		}
	} else if lo != nil && compareStored(enc, lo) < 0 {
		why = show(lo) + " 以上の値を入力してください"
		if isTimeType(f.Type) {
			why = show(lo) + " 以降を入力してください"
		}
	} else if hi != nil && compareStored(enc, hi) > 0 {
		why = show(hi) + " 以下の値を入力してください"
		if isTimeType(f.Type) {
			why = show(hi) + " 以前を入力してください"
		}
	}
	if why != "" && r.Message != "" {
		return r.Message
	}
	return why
}

// condition は数式で書かれた入力規則。
type condition struct {
	Field
	*program
	why string
}

type conditions []condition

func (o *Object) conditions() (out conditions, err error) {
	for _, f := range o.Fields {
		r := f.Options.Rule
		if r == nil || r.Formula == "" {
			continue
		}
		p, err := o.compileRule(f, r.Formula)
		if err != nil {
			return nil, invalid("「%s」の入力規則の条件が正しくありません: %s", f.Label, err)
		}
		why := r.Message
		if why == "" {
			why = "条件を満たしていません"
			if !o.usesHidden(r.Formula) {
				why += ": " + showFormula(r.Formula, o.label)
			}
		}
		out = append(out, condition{f, p, why})
	}
	return
}

func (o *Object) label(id string) string {
	f, _ := o.field(id)
	return f.Label
}

// check は、raw のレコードが条件を満たすかを調べ、項目IDごとの理由を返す。
// touched は変更した項目。関係する項目を1つも変えていない条件は調べない。
func (cs conditions) check(raw map[string]any, touched func(id string) bool) map[string]string {
	bad := map[string]string{}
	for _, c := range cs {
		if raw[c.ID] == nil && c.Type != TypeBoolean || !touched(c.ID) && !slices.ContainsFunc(c.uses, touched) {
			continue
		}
		v, err := c.run(time.Now(), func(i int) any { return raw[c.fields[i].ID] })
		if v == false || err != nil {
			bad[c.ID] = c.why
		}
	}
	return bad
}

// checkConditions は、変更後のレコードが数式の入力規則に合うことを確かめる。
func (o *Object) checkConditions(raw map[string]any, touched func(id string) bool) error {
	cs, err := o.conditions()
	if err != nil {
		return err
	}
	return o.invalidFields(cs.check(raw, touched))
}

// invalidFields は項目ごとの理由をまとめる。見えない項目の理由は、項目名も中身も出さずに伝える。
func (o *Object) invalidFields(bad map[string]string) error {
	if len(bad) == 0 {
		return nil
	}
	maps.DeleteFunc(bad, func(id, _ string) bool { f, _ := o.field(id); return f.hidden })
	if len(bad) == 0 {
		return invalid("閲覧権限のない項目が必須か、入力規則に合わないため、保存できません。アプリの管理者に確認してください")
	}
	return &Error{Code: CodeInvalid, Message: "入力内容を確認してください", Fields: bad}
}

// countViolations は、f の入力規則に合わない既存のレコードを数える。o は今のDBと同じ形の定義。
func countViolations(ctx context.Context, tx *sql.Tx, o *Object, f Field) (n int, err error) {
	values, err := distinctValues(ctx, tx, o, f)
	if err != nil {
		return 0, err
	}
	bad := []any{}
	for _, v := range values {
		if v.raw != nil && f.violation(v.raw) != "" {
			bad = append(bad, v.raw)
		}
	}
	cond, args := f.col()+" IN (SELECT value FROM json_each(?))", []any{jsonOf(bad)}
	if src := f.Options.Rule.Formula; src != "" {
		// 同時に追加する項目を使う条件は、まだ調べられない
		if p, err := o.with(f).compileRule(f, src); err == nil && !slices.ContainsFunc(p.fields, func(x Field) bool {
			was, ok := o.field(x.ID)
			return !ok || !sameType(was, x)
		}) {
			expr, vals := p.call(0)
			cond, args = cond+" OR "+storedExpr(f)+" IS NOT NULL AND "+expr+" = 0", append(args, vals...)
		}
	}
	err = tx.QueryRowContext(ctx, "SELECT count(*) FROM "+o.table()+" WHERE "+cond, args...).Scan(&n)
	return
}

// with は、f を加えた(同じIDがあれば置き換えた)定義を返す。
func (o *Object) with(f Field) *Object {
	out := *o
	out.Fields = slices.Clone(o.Fields)
	if i := slices.IndexFunc(out.Fields, func(x Field) bool { return x.ID == f.ID }); i >= 0 {
		out.Fields[i] = f
	} else {
		out.Fields = append(out.Fields, f)
	}
	return &out
}

// sources は、項目の数式・自動で入れる式・入力規則の条件をつなげたもの。
func (f Field) sources() string {
	out := f.Options.Formula
	if a := f.Options.Auto; a != nil {
		out += "\n" + a.Formula
	}
	if r := f.Options.Rule; r != nil {
		out += "\n" + r.Formula
	}
	return out
}

// renamedChoices は、名前を変えた選択肢を式の中で使っている項目を知らせる。式は選択肢を名前で比べるため。
func (o *Object) renamedChoices(old, now Field) (warnings []string) {
	for _, c := range old.Options.Choices {
		if x := find(now.Options.Choices, c.ID, choiceID); x != nil && x.Label == c.Label {
			continue
		}
		for _, f := range o.Fields {
			if src := f.sources(); strings.Contains(src, "{"+old.ID+"}") && strings.Contains(src, `"`+strings.ReplaceAll(c.Label, `"`, `""`)+`"`) {
				warnings = append(warnings, fmt.Sprintf("選択肢「%s」の名前は「%s」の式で使われています。式も直してください", c.Label, f.Label))
			}
		}
	}
	return
}

// formulaUsing は、項目 id を式か入力規則で直接使っている項目の名前を返す。なければ空。
func (o *Object) formulaUsing(id string) string {
	for _, f := range o.Fields {
		if f.ID != id && strings.Contains(f.sources(), "{"+id+"}") {
			return f.Label
		}
	}
	return ""
}

// refreshFormulas は、項目を変えた後もすべての式が成り立つことを確かめ、結果の型が変わった数式を保存する。
func (o *Object) refreshFormulas(ctx context.Context, tx *sql.Tx) (changed bool, err error) {
	if _, err := o.conditions(); err != nil {
		return false, err
	}
	if _, err := o.autos(); err != nil {
		return false, err
	}
	for i := range o.Fields {
		f := &o.Fields[i]
		if f.Type != TypeFormula {
			continue
		}
		p, err := o.compile(*f)
		if err != nil {
			return false, invalid("「%s」の式が成り立たなくなります: %s", f.Label, err)
		}
		if t := p.resultType(f.Options.Scale); t != f.Options.Result {
			f.Options.Result, changed = t, true
			if _, err := tx.ExecContext(ctx, "UPDATE _meta_fields SET options = ? WHERE id = ?", jsonOf(f.Options), f.ID); err != nil {
				return false, err
			}
		}
	}
	return
}

func describeDefault(f Field) string {
	if s, ok := f.Options.Default.(string); ok && dynamicNames[s] != "" && s == dynamicDefaults[f.Type] {
		return dynamicNames[s]
	}
	if f.Options.Default == nil {
		return ""
	}
	if f.Type == TypeUser {
		return "指定したユーザー"
	}
	enc, err := f.encode(f.Options.Default)
	if err != nil {
		return fmt.Sprint(f.Options.Default)
	}
	return f.text(enc)
}

func describeRule(f Field, label func(id string) string) string {
	r := f.Options.Rule
	if r == nil {
		return ""
	}
	var parts []string
	add := func(format string, a ...any) { parts = append(parts, fmt.Sprintf(format, a...)) }
	if r.Min != nil {
		add("%v 以上", r.Min)
	}
	if r.Max != nil {
		add("%v 以下", r.Max)
	}
	if r.MinLength > 0 {
		add("%d文字以上", r.MinLength)
	}
	if r.MaxLength > 0 {
		add("%d文字以内", r.MaxLength)
	}
	if r.Pattern != "" {
		add("形式 %s", r.Pattern)
	}
	if r.Formula != "" {
		add("条件 %s", showFormula(r.Formula, label))
	}
	if r.Message != "" {
		add("説明「%s」", r.Message)
	}
	return strings.Join(parts, "、")
}

// --- 式の確認 ---

type FormulaInput struct {
	FieldID string `json:"fieldId"` // 編集中の項目。新しい項目なら空
	Formula string `json:"formula"`
	Scale   int    `json:"scale"`

	// 自動で入れる式を試すときだけ指定する。Auto の式の代わりに Formula を使う
	Auto  *Auto     `json:"auto"`
	Type  FieldType `json:"type"`
	Label string    `json:"label"` // 自分自身を使う式のため、まだ保存していない名前も渡す
}

type FormulaSample struct {
	Title string `json:"title"`
	Value any    `json:"value"`
}

type FormulaPreview struct {
	Result  FieldType       `json:"result"`
	Samples []FormulaSample `json:"samples"`
}

// PreviewFormula は、保存する前の式を最近のレコードで試し、結果の型と値を返す。
func (s *Service) PreviewFormula(ctx context.Context, a Actor, appID, objectID string, in FormulaInput) (out FormulaPreview, err error) {
	if err := a.require(ActionAppManage, appID); err != nil {
		return out, err
	}
	out.Samples = []FormulaSample{}
	err = s.readObject(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		if in.Auto != nil {
			auto := *in.Auto
			auto.Formula = in.Formula
			f := Field{ID: in.FieldID, Label: cmp.Or(strings.TrimSpace(in.Label), "\x00"), Type: in.Type, Options: FieldOptions{Scale: in.Scale, Auto: &auto}}
			if err := sc.normalizeField(o, &f); err != nil {
				return err
			}
			out.Result = f.Type
			out.Samples, err = s.previewAuto(ctx, tx, a, o, f)
			return err
		}
		label := o.label(in.FieldID)
		if label == "" {
			label = "\x00" // まだ名前のない項目。式の中の項目名とは決して一致しない
		}
		f := Field{ID: in.FieldID, Label: label, Type: TypeFormula, Options: FieldOptions{Formula: in.Formula, Scale: in.Scale}}
		if err := sc.normalizeField(o, &f); err != nil {
			return err
		}
		p, err := o.with(f).compile(f)
		if err != nil {
			return invalid("%s", err)
		}
		out.Result = f.Options.Result
		rs, err := selectRecords(ctx, tx, o, mainSource(o), "ORDER BY _id DESC LIMIT 5")
		for _, r := range rs {
			raw := p.result(time.Now(), f.Options.Scale, func(i int) any { return r.raw[p.fields[i].ID] })
			out.Samples = append(out.Samples, FormulaSample{r.Title, f.decode(raw)})
		}
		return err
	})
	return
}

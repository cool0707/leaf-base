package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/cool0707/leaf-base/internal/store"
)

// 自動で入れる項目。作成日や連番のように、人は入力せず、レコードを保存するときに決めた値を列に残す。
//
// 数式の項目と違い、値は保存した時点のまま変わらない。式の中では、連番と操作した人の名前も使える。
// データブランチでは下書きの間は空にしておき、本番に反映するときに入れる。破棄した下書きが番号を使ったり、
// 本番で先に使われた番号と重なったりしないようにするため。人は下書きを書いた人、日時は反映した日時とする。

const (
	autoCreate = "create" // 作成したとき
	autoSave   = "save"   // 作成したときと、変更するたび
)

// Auto は自動で入れる項目の設定。
type Auto struct {
	On      string `json:"on"`
	Formula string `json:"formula,omitempty"` // ユーザーの項目には使わず、操作した人を入れる
	Start   int64  `json:"start,omitempty"`   // 連番の最初の番号。すでに進んでいれば、続きの番号を使う
	Fill    bool   `json:"fill,omitempty"`    // 設定したときに、すでにあるレコードの空欄にも入れる
}

var autoTypes = []FieldType{TypeText, TypeLongText, TypeInteger, TypeDecimal, TypeBoolean, TypeDate, TypeDateTime, TypeUser}

func (f *Field) normalizeAuto(o *Object, in Auto) error {
	if !slices.Contains(autoTypes, f.Type) {
		return invalid("%sの項目には、自動で値を入れられません", typeNames[f.Type])
	}
	if in.On != autoCreate && in.On != autoSave {
		return invalid("自動で値を入れるときを指定してください")
	}
	// 入力しない項目なので、入力のための設定は持たない
	f.Required, f.Options.Notify = false, false
	auto := &Auto{On: in.On, Fill: in.Fill}
	f.Options.Auto = auto
	if f.Type == TypeUser {
		return nil
	}
	var err error
	if auto.Formula, err = normalizeFormula(o, in.Formula); err == nil {
		_, err = o.compileAuto(*f)
	}
	if err != nil {
		return invalid("自動で入れる式: %s", err)
	}
	if in.Start < 0 || in.Start > maxSafeInteger {
		return invalid("連番の開始番号が正しくありません")
	}
	if in.Start > 1 {
		auto.Start = in.Start
	}
	return nil
}

// autoFunctions は自動で入れる式でだけ使える関数。
var autoFunctions = map[string]function{
	"SEQ": {0, -1, func(args []expr) (expr, error) {
		return expr{kind: kindNumber, eval: func(env *calcEnv) (any, error) {
			group := make([]string, len(args))
			for i, a := range args {
				if a.group != nil {
					group[i] = a.group(env)
					continue
				}
				var err error
				if group[i], err = textOf(env, a); err != nil {
					return nil, err
				}
			}
			n, err := env.seq(strings.Join(group, "\x00"))
			return new(big.Rat).SetInt64(n), err
		}}, nil
	}},
	"USERNAME": {0, 0, func([]expr) (expr, error) {
		return expr{kind: kindText, eval: func(env *calcEnv) (any, error) { return env.user() }}, nil
	}},
}

var oneLine = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

// compileAuto は自動で入れる式を組み立て、結果を項目の型にそろえる。
func (o *Object) compileAuto(f Field) (*program, error) {
	if f.Type == TypeUser {
		return &program{}, nil
	}
	p, err := o.compileWith(&compiler{auto: true}, f.Options.Auto.Formula)
	if err != nil {
		return nil, err
	}
	want, e := f.kind(), p.expr
	switch {
	case want == kindText:
		p.expr = textExpr(func(s []string) (string, error) {
			if f.Type == TypeText {
				return oneLine.Replace(s[0]), nil
			}
			return s[0], nil
		}, e)
	case want == kindDate && e.kind == kindDateTime:
		p.expr = asDate(e)
	case want == kindDateTime && e.kind == kindDate:
		p.expr = asDateTime(e)
	case want != e.kind:
		return nil, fmt.Errorf("結果が%sになる式を入力してください。この式の結果は%sです", kindNames[want], kindNames[e.kind])
	}
	return p, nil
}

type autoField struct {
	Field
	*program
}

// autos は自動で入れる項目を、ほかの自動の項目を使うものが後になる順で返す。
// 自分自身を使う式では、変更前の値が使われる。
func (o *Object) autos() (out []autoField, err error) {
	var left []autoField
	for _, f := range o.Fields {
		if f.Options.Auto == nil {
			continue
		}
		p, err := o.compileAuto(f)
		if err != nil {
			return nil, invalid("「%s」に自動で入れる式が成り立たなくなります: %s", f.Label, err)
		}
		left = append(left, autoField{f, p})
	}
	for len(left) > 0 {
		i := slices.IndexFunc(left, func(a autoField) bool {
			return !slices.ContainsFunc(left, func(b autoField) bool { return a.ID != b.ID && slices.Contains(a.uses, b.ID) })
		})
		if i < 0 {
			return nil, invalid("「%s」に自動で入れる式が、ほかの自動の項目と互いの結果を必要としています", left[0].Label)
		}
		out, left = append(out, left[i]), slices.Delete(left, i, i+1)
	}
	return
}

type stamp struct {
	at   time.Time
	user string
}

// autoRun は1つのトランザクションで自動の値を決める。連番は save を呼ぶまで進めない。
type autoRun struct {
	ctx    context.Context
	core   *store.DB
	tx     *sql.Tx
	o      *Object
	fields []autoField
	names  map[string]string // ユーザーID -> 名前
	last   map[[2]string]int64
	used   map[string]map[any]bool // 重複禁止の項目で、まだ書き込んでいない値
	err    error
}

func (s *Service) newAutoRun(ctx context.Context, tx *sql.Tx, o *Object) (*autoRun, error) {
	r := &autoRun{ctx: ctx, core: s.core, tx: tx, o: o, names: map[string]string{}, last: map[[2]string]int64{}, used: map[string]map[any]bool{}}
	var err error
	r.fields, err = o.autos()
	return r, err
}

func (r *autoRun) nameOf(user string) (string, error) {
	name, ok := r.names[user]
	if !ok {
		if err := r.core.Read(r.ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(r.ctx, "SELECT display_name FROM users WHERE id = ?", user).Scan(&name)
		}); err != nil && !errors.Is(err, sql.ErrNoRows) {
			r.err = err
			return "", err
		}
		r.names[user] = name
	}
	return name, nil
}

func (r *autoRun) next(f Field, group string) (int64, error) {
	k := [2]string{f.ID, group}
	n, ok := r.last[k]
	if !ok {
		if err := r.tx.QueryRowContext(r.ctx, "SELECT last FROM _sequences WHERE field_id = ? AND grp = ?", f.ID, group).Scan(&n); err != nil && !errors.Is(err, sql.ErrNoRows) {
			r.err = err // 式の計算の失敗とは違い、空にして続けてはいけない
			return 0, err
		}
	}
	if n = max(n+1, f.Options.Auto.Start); n > maxSafeInteger {
		return 0, errCalc
	}
	r.last[k] = n
	return n, nil
}

// save は使った連番を記録する。書き込みと同じトランザクションなので、失敗すれば番号も戻り、欠番にならない。
func (r *autoRun) save() error {
	for k, n := range r.last {
		if _, err := r.tx.ExecContext(r.ctx, `INSERT INTO _sequences (field_id,grp,last) VALUES (?,?,?)
			ON CONFLICT (field_id, grp) DO UPDATE SET last = excluded.last`, k[0], k[1], n); err != nil {
			return err
		}
	}
	return nil
}

func (r *autoRun) value(f autoField, raw map[string]any, by stamp) (any, error) {
	if f.Type == TypeUser {
		return by.user, nil
	}
	env := f.env(by.at, func(i int) any { return raw[f.fields[i].ID] })
	env.user = func() (string, error) { return r.nameOf(by.user) }
	issued := map[string]int64{} // 1つの式の中では、何度書いても同じ番号にする
	env.seq = func(group string) (n int64, err error) {
		n, ok := issued[group]
		if !ok {
			if n, err = r.next(f.Field, group); err == nil {
				issued[group] = n
			}
		}
		return
	}
	v := f.resultIn(env, f.Options.Scale)
	return v, r.err
}

// values は、raw を書き込むときに自動で入れる値と、項目ごとの入れられない理由を返す。
func (r *autoRun) values(recordID string, raw map[string]any, by func(autoField) stamp, wanted func(autoField) bool) (out map[string]any, bad map[string]string, err error) {
	out, bad = map[string]any{}, map[string]string{}
	if len(r.fields) == 0 {
		return
	}
	raw = overlaid(raw, nil)
	for _, f := range r.fields {
		if !wanted(f) {
			continue
		}
		v, err := r.value(f, raw, by(f))
		if err != nil {
			return nil, nil, err
		}
		out[f.ID], raw[f.ID] = v, v
		if !f.Unique || v == nil {
			continue
		}
		dup := r.used[f.ID][v]
		if !dup {
			if err := r.tx.QueryRowContext(r.ctx, "SELECT EXISTS (SELECT 1 FROM "+r.o.table()+" WHERE "+f.col()+" = ? AND _id <> ?)", v, recordID).Scan(&dup); err != nil {
				return nil, nil, err
			}
		}
		if dup {
			bad[f.ID] = fmt.Sprintf("自動で入れる値「%s」は既に登録されています。アプリの管理者に、式と連番の開始番号を確認してください", f.text(v))
		}
		if r.used[f.ID] == nil {
			r.used[f.ID] = map[any]bool{}
		}
		r.used[f.ID][v] = true
	}
	return
}

// forSave は、レコードの作成か変更で入れる値を求める。
func (r *autoRun) forSave(recordID string, raw map[string]any, by stamp, creating bool) (map[string]any, map[string]string, error) {
	return r.values(recordID, raw, func(autoField) stamp { return by }, func(f autoField) bool { return creating || f.Options.Auto.On == autoSave })
}

// autoValues は、1件のレコードの保存で自動で入れる値を返す。keep なら連番を進める。
func (s *Service) autoValues(ctx context.Context, tx *sql.Tx, o *Object, recordID string, raw map[string]any, by stamp, creating, keep bool) (map[string]any, error) {
	r, err := s.newAutoRun(ctx, tx, o)
	if err != nil {
		return nil, err
	}
	out, bad, err := r.forSave(recordID, raw, by, creating)
	if err == nil && keep {
		if err = o.invalidFields(bad); err == nil {
			err = r.save()
		}
	}
	return out, err
}

// fills は、old を f に変えたときに、すでにあるレコードの空欄を埋めるかどうか。
func (f Field) fills(old *Field) bool {
	a := f.Options.Auto
	return a != nil && a.Fill && (old == nil || !sameType(*old, f) || jsonOf(old.Options.Auto) != jsonOf(a))
}

// fillAutos は、すでにあるレコードの空欄に、作成した(変更するたびに入れる項目は最後に変更した)日時と人をもとに値を入れる。
// 連番は作成した順になる。構造の変更の一部として扱い、型の変換と同じように変更ログには残さない。
func (s *Service) fillAutos(ctx context.Context, tx *sql.Tx, o *Object, wanted func(Field) bool) error {
	r, err := s.newAutoRun(ctx, tx, o)
	if err != nil {
		return err
	}
	var empty []string
	for _, f := range r.fields {
		if wanted(f.Field) {
			empty = append(empty, f.col()+" IS NULL")
		}
	}
	if len(empty) == 0 {
		return nil
	}
	ids, err := stringList(ctx, tx, "SELECT _id FROM "+o.table()+" WHERE "+strings.Join(empty, " OR ")+" ORDER BY _created_at, _id")
	if err != nil {
		return err
	}
	for part := range slices.Chunk(ids, 1000) {
		records, err := recordsByID(ctx, tx, o, part)
		if err != nil {
			return err
		}
		for _, id := range part {
			rec := records[id]
			var created, updated stamp
			for _, x := range []struct {
				dst      *stamp
				at, user string
			}{{&created, rec.CreatedAt, rec.CreatedBy}, {&updated, rec.UpdatedAt, rec.UpdatedBy}} {
				at, err := time.Parse(time.RFC3339, x.at)
				if err != nil {
					return err
				}
				*x.dst = stamp{at.Local(), x.user}
			}
			vals, bad, err := r.values(id, rec.raw, func(f autoField) stamp {
				if f.Options.Auto.On == autoSave {
					return updated
				}
				return created
			}, func(f autoField) bool { return wanted(f.Field) && rec.raw[f.ID] == nil })
			if err != nil {
				return err
			}
			for id, why := range bad {
				return fail(CodeConflict, "すでにあるレコードの「%s」に値を入れられません: %s", o.label(id), why)
			}
			maps.DeleteFunc(vals, func(_ string, v any) bool { return v == nil })
			if len(vals) == 0 {
				continue
			}
			var sets []string
			var args []any
			for _, f := range r.fields {
				if v, ok := vals[f.ID]; ok {
					sets, args = append(sets, f.col()+" = ?"), append(args, v)
				}
			}
			if _, err := tx.ExecContext(ctx, "UPDATE "+o.table()+" SET "+strings.Join(sets, ", ")+" WHERE _id = ?", append(args, id)...); err != nil {
				return err
			}
		}
	}
	return r.save()
}

// previewAuto は、自動で入れる式を試した結果を返す。連番は次の番号を見せるだけで、進めない。
func (s *Service) previewAuto(ctx context.Context, tx *sql.Tx, a Actor, o *Object, f Field) (out []FormulaSample, err error) {
	p, err := o.with(f).compileAuto(f)
	if err != nil {
		return nil, invalid("%s", err)
	}
	rs := []Record{{Title: "次に作るレコード", raw: map[string]any{}}}
	if len(p.fields) > 0 {
		if rs, err = selectRecords(ctx, tx, o, mainSource(o), "ORDER BY _id DESC LIMIT 5"); err != nil {
			return nil, err
		}
	}
	// 番号の進み方が分かるように、古いものから続けて数える
	r := &autoRun{ctx: ctx, core: s.core, tx: tx, o: o, names: map[string]string{}, last: map[[2]string]int64{}}
	out = make([]FormulaSample, len(rs))
	for i, rec := range slices.Backward(rs) {
		v, err := r.value(autoField{f, p}, rec.raw, stamp{time.Now(), a.ID})
		if err != nil {
			return nil, err
		}
		out[i] = FormulaSample{rec.Title, f.decode(v)}
	}
	return
}

func describeAuto(a *Auto, label func(id string) string) string {
	if a == nil {
		return "入力する"
	}
	out := map[string]string{autoCreate: "作成時に", autoSave: "作成時と変更のたびに"}[a.On]
	if a.Formula == "" {
		out += "操作した人を入れる"
	} else {
		out += " = " + showFormula(a.Formula, label)
	}
	if a.Start > 0 {
		out += fmt.Sprintf("、連番は %d から", a.Start)
	}
	if a.Fill {
		out += "、すでにあるレコードの空欄にも入れる"
	}
	return out
}

func stampNow(a Actor) (stamp, string) {
	at := time.Now()
	return stamp{at, a.ID}, store.Time(at)
}

func usesSequence(formula string) bool { return len(sequenceGroups(formula)) > 0 }

// sequenceGroups は、式の中の SEQ の引数を返す。番号を数える範囲が変わったかどうかを比べるために使う。
func sequenceGroups(formula string) (out []string) {
	tokens, _ := tokenize(formula)
	for i, t := range tokens {
		if t.kind != 'i' || functionName(t.text) != "SEQ" {
			continue
		}
		args, depth := "", 0
		for _, x := range tokens[i+1:] {
			if x.kind == 'o' && x.text == "(" {
				depth++
			}
			if x.kind == 'o' && x.text == ")" {
				depth--
			}
			if depth == 0 {
				break
			}
			args += string(rune(x.kind)) + x.text + "\x00"
		}
		out = append(out, args)
	}
	return
}

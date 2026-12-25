package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func (e *env) auto(obj, label string, t FieldType, a Auto) string {
	e.Helper()
	if a.On == "" {
		a.On = autoCreate
	}
	return e.field(obj, Field{Label: label, Type: t, Options: FieldOptions{Scale: 2, Auto: &a}})
}

func (e *env) values(id string, fields ...string) string {
	e.Helper()
	r, out := e.get(e.orders, id), []string{}
	for _, f := range fields {
		out = append(out, fmt.Sprint(r.Values[f]))
	}
	return strings.Join(out, " ")
}

func (e *env) want(got, want string) {
	e.Helper()
	if got != want {
		e.Fatalf("got %q want %q", got, want)
	}
}

func TestAutoOnCreateAndSave(t *testing.T) {
	e := setupApp(t)
	today := time.Now().Format(time.DateOnly)
	day := e.auto(e.orders, "作成日", TypeDate, Auto{Formula: "TODAY()"})
	at := e.auto(e.orders, "更新日時", TypeDateTime, Auto{On: autoSave, Formula: "NOW()"})
	no := e.auto(e.orders, "番号", TypeInteger, Auto{Formula: "SEQ()"})
	code := e.auto(e.orders, "受注番号", TypeText, Auto{Formula: `TEXT([作成日],"yyyy")&"-"&TEXT([番号],"0000")`}) // ほかの自動の項目を使う
	by := e.auto(e.orders, "作成者", TypeUser, Auto{})
	last := e.auto(e.orders, "更新者", TypeText, Auto{On: autoSave, Formula: "ＵＳＥＲＮＡＭＥ()"})
	first := e.auto(e.orders, "当初金額", TypeDecimal, Auto{Formula: "[金額]"})
	done := e.auto(e.orders, "完了日", TypeDate, Auto{On: autoSave, Formula: `IF([状態]="完了",IF([完了日]="",TODAY(),[完了日]),"")`})
	big := e.auto(e.orders, "大口", TypeBoolean, Auto{Formula: "[金額]>=1000"})

	a := e.create(e.orders, map[string]any{e.title: "A", e.amount: "1200"})
	b := e.create(e.orders, map[string]any{e.title: "B"})
	e.want(e.values(a, day, no, code, by, last, first, done, big), today+" 1 "+today[:4]+"-0001 "+e.admin.ID+" "+e.admin.Name+" 1200.00 <nil> true")
	e.want(e.values(b, no, code, first, big), "2 "+today[:4]+"-0002 <nil> false")
	if r := e.get(e.orders, a); r.Values[at] != r.CreatedAt || r.Title != "A" {
		t.Fatalf("%+v", r)
	}

	// 変更すると、変更のたびに入れる項目だけが変わる。何も変えなければ、そのまま
	other := e.user("b@example.com", "member")
	before := e.get(e.orders, a)
	e.ok(e.UpdateRecord(e.ctx, other, e.app, e.orders, a, 1, map[string]any{e.amount: "1200.00"}))
	if now := e.get(e.orders, a); now.Version != 1 || now.Values[at] != before.Values[at] || now.Values[last] != e.admin.Name {
		t.Fatalf("変更がないのに変わった: %+v", now)
	}
	time.Sleep(2 * time.Millisecond)
	e.ok(e.UpdateRecord(e.ctx, other, e.app, e.orders, a, 1, map[string]any{e.amount: "5", e.status: e.choices["完了"]}))
	now := e.get(e.orders, a)
	e.want(e.values(a, no, by, last, first, done, big), "1 "+e.admin.ID+" "+other.Name+" 1200.00 "+today+" true")
	if now.Values[at] != now.UpdatedAt || now.Values[at] == before.Values[at] {
		t.Fatalf("%v %v", now.Values[at], before.Values[at])
	}
	e.update(e.orders, a, map[string]any{e.status: nil})
	e.want(e.values(a, done), "<nil>")

	// 入力はできず、初期値などと違って省いても渡しても人の値は入らない
	e.code(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, a, 3, map[string]any{no: json.Number("9")}), CodeInvalid)
	_, err := e.CreateRecord(e.ctx, e.admin, e.app, e.orders, map[string]any{e.title: "C", no: json.Number("9")})
	e.says(err, "自動で値が入る項目には入力できません")

	// 保存に失敗したら番号を使わない。消したレコードの番号は再び使わない
	_, err = e.CreateRecord(e.ctx, e.admin, e.app, e.orders, map[string]any{})
	e.code(err, CodeInvalid)
	c := e.create(e.orders, map[string]any{e.title: "C"})
	e.want(e.values(c, no), "3")
	e.ok(e.DeleteRecord(e.ctx, e.admin, e.app, e.orders, c, 1))
	e.want(e.values(e.create(e.orders, map[string]any{e.title: "D"}), no), "4")

	h, err := e.History(e.ctx, e.admin, e.app, e.orders, a)
	e.ok(err)
	if !strings.Contains(string(h[len(h)-1].Changes), no) || !strings.Contains(string(h[1].Changes), last) || strings.Contains(string(h[1].Changes), no) {
		t.Fatalf("履歴: %s / %s", h[1].Changes, h[len(h)-1].Changes)
	}
	// 普通の項目と同じように絞り込める
	if got := e.titles(RecordQuery{Filters: []Filter{{Field: no, Op: "gte", Value: json.Number("2")}}, Sort: []Sort{{Field: no, Desc: true}}}); !slices.Equal(got, []string{"D", "B"}) {
		t.Fatal(got)
	}
	// 自動をやめると、値を残したまま普通の項目に戻る
	e.ok(e.change(e.orders, no, func(f *Field) { f.Options.Auto = nil }))
	e.update(e.orders, a, map[string]any{no: json.Number("77")})
	e.want(e.values(a, no), "77")
	e.checkIntegrity()
}

func TestSequence(t *testing.T) {
	e := setupApp(t)
	no := e.auto(e.orders, "番号", TypeText, Auto{Formula: `[状態]&"-"&SEQ([状態])&"/"&SEQ([状態])&"/"&SEQ()`, Start: 10})
	todo, done := map[string]any{e.title: "x", e.status: e.choices["未着手"]}, map[string]any{e.title: "x", e.status: e.choices["完了"]}
	for i, c := range []struct {
		v    map[string]any
		want string
	}{{todo, "未着手-10/10/10"}, {done, "完了-10/10/11"}, {todo, "未着手-11/11/12"}} {
		if got := e.values(e.create(e.orders, c.v), no); got != c.want {
			t.Fatalf("%d: %s", i, got)
		}
	}
	// 開始番号を進めると、そこから続く。戻しても、使った番号には戻らない
	set := func(start int64) { e.ok(e.change(e.orders, no, func(f *Field) { f.Options.Auto.Start = start })) }
	set(100)
	e.want(e.values(e.create(e.orders, todo), no), "未着手-100/100/100")
	set(1)
	e.want(e.values(e.create(e.orders, todo), no), "未着手-101/101/101")

	// 同時に作っても重ならない
	only := e.auto(e.customers, "番号", TypeInteger, Auto{Formula: "SEQ()"})
	errs := make(chan error)
	for i := range 20 {
		go func() {
			_, err := e.CreateRecord(e.ctx, e.admin, e.app, e.customers, map[string]any{e.name: fmt.Sprint(i)})
			errs <- err
		}()
	}
	for range 20 {
		e.ok(<-errs)
	}
	p, err := e.ListRecords(e.ctx, e.admin, e.app, e.customers, RecordQuery{Sort: []Sort{{Field: only}}})
	e.ok(err)
	for i, r := range p.Records {
		if r.Values[only] != int64(i+1) {
			t.Fatalf("%d番目が%v", i, r.Values[only])
		}
	}

	// 重複禁止なら、手で入れてあった値と重なる番号は入れない
	key := e.field(e.customers, Field{Label: "旧番号", Type: TypeInteger, Unique: true})
	r := p.Records[0]
	e.update(e.customers, r.ID, map[string]any{key: json.Number("1")})
	warnings, err := e.UpdateField(e.ctx, e.admin, e.app, e.customers, key, Field{Label: "旧番号", Type: TypeInteger, Unique: true, Options: FieldOptions{Auto: &Auto{On: autoCreate, Formula: "seq()"}}})
	e.ok(err)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "開始番号を確認") {
		t.Fatal(warnings)
	}
	_, err = e.CreateRecord(e.ctx, e.admin, e.app, e.customers, map[string]any{e.name: "新"})
	e.says(err, "自動で入れる値「1」は既に登録されています")
	err = e.change(e.customers, key, func(f *Field) { f.Options.Auto.Fill = true })
	e.says(err, "すでにあるレコードの「旧番号」に値を入れられません")
	e.ok(e.change(e.customers, key, func(f *Field) { f.Options.Auto.Start, f.Options.Auto.Fill = 2, true }))
	if got := e.get(e.customers, p.Records[19].ID).Values[key]; got != int64(20) {
		t.Fatal(got)
	}
	e.create(e.customers, map[string]any{e.name: "新"})
}

func TestSequenceRange(t *testing.T) {
	e := setupApp(t)
	c1, c2 := e.create(e.customers, map[string]any{e.name: "甲社"}), e.create(e.customers, map[string]any{e.name: "乙社"})
	seq := func(label, args string) string {
		return e.auto(e.orders, label, TypeInteger, Auto{Formula: "SEQ(" + args + ")"})
	}
	byCustomer, byOwner, byStatus, byTags := seq("顧客別", "[顧客]"), seq("担当別", "[担当]"), seq("状態別", "[状態]"), seq("タグ別", "[タグ]")
	byYear, byMonth, both := seq("年度別", "FISCALYEAR([納期])"), seq("月別", `TEXT([納期],"yyyymm")`), seq("顧客と年度別", "[顧客],FISCALYEAR([納期])")
	add := func(customer any, status string, tags []any, due any) string {
		id := e.create(e.orders, map[string]any{e.title: "x", e.customer: customer, e.owner: e.admin.ID, e.status: e.choices[status], e.tags: tags, e.due: due})
		return e.values(id, byCustomer, byOwner, byStatus, byTags, byYear, byMonth, both)
	}
	urgent, large := e.choices["急ぎ"], e.choices["大口"]
	e.want(add(c1, "未着手", []any{urgent, large}, "2026-04-01"), "1 1 1 1 1 1 1")
	e.want(add(c1, "完了", []any{large, urgent}, "2026-05-31"), "2 2 1 2 2 1 2")
	e.want(add(c2, "未着手", []any{urgent}, "2027-03-31"), "1 3 2 1 3 1 1")
	e.want(add(c1, "未着手", nil, "2027-04-01"), "3 4 3 1 1 1 1")
	e.want(add(nil, "未着手", nil, nil), "1 5 4 2 1 1 1") // 空のものは、空どうしで数える

	// 選択肢の名前や並びを変えても、続きから数える
	e.ok(e.change(e.orders, e.status, func(f *Field) { f.Options.Choices[0].Label = "受付済み" }))
	e.ok(e.change(e.orders, e.tags, func(f *Field) { slices.Reverse(f.Options.Choices) }))
	e.want(add(c2, "未着手", []any{urgent, large}, "2026-05-01"), "2 6 5 3 4 2 2")

	// 作った後で区分を変えても、番号は変わらない
	id := e.create(e.orders, map[string]any{e.title: "x", e.customer: c1})
	e.update(e.orders, id, map[string]any{e.customer: c2})
	e.want(e.values(id, byCustomer), "4")

	// ユーザーと参照を使えるのは SEQ の中だけ
	for _, src := range []string{"[顧客]", `SEQ([顧客])&[顧客]`, `[担当]&SEQ([担当])`} {
		_, err := e.CreateField(e.ctx, e.admin, e.app, e.orders, Field{Label: "x", Type: TypeText, Options: FieldOptions{Auto: &Auto{On: autoCreate, Formula: src}}})
		e.says(err, "式に使えません")
	}
	e.says(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.customer), "使われているため")

	// すでにあるレコードも、範囲ごとに作成した順で数える
	filled := e.auto(e.orders, "後から", TypeText, Auto{Formula: `FISCALYEAR([納期])&"-"&SEQ(FISCALYEAR([納期]))`, Fill: true})
	p, err := e.ListRecords(e.ctx, e.admin, e.app, e.orders, RecordQuery{Sort: []Sort{{Field: "createdAt"}}})
	e.ok(err)
	var got []string
	for _, r := range p.Records {
		got = append(got, fmt.Sprint(r.Values[filled]))
	}
	slices.Sort(got)
	e.want(strings.Join(got, " "), "-1 -2 2026-1 2026-2 2026-3 2026-4 2027-1")

	// 設定中の例は、続けて数えた番号を新しい順に見せる。番号は進めない
	for range 2 {
		pv, err := e.PreviewFormula(e.ctx, e.admin, e.app, e.orders, FormulaInput{Formula: "SEQ([状態])", Type: TypeInteger, Label: "例", Auto: &Auto{On: autoCreate}})
		e.ok(err)
		var nums []string
		for _, s := range pv.Samples {
			nums = append(nums, fmt.Sprint(s.Value))
		}
		e.want(strings.Join(nums, " "), "1 4 3 2 1")
	}

	// 範囲を変えたら知らせる。番号の見せ方だけを変えたときは知らせない
	set := func(src string) string {
		w, err := e.UpdateField(e.ctx, e.admin, e.app, e.orders, filled, Field{Label: "後から", Type: TypeText, Options: FieldOptions{Auto: &Auto{On: autoCreate, Formula: src}}})
		e.ok(err)
		return strings.Join(w, "")
	}
	e.want(set(`"No."&SEQ( FISCALYEAR([納期]) )`), "")
	if w := set(`"No."&SEQ(YEAR([納期]))`); !strings.Contains(w, "範囲が変わりました") {
		t.Fatal(w)
	}
}

func TestAutoFill(t *testing.T) {
	e := setupApp(t)
	other := e.user("b@example.com", "member")
	var ids []string
	for _, x := range []string{"A", "B", "C"} {
		id, err := e.CreateRecord(e.ctx, other, e.app, e.orders, map[string]any{e.title: x})
		e.ok(err)
		ids = append(ids, id)
	}
	// 作成日時を過去にして、作成した順がIDの順と違うようにする
	e.exec(fmt.Sprintf("UPDATE %s SET _created_at = '2020-01-0' || (CASE _id WHEN '%s' THEN 3 WHEN '%s' THEN 1 ELSE 2 END) || 'T12:00:00.000Z'", e.object(e.orders).table(), ids[0], ids[1]))
	e.update(e.orders, ids[0], map[string]any{e.title: "A2"})

	day := e.auto(e.orders, "作成日", TypeDate, Auto{Formula: "TODAY()", Fill: true})
	no := e.auto(e.orders, "番号", TypeText, Auto{Formula: `"R"&SEQ()&USERNAME()`, Fill: true})
	last := e.auto(e.orders, "更新者", TypeUser, Auto{On: autoSave, Fill: true})
	blank := e.auto(e.orders, "空のまま", TypeDate, Auto{Formula: "TODAY()"})
	e.want(e.values(ids[0], day, no, last, blank), "2020-01-03 R3"+other.Name+" "+e.admin.ID+" <nil>")
	e.want(e.values(ids[1], day, no, last), "2020-01-01 R1"+other.Name+" "+other.ID)
	if r := e.get(e.orders, ids[1]); r.Version != 1 {
		t.Fatalf("版が変わった: %+v", r)
	}
	e.want(e.values(e.create(e.orders, map[string]any{e.title: "D"}), no), "R4"+e.admin.Name)

	// 手で入れてある値は変えない。関係のない設定の変更では入れ直さない
	e.update(e.orders, ids[0], map[string]any{e.qty: json.Number("50")})
	set := func(fill bool) {
		e.ok(e.change(e.orders, e.qty, func(f *Field) { f.Options.Auto = &Auto{On: autoCreate, Formula: "SEQ()", Start: 51, Fill: fill} }))
	}
	set(false)
	e.want(e.values(ids[1], e.qty), "<nil>")
	set(true)
	e.want(e.values(ids[0], e.qty)+e.values(ids[1], e.qty)+e.values(ids[2], e.qty), "505152")
	e.exec(fmt.Sprintf("UPDATE %s SET %s = NULL", e.object(e.orders).table(), func() string { f, _ := e.object(e.orders).field(e.qty); return f.col() }()))
	e.ok(e.change(e.orders, e.qty, func(f *Field) { f.Label = "数" }))
	e.want(e.values(ids[1], e.qty), "<nil>")
	e.checkIntegrity()
}

func TestAutoSettings(t *testing.T) {
	e := setupApp(t)
	try := func(typ FieldType, a Auto) error {
		_, err := e.CreateField(e.ctx, e.admin, e.app, e.orders, Field{Label: "自動", Type: typ, Options: FieldOptions{Scale: 2, Auto: &a,
			TargetObjectID: e.customers, Choices: []Choice{{Label: "x"}}}})
		return err
	}
	for _, c := range []struct {
		t    FieldType
		a    Auto
		want string
	}{
		{TypeSelect, Auto{On: autoCreate, Formula: "1"}, "自動で値を入れられません"},
		{TypeRelation, Auto{On: autoCreate, Formula: "1"}, "自動で値を入れられません"},
		{TypeDate, Auto{Formula: "TODAY()"}, "入れるとき"},
		{TypeDate, Auto{On: autoCreate}, "式を入力"},
		{TypeDate, Auto{On: autoCreate, Formula: "SEQ()"}, "結果が日付になる式を入力してください。この式の結果は数値です"},
		{TypeInteger, Auto{On: autoCreate, Formula: `"1"`}, "結果が数値になる式"},
		{TypeInteger, Auto{On: autoCreate, Formula: "SEQ()", Start: -1}, "開始番号"},
		{TypeInteger, Auto{On: autoCreate, Formula: "USERNAME(1)"}, "引数の数"},
	} {
		if err := try(c.t, c.a); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %+v: %v", c.t, c.a, err)
		}
	}
	for _, f := range []Field{{Label: "x", Type: TypeFormula, Options: FieldOptions{Formula: "SEQ()"}},
		{Label: "x", Type: TypeInteger, Options: FieldOptions{Rule: &Rule{Formula: "SEQ()>1"}}}} {
		_, err := e.CreateField(e.ctx, e.admin, e.app, e.orders, f)
		e.says(err, "SEQ は、自動で入れる項目の式でだけ使えます")
	}

	// 入力のための設定は残らない。改行は1行の文字列に入れない。日付と日時は互いにそろえる
	memo := e.field(e.orders, Field{Label: "メモ", Type: TypeLongText})
	x := e.field(e.orders, Field{Label: "写し", Type: TypeText, Required: true, Options: FieldOptions{Default: "a", Rule: &Rule{MinLength: 9}, Auto: &Auto{On: autoCreate, Formula: "[メモ]"}}})
	if f, _ := e.object(e.orders).field(x); f.Required || f.Options.Default != nil || f.Options.Rule != nil {
		t.Fatalf("%+v", f)
	}
	d, dt := e.auto(e.orders, "日", TypeDate, Auto{Formula: "[受付]"}), e.auto(e.orders, "時", TypeDateTime, Auto{Formula: "[納期]"})
	at := time.Date(2026, 4, 1, 9, 0, 0, 0, time.Local).Format(time.RFC3339)
	id := e.create(e.orders, map[string]any{e.title: "A", memo: "a\nb", e.due: "2026-04-01", e.at: at})
	e.want(e.values(id, x, d), "a b 2026-04-01")
	if got, _ := time.Parse(time.RFC3339, fmt.Sprint(e.get(e.orders, id).Values[dt])); got.Local().Format("2006-01-02 15:04") != "2026-04-01 00:00" {
		t.Fatal(got)
	}

	// 使っている項目は消せない。互いに使う式は保存できない
	_, err := e.UpdateField(e.ctx, e.admin, e.app, e.orders, d, Field{Label: "日", Type: TypeDate, Options: FieldOptions{Auto: &Auto{On: autoCreate, Formula: "[時]"}}})
	e.ok(err)
	_, err = e.UpdateField(e.ctx, e.admin, e.app, e.orders, dt, Field{Label: "時", Type: TypeDateTime, Options: FieldOptions{Auto: &Auto{On: autoCreate, Formula: "[日]+1"}}})
	e.says(err, "互いの結果を必要としています")
	e.says(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.due), "使われているため")
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, d))

	// 入力規則の条件から使える
	no := e.auto(e.orders, "番号", TypeInteger, Auto{Formula: "SEQ()"})
	e.ok(e.change(e.orders, e.qty, func(f *Field) { f.Options.Rule = &Rule{Formula: "[数量]<=[番号]"} }))
	e.create(e.orders, map[string]any{e.title: "A", e.qty: json.Number("1")})
	_, err = e.CreateRecord(e.ctx, e.admin, e.app, e.orders, map[string]any{e.title: "A", e.qty: json.Number("3")})
	e.says(err, "条件を満たしていません")
	b := e.branch(e.orders)
	id = b.add(map[string]any{e.title: "A", e.qty: json.Number("2")}) // 下書きでも、入るはずの番号で調べる
	e.ok(b.merge())
	e.want(e.values(id, no), "2")

	// 保存する前に試せる。番号は進まない
	preview := func(in FormulaInput) FormulaPreview {
		in.Auto = &Auto{On: autoSave, Start: in.Auto.Start}
		p, err := e.PreviewFormula(e.ctx, e.admin, e.app, e.orders, in)
		e.ok(err)
		return p
	}
	for range 2 {
		p := preview(FormulaInput{FieldID: no, Formula: "SEQ()", Type: TypeInteger, Auto: &Auto{}})
		if p.Result != TypeInteger || len(p.Samples) != 1 || p.Samples[0].Value != int64(3) {
			t.Fatalf("%+v", p)
		}
	}
	p := preview(FormulaInput{Label: "新番号", Formula: `IF([新番号]="",[件名]&SEQ()&USERNAME(),[新番号])`, Type: TypeText, Auto: &Auto{Start: 7}})
	if len(p.Samples) != 3 || p.Samples[0].Value != "A9"+e.admin.Name || p.Samples[2].Value != "A7"+e.admin.Name {
		t.Fatalf("%+v", p)
	}
}

func TestAutoInDataBranch(t *testing.T) {
	e := setupApp(t)
	no := e.auto(e.orders, "番号", TypeInteger, Auto{Formula: "SEQ()"})
	by := e.auto(e.orders, "起票者", TypeUser, Auto{})
	last := e.auto(e.orders, "更新者", TypeText, Auto{On: autoSave, Formula: "USERNAME()"})
	at := e.auto(e.orders, "更新日時", TypeDateTime, Auto{On: autoSave, Formula: "NOW()"})
	a, b := e.create(e.orders, map[string]any{e.title: "A"}), e.create(e.orders, map[string]any{e.title: "B"})
	member := e.user("b@example.com", "member")
	br := e.branch(e.orders)
	draft := func(title string) string {
		id, err := e.CreateBranchRecord(e.ctx, member, e.app, e.orders, br.id, map[string]any{e.title: title})
		e.ok(err)
		return id
	}
	x, gone, y := draft("X"), draft("消す"), draft("Y")
	e.ok(e.UpdateBranchRecord(e.ctx, member, e.app, e.orders, br.id, a, br.rec(a).Version, map[string]any{e.qty: json.Number("1")}))
	br.del(gone)
	if r := br.rec(x); r.Values[no] != nil || r.Values[by] != nil {
		t.Fatalf("下書きに番号が付いた: %v", r.Values)
	}
	_, err := e.CreateBranchRecord(e.ctx, member, e.app, e.orders, br.id, map[string]any{e.title: "Z", no: json.Number("1")})
	e.says(err, "自動で値が入る項目には入力できません")
	_, err = e.BulkEditBranch(e.ctx, e.admin, e.app, e.orders, br.id, BulkEdit{FieldID: no, Op: "set", Value: json.Number("1")})
	e.says(err, "自動で値が入る項目は変更できません")

	// 下書きの間に本番で番号が進み、更新日時も変わる。どちらも競合にならない
	c := e.create(e.orders, map[string]any{e.title: "C"})
	e.update(e.orders, a, map[string]any{e.title: "A2"})
	if d := br.diff(); d.Conflicts+d.Problems != 0 {
		t.Fatalf("%s", jsonOf(d))
	}
	e.ok(br.merge())
	e.want(e.values(c, no)+e.values(x, no)+e.values(y, no), "345")
	e.want(e.values(x, by, last), member.ID+" "+member.Name)
	e.want(e.values(a, no, by, last, e.title, e.qty), "1 "+e.admin.ID+" "+member.Name+" A2 1")
	e.want(e.values(b, last), e.admin.Name)
	if r := e.get(e.orders, x); r.Values[at] != r.CreatedAt {
		t.Fatalf("%v %v", r.Values[at], r.CreatedAt)
	}
	e.want(e.values(e.create(e.orders, map[string]any{e.title: "D"}), no), "6")
	for _, en := range br.diff().Entries { // 完了したブランチでは、入った番号も見せる
		if en.RecordID == x && !slices.ContainsFunc(en.Cells, func(c DiffCell) bool { return c.FieldID == no && c.Branch == int64(4) }) {
			t.Fatalf("%+v", en.Cells)
		}
	}

	// ブランチで変えている項目は、自動にできない
	br = e.branch(e.orders)
	br.edit(a, map[string]any{e.qty: json.Number("5")})
	auto := func(f *Field) { f.Options.Auto = &Auto{On: autoCreate, Formula: "SEQ()"} }
	e.says(e.change(e.orders, e.qty, auto), "変更中です")

	// 重複禁止の番号が本番の値と重なるなら、反映する前に知らせる
	key := e.field(e.orders, Field{Label: "旧番号", Type: TypeInteger, Unique: true})
	e.update(e.orders, b, map[string]any{key: json.Number("2")})
	e.ok(e.change(e.orders, key, auto))
	br.add(map[string]any{e.title: "一"})
	e.ok(func() error {
		if d := br.diff(); d.Problems != 0 {
			return fmt.Errorf("%s", jsonOf(d))
		}
		return nil
	}())
	br.add(map[string]any{e.title: "二"})
	if d := br.diff(); d.Problems != 1 || !strings.Contains(jsonOf(d), "既に登録されています") {
		t.Fatalf("%s", jsonOf(d))
	}
	e.code(br.merge(), CodeConflict)

	// 同じブランチの中で重なる場合も同じ
	same := e.field(e.customers, Field{Label: "区分", Type: TypeText, Unique: true, Options: FieldOptions{Auto: &Auto{On: autoCreate, Formula: `IF([VIP],"特","")`}}})
	bc := e.branch(e.customers)
	bc.add(map[string]any{e.name: "甲", e.vip: true})
	bc.add(map[string]any{e.name: "乙", e.vip: true})
	bc.add(map[string]any{e.name: "丙"}) // 空は重複とみなさない
	if d := bc.diff(); d.Problems != 1 || !strings.Contains(jsonOf(d), same) {
		t.Fatalf("%s", jsonOf(d))
	}
	e.checkIntegrity()
}

func TestAutoAccess(t *testing.T) {
	e := setupApp(t)
	role := e.role("営業", ActionRecordRead, ActionRecordWrite, ActionBranchWrite, ActionBranchMerge)
	m := e.user("b@example.com", role)
	secret := e.auto(e.orders, "内部番号", TypeInteger, Auto{Formula: "SEQ()"})
	copied := e.auto(e.orders, "金額の控え", TypeText, Auto{Formula: "[金額]"})
	shown := e.auto(e.orders, "公開番号", TypeInteger, Auto{Formula: "SEQ()"})
	e.access(e.orders, AccessRule{FieldID: secret}, AccessRule{FieldID: e.amount}, AccessRule{FieldID: shown, Grants: map[string]string{role: "read"}})
	m = e.login("b@example.com")

	id, err := e.CreateRecord(e.ctx, m, e.app, e.orders, map[string]any{e.title: "A"}) // 見えない項目にも値は入る
	e.ok(err)
	e.want(e.values(id, secret, shown), "1 1")
	p, err := e.GetRecord(e.ctx, m, e.app, e.orders, id)
	e.ok(err)
	if v := p.Records[0].Values; v[shown] != int64(1) || len(v) != len(e.get(e.orders, id).Values)-3 {
		t.Fatalf("%v", v)
	}
	sc, err := e.Schema(e.ctx, m, e.app)
	e.ok(err)
	if s := jsonOf(sc); strings.Contains(s, secret) || strings.Contains(s, copied) || strings.Contains(s, e.amount) {
		t.Fatal("見えない項目から決まる値の項目が見える")
	}
	// 自動で入るだけの見えない項目は、承認の妨げにならない。中身も見せない
	br := e.branch(e.orders)
	x, err := e.CreateBranchRecord(e.ctx, m, e.app, e.orders, br.id, map[string]any{e.title: "B"})
	e.ok(err)
	e.ok(br.status(statusInReview))
	d, err := e.BranchDiff(e.ctx, m, e.app, e.orders, br.id, 0, 0)
	e.ok(err)
	e.ok(e.MergeBranch(e.ctx, m, e.app, e.orders, br.id, d.Branch.Version))
	e.want(e.values(x, secret, shown), "2 2")
	d, err = e.BranchDiff(e.ctx, m, e.app, e.orders, br.id, 0, 0)
	e.ok(err)
	if d.Hidden != 0 || strings.Contains(jsonOf(d), secret) || !strings.Contains(jsonOf(d), shown) {
		t.Fatalf("%s", jsonOf(d))
	}
}

func TestAutoInDevBranch(t *testing.T) {
	e := setupApp(t)
	a := e.create(e.orders, map[string]any{e.title: "A", e.qty: json.Number("8")})
	b := e.create(e.orders, map[string]any{e.title: "B"})
	d := e.dev(true)
	no := d.auto(e.orders, "番号", TypeInteger, Auto{Formula: "SEQ()", Fill: true})
	d.ok(d.change(e.orders, e.qty, func(f *Field) { f.Options.Auto = &Auto{On: autoCreate, Formula: "SEQ()*10", Fill: true} }))
	d.create(e.orders, map[string]any{e.title: "試し"})
	c := e.create(e.orders, map[string]any{e.title: "C"}) // 本番で後から作ったレコード
	text := jsonOf(d.diff())
	for _, want := range []string{"作成時に = SEQ()", "既存の3件に、自動で値を入れます", "作成時に = SEQ()*10", "値が空の既存の2件に", "開始番号を確認"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q がない: %s", want, text)
		}
	}
	e.ok(d.merge())
	e.want(e.values(a, no, e.qty)+" "+e.values(b, no, e.qty)+" "+e.values(c, no, e.qty), "1 8 2 10 3 20")
	e.want(e.values(e.create(e.orders, map[string]any{e.title: "D"}), no, e.qty), "4 30") // 開発ブランチで使った番号は関係しない
	e.checkIntegrity()

	// 型を変えても番号は続く
	d = e.dev(true)
	d.ok(d.change(e.orders, no, func(f *Field) { f.Type, f.Options.Auto.Formula = TypeText, `"R"&SEQ()` }))
	e.want(d.values(d.create(e.orders, map[string]any{e.title: "E"}), no), "R5")
	e.ok(d.merge())
	e.want(e.values(a, no)+" "+e.values(e.create(e.orders, map[string]any{e.title: "E"}), no), "1 R5")

	// 別々に加えた変更で互いに使い合うようになったら、反映できない
	x, y := e.auto(e.orders, "甲", TypeInteger, Auto{Formula: "1"}), e.auto(e.orders, "乙", TypeInteger, Auto{Formula: "1"})
	d = e.dev(false)
	d.ok(d.change(e.orders, x, func(f *Field) { f.Options.Auto.Formula = "[乙]" }))
	e.ok(e.change(e.orders, y, func(f *Field) { f.Options.Auto.Formula = "[甲]" }))
	if got := d.diff(); got.Blocked != 1 || !strings.Contains(jsonOf(got), "互いの結果") {
		t.Fatalf("%s", jsonOf(got))
	}
}

func (e *env) exec(q string) {
	e.Helper()
	db, err := e.Service.app(e.app)
	e.ok(err)
	e.ok(db.Write(e.ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }))
}

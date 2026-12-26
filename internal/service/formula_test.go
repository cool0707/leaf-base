package service

import (
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFormatVectors(t *testing.T) {
	b, err := os.ReadFile("testdata/formats.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct{ Number, Time [][3]string }
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Number {
		r, _ := new(big.Rat).SetString(c[0])
		if got := formatNumber(r, c[1]); got != c[2] {
			t.Errorf("%s を %q で: got %q want %q", c[0], c[1], got, c[2])
		}
	}
	for _, c := range v.Time {
		at, err := time.Parse("2006-01-02T15:04:05", c[0])
		if err != nil {
			t.Fatal(err)
		}
		if got := formatTime(at, c[1]); got != c[2] {
			t.Errorf("%s を %q で: got %q want %q", c[0], c[1], got, c[2])
		}
	}
}

var jst = time.FixedZone("JST", 9*3600)

func formulaObject() (*Object, map[string]any) {
	choice := []Choice{{ID: "c1", Label: "未着手"}, {ID: "c2", Label: "完了"}}
	o, raw := &Object{}, map[string]any{}
	for _, x := range []struct {
		label string
		t     FieldType
		scale int
		raw   any
	}{
		{"単価", TypeDecimal, 2, int64(10050)}, {"数量", TypeInteger, 0, int64(3)}, {"空数", TypeInteger, 0, nil}, {"姓", TypeText, 0, "山田"}, {"名", TypeText, 0, "太郎"},
		{"空文字", TypeText, 0, nil}, {"済", TypeBoolean, 0, int64(1)}, {"未", TypeBoolean, 0, nil}, {"開始", TypeDate, 0, "2024-01-31"}, {"終了", TypeDate, 0, "2026-12-24"},
		{"空日", TypeDate, 0, nil}, {"受付", TypeDateTime, 0, "2026-12-23T16:30:00.000Z"}, {"状態", TypeSelect, 0, "c2"}, {"タグ", TypeMultiSelect, 0, `["c1","c2"]`},
		{"担当", TypeUser, 0, nil}, {"税込 [円]", TypeInteger, 0, int64(110)}, {"重複", TypeText, 0, nil}, {"重複", TypeText, 0, nil},
	} {
		f := Field{ID: fmt.Sprintf("f%d", len(o.Fields)), Label: x.label, Type: x.t, Options: FieldOptions{Scale: x.scale}, physical: fmt.Sprintf("p%d", len(o.Fields))}
		if x.t == TypeSelect || x.t == TypeMultiSelect {
			f.Options.Choices = choice
		}
		o.Fields = append(o.Fields, f)
		raw[f.ID] = x.raw
	}
	return o, raw
}

func TestFormulaEval(t *testing.T) {
	o, raw := formulaObject()
	now := time.Date(2026, 12, 24, 1, 30, 0, 0, jst) // UTC ではまだ前日
	for src, want := range map[string]any{
		"1+2*3": "7.00", "(1+2)*3": "9.00", "2^3^2": "64.00", "-2^2": "4.00", "10%": "0.10", "=0.1+0.2": "0.30", "7/3": "2.33", "2^-1": "0.50", "1.005": "1.01", "-1.005": "-1.01",
		"単価*数量": "301.50", "[単価] * [数量]": "301.50", "単価＊数量＋１": "302.50", "単価×数量÷2": "150.75", "[税込 [円]]]*2": "220.00", "{f0}": "100.50",
		"空数": nil, "空数+1": "1.00", "空数*数量": "0.00", "1/空数": nil, "1/0": nil, "IFERROR(1/0,9)": "9.00", "10^30": nil, "2^9999999": nil, "IFERROR(2^9999999,1)": "1.00",
		`姓&" "&名`: "山田 太郎", `姓&空文字`: "山田", `空文字&""`: nil, `"a""b"`: `a"b`, `“全角”&"！"`: "全角！", `単価&"円"`: "100.5円", `終了&""`: "2026-12-24", `受付&""`: "2026/12/24 01:30", `済&""`: "はい",
		"数量=3": int64(1), "数量<>3": int64(0), "数量>=3": int64(1), "数量≧4": int64(0), "空数=0": int64(1), `空数=""`: int64(1), `数量<>""`: int64(1), `空文字=""`: int64(1), `ISBLANK(空日)`: int64(1), `ISBLANK(0)`: int64(0),
		`状態="完了"`: int64(1), `IF(状態="完了","済み","まだ")`: "済み", `IF(数量>5,1)`: nil, `IF(数量>1,"",1)`: nil, `IF(済,終了,"")`: "2026-12-24", `タグ`: "未着手、完了", `CONTAINS(タグ,"完了")`: int64(1),
		`IF(済,終了,受付)`:            "2026-12-23T15:00:00.000Z",
		`IFS(数量>5,"大",数量>2,"中")`: "中", `IFS(数量>5,"大")`: nil, `SWITCH(状態,"未着手",0,"完了",100)`: "100.00", `SWITCH(状態,"x",0,50)`: "50.00",
		"AND(済,数量>1)": int64(1), "AND(済,未)": int64(0), "OR(未,済)": int64(1), "NOT(未)": int64(1), "TRUE": int64(1), "空日>終了": nil, "IF(空日>終了,1,2)": "2.00", "AND(空日>終了,FALSE)": int64(0),
		"SUM(単価,数量,空数)": "103.50", "AVERAGE(1,2,空数)": "1.50", "AVERAGE(空数)": nil, "MIN(3,数量,1)": "1.00", "MAX(空数,-5)": "-5.00", "MAX(開始,終了)": "2026-12-24", "MIN(空数)": nil,
		"ROUND(2.5)": "3.00", "ROUND(-2.5,0)": "-3.00", "ROUND(1234.567,-2)": "1200.00", "ROUNDUP(1.01)": "2.00", "ROUNDUP(-1.01)": "-2.00", "ROUNDDOWN(-1.99)": "-1.00", "INT(-1.5)": "-2.00", "ABS(-3)": "3.00", "MOD(-7,3)": "2.00", "MOD(7,-3)": "-2.00", "MOD(1,0)": nil,
		`LEFT("あいう")`: "あ", `LEFT("あいう",2)`: "あい", `RIGHT("あいう",9)`: "あいう", `RIGHT("あいう",2)`: "いう", `MID("あいうえ",2,2)`: "いう", `LEFT("a",-1)`: nil, `LEN("あ😀")`: "2.00", `TRIM("  a ")`: "a", `UPPER("ab")`: "AB", `lower("AB")`: "ab",
		`SUBSTITUTE("a-b-c","-","/")`: "a/b/c", `FIND("い","あい")`: "2.00", `FIND("x","あい")`: nil, `LEFT("ab-cd",FIND("-","ab-cd")-1)`: "ab", `CONCAT(姓,1,空数)`: "山田1", `VALUE("1,234.5")`: "1234.50", `VALUE("abc")`: nil, `VALUE("1e9")`: nil, `VALUE("1/3")`: nil,
		`TEXT(単価*1000,"#,##0")`: "100,500", `TEXT(終了,"yyyy年m月")`: "2026年12月", `TEXT(受付,"d日 h:mm")`: "24日 1:30", `TEXT(空日,"yyyy")`: nil,
		"TODAY()": "2026-12-24", "NOW()": "2026-12-23T16:30:00.000Z", "終了-開始": "1058.00", "終了-TODAY()": "0.00", "終了+7": "2026-12-31", "7+終了": "2026-12-31", "終了-24": "2026-11-30", "受付+0.5": "2026-12-24T04:30:00.000Z", "NOW()-受付": "0.00", "受付-終了": "0.06",
		"空日+1": nil, "終了-空日": nil, "終了+空数": "2026-12-24", "終了+1000000000": nil, "終了+9999999": nil,
		"DATE(2024,2,30)": "2024-03-01", "DATE(2026,13,1)": "2027-01-01", "DATE(0,1,1)": nil, "YEAR(終了)": "2026.00", "MONTH(受付)": "12.00", "DAY(受付)": "24.00", "WEEKDAY(終了)": "5.00", "HOUR(受付)": "1.00", "MINUTE(受付)": "30.00",
		"FISCALYEAR(開始)": "2023.00", "FISCALYEAR(DATE(2026,4,1))": "2026.00", "FISCALYEAR(DATE(2026,3,31))": "2025.00", "FISCALYEAR(終了,1)": "2026.00", "FISCALYEAR(DATE(2026,9,30),10)": "2025.00", "FISCALYEAR(終了,13)": nil, "FISCALYEAR(空日)": nil,
		"EDATE(開始,1)": "2024-02-29", "EDATE(開始,-2)": "2023-11-30", "EOMONTH(開始,0)": "2024-01-31", "EOMONTH(開始,1)": "2024-02-29",
		`DATEDIF(開始,終了,"Y")`: "2.00", `DATEDIF(開始,終了,"M")`: "34.00", `DATEDIF(開始,終了,"D")`: "1058.00", `DATEDIF(開始,終了,"YM")`: "10.00", `DATEDIF(開始,終了,"MD")`: "24.00", `DATEDIF(終了,開始,"D")`: nil,
	} {
		norm, err := normalizeFormula(o, src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		p, err := o.compileSource("", norm)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		f := Field{Type: TypeFormula, Options: FieldOptions{Scale: 2, Result: p.resultType(2)}}
		got := p.result(now, 2, func(i int) any { return raw[p.fields[i].ID] })
		if f.Options.Result == TypeDecimal && got != nil {
			got = f.decode(got)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %#v want %#v", src, got, want)
		}
		if again, err := normalizeFormula(o, showFormula(norm, o.label)); err != nil || again != norm {
			t.Errorf("%s: 項目名に直して戻すと %q が %q になる (%v)", src, norm, again, err)
		}
	}
}

func TestFormulaErrors(t *testing.T) {
	o, _ := formulaObject()
	for src, want := range map[string]string{
		"": "式を入力", "1+": "途中で終わって", "(1": "閉じる )", "1 2": "演算子か ,", "SUM(1": "閉じる )", "SUM(1 2)": "閉じる )", "FOO(1)": "FOO という関数", "ないもの+1": "「ないもの」という項目", "重複": "複数あります",
		"担当": "式に使えません", "姓+1": "文字列は +", "姓>1": "比べられません", `IF(1,2,3)`: "真偽値が必要", `IF(済,1,"a")`: "異なります", "SUM(姓)": "数値が必要", "済>未": "真偽値の大小", "TODAY(1)": "引数の数", `"abc`: `閉じる "`, "[単価": "閉じる ]",
		"1;2": "使えない文字", "{zzz}": "項目がありません", "HOUR(終了)": "日時が必要", "終了+終了": "計算できません", "3個": "[ ] で囲んで", ")": "位置が正しくありません", strings.Repeat("1+", 1000) + "1": "2000文字以内",
		"IFS(済)": "引数の数", "IFS(済,1,未)": "組で指定", "1 = 2 = 3": "比べられません",
	} {
		norm, err := normalizeFormula(o, src)
		if err == nil {
			_, err = o.compileSource("", norm)
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40s: got %v want %q", src, err, want)
		}
	}
}

func FuzzFormula(f *testing.F) {
	o, raw := formulaObject()
	for _, s := range []string{"単価*数量", `IF(済,"a",TEXT(終了,"yyyy"))`, "“", "[a]]", "{f0}", "1.2.3", "2^3%"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		norm, err := normalizeFormula(o, src)
		if err != nil {
			return
		}
		if p, err := o.compileSource("", norm); err == nil {
			p.result(time.Now(), 2, func(i int) any { return raw[p.fields[i].ID] })
		}
	})
}

func (e *env) formula(obj, label, src string, scale int) string {
	e.Helper()
	return e.field(obj, Field{Label: label, Type: TypeFormula, Options: FieldOptions{Formula: src, Scale: scale}})
}

func (e *env) titles(q RecordQuery) (out []string) {
	e.Helper()
	p, err := e.ListRecords(e.ctx, e.admin, e.app, e.orders, q)
	e.ok(err)
	if p.Total != len(p.Records) {
		e.Fatalf("件数 %d と行数 %d が違う", p.Total, len(p.Records))
	}
	for _, r := range p.Records {
		out = append(out, r.Title)
	}
	return
}

func (e *env) says(err error, want string) {
	e.Helper()
	text := ""
	if err != nil {
		text = err.Error()
		if x, ok := err.(*Error); ok {
			for _, f := range x.Fields {
				text += " / " + f
			}
		}
	}
	if !strings.Contains(text, want) {
		e.Fatalf("got %q want %q", text, want)
	}
}

func TestFormulaField(t *testing.T) {
	e := setupApp(t)
	total := e.formula(e.orders, "小計", "=[金額]*数量", 0)
	taxed := e.formula(e.orders, "税込", "ROUNDDOWN([小計]*1.1)", 0)
	label := e.formula(e.orders, "表示", `[件名]&"/"&IF([状態]="完了","済","")`, 0)
	a := e.create(e.orders, map[string]any{e.title: "A", e.amount: "100.50", e.qty: json.Number("3"), e.status: e.choices["完了"]})
	e.create(e.orders, map[string]any{e.title: "B", e.amount: "10", e.qty: json.Number("1")})
	e.create(e.orders, map[string]any{e.title: "C", e.amount: "20", e.qty: json.Number("50")})

	r := e.get(e.orders, a)
	if r.Values[total] != int64(302) || r.Values[taxed] != int64(332) || r.Values[label] != "A/済" {
		t.Fatalf("%v", r.Values)
	}
	check := func(want []string, q RecordQuery) {
		t.Helper()
		if got := e.titles(q); !slices.Equal(got, want) {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	check([]string{"C", "A", "B"}, RecordQuery{Sort: []Sort{{Field: taxed, Desc: true}}})
	check([]string{"C", "A"}, RecordQuery{Filters: []Filter{{Field: total, Op: "gte", Value: json.Number("302")}}})
	check([]string{"A"}, RecordQuery{Filters: []Filter{{Field: label, Op: "contains", Value: "済"}}})
	check([]string{"B"}, RecordQuery{Search: "B/"})

	// 入力はできず、履歴にも残らない
	_, err := e.CreateRecord(e.ctx, e.admin, e.app, e.orders, map[string]any{e.title: "X", total: json.Number("1")})
	e.says(err, "数式の項目には入力できません")
	h, err := e.History(e.ctx, e.admin, e.app, e.orders, a)
	e.ok(err)
	if strings.Contains(string(h[0].Changes), total) {
		t.Fatalf("%s", h[0].Changes)
	}

	// データブランチでは、ブランチの値から計算する
	b, err := e.CreateBranch(e.ctx, e.admin, e.app, e.orders, "改定")
	e.ok(err)
	e.ok(e.UpdateBranchRecord(e.ctx, e.admin, e.app, e.orders, b, a, 0, map[string]any{e.qty: json.Number("100")}))
	_, err = e.CreateBranchRecord(e.ctx, e.admin, e.app, e.orders, b, map[string]any{e.title: "D", e.amount: "1", e.qty: json.Number("2")})
	e.ok(err)
	check([]string{"A", "C", "B", "D"}, RecordQuery{BranchID: b, Sort: []Sort{{Field: total, Desc: true}}})
	_, err = e.BulkEditBranch(e.ctx, e.admin, e.app, e.orders, b, BulkEdit{FieldID: total, Op: "set", Value: json.Number("1")})
	e.says(err, "数式の項目は変更できません")
	n, err := e.BulkEditBranch(e.ctx, e.admin, e.app, e.orders, b, BulkEdit{Filters: []Filter{{Field: total, Op: "gt", Value: json.Number("5000")}}, FieldID: e.qty, Op: "add", Value: json.Number("-1")})
	e.ok(err)
	if n != 1 {
		t.Fatalf("%d件", n)
	}
	d, err := e.BranchDiff(e.ctx, e.admin, e.app, e.orders, b, 0, 0)
	e.ok(err)
	if d.Total != 2 || d.Problems+d.Conflicts != 0 {
		t.Fatalf("%+v", d)
	}
	e.ok(e.SetBranchStatus(e.ctx, e.admin, e.app, e.orders, b, statusInReview, d.Branch.Version))
	e.ok(e.MergeBranch(e.ctx, e.admin, e.app, e.orders, b, d.Branch.Version+1))
	if r = e.get(e.orders, a); r.Values[total] != int64(9950) {
		t.Fatalf("%v", r.Values)
	}

	// 使われている項目は消せず、名前は変えられる
	e.says(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.amount), "「小計」の式か入力規則で使われている")
	e.says(e.DeleteField(e.ctx, e.admin, e.app, e.orders, total), "「税込」の式か入力規則")
	upd := func(id string, f Field) error {
		_, err := e.UpdateField(e.ctx, e.admin, e.app, e.orders, id, f)
		return err
	}
	e.ok(upd(e.amount, Field{Label: "単価", Type: TypeDecimal, Options: FieldOptions{Scale: 2}}))
	e.says(upd(total, Field{Label: "小計", Type: TypeFormula, Options: FieldOptions{Formula: "[税込]+1"}}), "自分自身")
	e.says(upd(total, Field{Label: "小計", Type: TypeFormula, Options: FieldOptions{Formula: "[小計]+1"}}), "自分自身")
	e.says(upd(total, Field{Label: "小計", Type: TypeFormula, Options: FieldOptions{Formula: "[件名]"}}), "「税込」の式が成り立たなくなります")
	e.says(upd(total, Field{Label: "小計", Type: TypeInteger}), "開発ブランチ")
	if r = e.get(e.orders, a); r.Values[total] != int64(9950) {
		t.Fatalf("%v", r.Values)
	}

	warnings, err := e.UpdateField(e.ctx, e.admin, e.app, e.orders, e.status, Field{Label: "状態", Type: TypeSelect,
		Options: FieldOptions{Choices: []Choice{{ID: e.choices["未着手"], Label: "未"}, {ID: e.choices["完了"], Label: "済"}}}})
	e.ok(err)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "「完了」の名前は「表示」の式") {
		t.Fatalf("%v", warnings)
	}

	// 結果の型が変わると、合わなくなったビューの条件は取り除く
	view, err := e.SaveView(e.ctx, e.admin, e.app, e.orders, "", "大口", ViewConfig{Columns: []string{taxed}, Filters: []Filter{{Field: taxed, Op: "gt", Value: json.Number("5")}}, Sort: []Sort{}})
	e.ok(err)
	e.ok(upd(taxed, Field{Label: "税込", Type: TypeFormula, Options: FieldOptions{Formula: `[小計]&"円"`}}))
	sc, err := e.Schema(e.ctx, e.admin, e.app)
	e.ok(err)
	o, _ := sc.object(e.orders)
	if v := find(o.Views, view, viewID); len(v.Config.Filters) != 0 || len(v.Config.Columns) != 1 {
		t.Fatalf("%+v", v)
	}
	if f, _ := o.field(taxed); f.Options.Result != TypeText {
		t.Fatalf("%+v", f)
	}
	p, err := e.PreviewFormula(e.ctx, e.admin, e.app, e.orders, FormulaInput{Formula: "[単価]/数量", Scale: 3})
	e.ok(err)
	if p.Result != TypeDecimal || len(p.Samples) != 4 || p.Samples[3] != (FormulaSample{"A", "1.015"}) {
		t.Fatalf("%+v", p)
	}
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, taxed))
}

func TestDefaultsAndRules(t *testing.T) {
	e := setupApp(t)
	upd := func(id string, f Field) ([]string, error) {
		return e.UpdateField(e.ctx, e.admin, e.app, e.orders, id, f)
	}
	old := e.create(e.orders, map[string]any{e.title: "既存", e.qty: json.Number("500")})

	warnings, err := upd(e.qty, Field{Label: "数量", Type: TypeInteger, Options: FieldOptions{Default: json.Number("1"), Format: `#,##0"個"`, Rule: &Rule{Min: json.Number("1"), Max: json.Number("100")}}})
	e.ok(err)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "既存の1件") {
		t.Fatalf("%v", warnings)
	}
	choices := []Choice{{Label: "未着手", ID: e.choices["未着手"]}, {Label: "完了", ID: e.choices["完了"]}, {Label: "保留"}}
	_, err = upd(e.status, Field{Label: "状態", Type: TypeSelect, Options: FieldOptions{Choices: choices, Default: "保留"}})
	e.ok(err)
	_, err = upd(e.due, Field{Label: "納期", Type: TypeDate, Options: FieldOptions{Default: "@today", Rule: &Rule{Formula: "[納期]>=[着手日]", Message: "着手日より後にしてください"}}})
	e.says(err, "「着手日」という項目はありません")
	start := e.field(e.orders, Field{Label: "着手日", Type: TypeDate})
	_, err = upd(e.due, Field{Label: "納期", Type: TypeDate, Options: FieldOptions{Default: "@today", Rule: &Rule{Formula: "[納期]>=[着手日]", Message: "着手日より後にしてください"}}})
	e.ok(err)
	_, err = upd(e.owner, Field{Label: "担当", Type: TypeUser, Options: FieldOptions{Default: "@me"}})
	e.ok(err)
	_, err = upd(e.at, Field{Label: "受付", Type: TypeDateTime, Options: FieldOptions{Default: "@now"}})
	e.ok(err)
	code := e.field(e.orders, Field{Label: "コード", Type: TypeText, Options: FieldOptions{Rule: &Rule{MinLength: 3, MaxLength: 5, Pattern: "[A-Z]+|[0-9]+"}}})

	id := e.create(e.orders, map[string]any{e.title: "新規"})
	r := e.get(e.orders, id)
	if r.Values[e.qty] != int64(1) || r.Values[e.due] != time.Now().Format(time.DateOnly) || r.Values[e.owner] != e.admin.ID || r.Values[e.at] == nil || r.Values[e.status] == nil {
		t.Fatalf("初期値が入るはず: %v", r.Values)
	}
	blank := e.create(e.orders, map[string]any{e.title: "空", e.qty: nil, e.status: nil})
	if r := e.get(e.orders, blank); r.Values[e.qty] != nil || r.Values[e.status] != nil {
		t.Fatalf("空と指定した項目には初期値を入れない: %v", r.Values)
	}

	set := func(id string, v map[string]any) error {
		return e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, e.get(e.orders, id).Version, v)
	}
	e.says(set(id, map[string]any{e.qty: json.Number("0")}), "1 以上の値")
	e.says(set(id, map[string]any{e.qty: json.Number("101")}), "100 以下の値")
	e.says(set(id, map[string]any{code: "AB"}), "3文字以上")
	e.says(set(id, map[string]any{code: "ABCDEF"}), "5文字以内")
	e.says(set(id, map[string]any{code: "AB12"}), "形式が正しくありません")
	e.ok(set(id, map[string]any{code: "ABC", e.qty: json.Number("100")}))
	e.says(set(id, map[string]any{start: "2999-01-01"}), "着手日より後")
	e.ok(set(id, map[string]any{start: "2999-01-01", e.due: "2999-01-01"}))
	e.says(set(id, map[string]any{e.due: "2998-01-01"}), "着手日より後")
	e.ok(set(id, map[string]any{e.due: nil}))
	e.ok(set(old, map[string]any{e.title: "規則に合わない項目を触らなければ保存できる"}))
	_, err = e.CreateRecord(e.ctx, e.admin, e.app, e.orders, map[string]any{e.title: "x", start: "2999-01-01", e.due: "2000-01-01"})
	e.says(err, "着手日より後")

	// データブランチ
	b, err := e.CreateBranch(e.ctx, e.admin, e.app, e.orders, "B")
	e.ok(err)
	nid, err := e.CreateBranchRecord(e.ctx, e.admin, e.app, e.orders, b, map[string]any{e.title: "枝"})
	e.ok(err)
	p, err := e.GetBranchRecord(e.ctx, e.admin, e.app, e.orders, b, nid)
	e.ok(err)
	if p.Records[0].Values[e.qty] != int64(1) {
		t.Fatalf("%+v", p.Records[0])
	}
	e.says(e.UpdateBranchRecord(e.ctx, e.admin, e.app, e.orders, b, nid, p.Records[0].Version, map[string]any{start: "2999-01-01"}), "着手日より後")
	_, err = e.BulkEditBranch(e.ctx, e.admin, e.app, e.orders, b, BulkEdit{FieldID: e.qty, Op: "add", Value: json.Number("1")})
	e.says(err, "100 以下") // 既存の 500 と新規の 100
	_, err = e.BulkEditBranch(e.ctx, e.admin, e.app, e.orders, b, BulkEdit{FieldID: start, Op: "set", Value: "2999-06-01"})
	e.says(err, "着手日より後")
	one := []Filter{{Field: e.title, Op: "eq", Value: "枝"}}
	_, err = e.BulkEditBranch(e.ctx, e.admin, e.app, e.orders, b, BulkEdit{Filters: one, FieldID: e.qty, Op: "add", Value: json.Number("49")})
	e.ok(err)
	// ブランチの作成後に規則を厳しくすると、反映できない変更として見つける
	_, err = upd(e.qty, Field{Label: "数量", Type: TypeInteger, Options: FieldOptions{Rule: &Rule{Max: json.Number("10")}}})
	e.ok(err)
	d, err := e.BranchDiff(e.ctx, e.admin, e.app, e.orders, b, 0, 0)
	e.ok(err)
	if d.Problems != 1 {
		t.Fatalf("%+v", d)
	}

	for want, f := range map[string]Field{
		"初期値が正しくありません":     {Type: TypeInteger, Options: FieldOptions{Default: "abc"}},
		"初期値が入力規則に合っていません": {Type: TypeInteger, Options: FieldOptions{Default: json.Number("5"), Rule: &Rule{Max: json.Number("3")}}},
		"最小値が最大値を超えて":      {Type: TypeDecimal, Options: FieldOptions{Scale: 1, Rule: &Rule{Min: "2.5", Max: "2.4"}}},
		"正規表現":             {Type: TypeText, Options: FieldOptions{Rule: &Rule{Pattern: "("}}},
		"成り立つかどうか":         {Type: TypeText, Options: FieldOptions{Rule: &Rule{Formula: "1+1"}}},
		"重複禁止の項目には":        {Type: TypeText, Unique: true, Options: FieldOptions{Default: "a"}},
		"文字数の範囲":           {Type: TypeText, Options: FieldOptions{Rule: &Rule{MinLength: 3, MaxLength: 2}}},
		"表示形式は":            {Type: TypeText, Options: FieldOptions{Format: strings.Repeat("0", 101)}},
		"この型のフィールドは重複禁止":   {Type: TypeFormula, Unique: true, Options: FieldOptions{Formula: "1"}},
		"小数桁数は0〜8":         {Type: TypeFormula, Options: FieldOptions{Formula: "1", Scale: 9}},
		"項目「担当」は式に使えません":   {Type: TypeFormula, Options: FieldOptions{Formula: "[担当]"}},
	} {
		f.Label = "x"
		_, err := e.CreateField(e.ctx, e.admin, e.app, e.orders, f)
		e.says(err, want)
	}
	self := e.field(e.orders, Field{Label: "点数", Type: TypeInteger, Options: FieldOptions{Rule: &Rule{Formula: "MOD([点数],5)=0"}}})
	e.says(set(id, map[string]any{self: json.Number("7")}), "MOD([点数],5)=0")
	e.ok(set(id, map[string]any{self: json.Number("10")}))
}

// 構造のブランチで変えた式や規則を、本番に反映する。
func TestFormulaInDevBranch(t *testing.T) {
	e := setupApp(t)
	total := e.formula(e.orders, "小計", "[金額]*[数量]", 0)
	id := e.create(e.orders, map[string]any{e.title: "A", e.amount: "10", e.qty: json.Number("3")})
	b, err := e.CreateDevBranch(e.ctx, e.admin, e.app, "改修", true)
	e.ok(err)
	main := e.app
	inBranch := func(fn func()) { e.app = main + "@" + b; fn(); e.app = main }
	var tax string
	inBranch(func() {
		_, err := e.UpdateField(e.ctx, e.admin, e.app, e.orders, total, Field{Label: "小計", Type: TypeFormula, Options: FieldOptions{Formula: "[金額]*[数量]*2", Format: "#,##0"}})
		e.ok(err)
		tax = e.formula(e.orders, "税", "[小計]*10%", 1)
		_, err = e.UpdateField(e.ctx, e.admin, e.app, e.orders, e.qty, Field{Label: "数量", Type: TypeInteger, Options: FieldOptions{Default: json.Number("2"), Rule: &Rule{Max: json.Number("2")}}})
		e.ok(err)
		// 使っている項目の型を変えると、式が成り立たなくなるので止める
		_, err = e.UpdateField(e.ctx, e.admin, e.app, e.orders, e.amount, Field{Label: "金額", Type: TypeText})
		e.says(err, "「小計」の式が成り立たなくなります")
	})
	d, err := e.DevBranchDiff(e.ctx, e.admin, main, b, nil)
	e.ok(err)
	text := jsonOf(d)
	for _, want := range []string{"[金額]*[数量]*2", "[小計]*10%", "表示形式", "2 以下", "初期値", "既存の1件が入力規則"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q がない: %s", want, text)
		}
	}
	e.ok(e.MergeDevBranch(e.ctx, e.admin, main, b, d.Fingerprint, nil))
	if r := e.get(e.orders, id); r.Values[total] != int64(60) || r.Values[tax] != "6.0" {
		t.Fatalf("%v", r.Values)
	}
	// 本番で消した項目を使う式は反映できない
	b, err = e.CreateDevBranch(e.ctx, e.admin, main, "改修2", false)
	e.ok(err)
	inBranch(func() { e.formula(e.orders, "期限切れ", "[納期]<TODAY()", 0) })
	e.ok(e.DeleteField(e.ctx, e.admin, main, e.orders, e.due))
	d, err = e.DevBranchDiff(e.ctx, e.admin, main, b, nil)
	e.ok(err)
	if d.Blocked != 1 || !strings.Contains(jsonOf(d), "式で使っている項目がありません") {
		t.Fatalf("%s", jsonOf(d))
	}
}

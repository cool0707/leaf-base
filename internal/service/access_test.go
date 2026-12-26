package service

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func (e *env) role(name string, actions ...string) string {
	e.Helper()
	r := Role{Name: name}
	for _, a := range actions {
		r.Permissions = append(r.Permissions, Permission{e.app, a})
	}
	id, err := e.SaveRole(e.ctx, e.admin, r)
	e.ok(err)
	return id
}

func (e *env) access(obj string, rules ...AccessRule) {
	e.Helper()
	e.ok(e.SaveAccess(e.ctx, e.admin, e.app, obj, rules))
}

func TestAccessLevels(t *testing.T) {
	e := setupApp(t)
	hr := e.role("人事") // アプリの権限を持たない、印だけのロール
	reader := e.role("閲覧者", ActionRecordRead)
	id := e.create(e.orders, map[string]any{e.title: "A", e.amount: "10"})
	member, both, ro := e.user("m@example.com", "member"), "b@example.com", e.user("r@example.com", reader)
	e.user(both, "member", hr)

	fields := func(a Actor) (hidden, readOnly bool) {
		sc, err := e.Schema(e.ctx, a, e.app)
		e.ok(err)
		o, err := sc.object(e.orders)
		e.ok(err)
		f, ok := o.field(e.amount)
		return !ok, f.ReadOnly
	}
	set := func(a Actor, v any) error {
		return e.UpdateRecord(e.ctx, a, e.app, e.orders, id, e.get(e.orders, id).Version, map[string]any{e.amount: v})
	}

	// 設定がなければ、アプリの権限のまま
	if h, r := fields(member); h || r {
		t.Fatal("制限がないのに隠れている")
	}
	e.ok(set(member, "11"))

	// 項目: 挙げたロールだけ。複数のロールを持つ人は、いちばん強いもの
	e.access(e.orders, AccessRule{FieldID: e.amount, Grants: map[string]string{hr: "write", reader: "read"}})
	member, b := e.login("m@example.com"), e.login(both)
	ro = e.login("r@example.com")
	if h, _ := fields(member); !h {
		t.Fatal("見えている")
	}
	e.code(set(member, "12"), CodeInvalid)
	if h, r := fields(b); h || r {
		t.Fatal("人事が編集できない")
	}
	e.ok(set(b, "12"))
	if h, _ := fields(ro); h {
		t.Fatal("閲覧者に見えない")
	}
	e.code(set(ro, "13"), CodeForbidden) // アプリの権限より広がらない

	e.access(e.orders, AccessRule{FieldID: e.amount, Grants: map[string]string{"member": "read"}})
	member = e.login("m@example.com")
	if h, r := fields(member); h || !r {
		t.Fatal("閲覧だけになっていない")
	}
	if se := e.code(set(member, "13"), CodeInvalid); se.Fields[e.amount] == "" {
		t.Fatalf("%+v", se)
	}
	if e.get(e.orders, id).Values[e.amount] != "12.00" {
		t.Fatal("書き換わった")
	}

	// テーブル: 項目の設定は、テーブルの設定を超えない
	e.access(e.orders, AccessRule{Grants: map[string]string{"member": "read"}}, AccessRule{FieldID: e.amount, Grants: map[string]string{"member": "write"}})
	member = e.login("m@example.com")
	if _, r := fields(member); !r {
		t.Fatal("テーブルの設定を超えた")
	}
	e.code(set(member, "13"), CodeForbidden)
	_, err := e.CreateRecord(e.ctx, member, e.app, e.orders, map[string]any{e.title: "x"})
	e.code(err, CodeForbidden)
	e.code(e.DeleteRecord(e.ctx, member, e.app, e.orders, id, e.get(e.orders, id).Version), CodeForbidden)
	_, err = e.CreateBranch(e.ctx, member, e.app, e.orders, "b")
	e.code(err, CodeForbidden)

	// だれも挙げなければ、管理者以外は使えない。後から作ったロールも同じ
	e.access(e.orders, AccessRule{})
	late := e.role("後から", ActionRecordWrite)
	for _, a := range []Actor{e.login("m@example.com"), e.user("l@example.com", late)} {
		sc, err := e.Schema(e.ctx, a, e.app)
		e.ok(err)
		if _, err := sc.object(e.orders); err == nil {
			t.Fatal("テーブルが見えている")
		}
		_, err = e.ListRecords(e.ctx, a, e.app, e.orders, RecordQuery{})
		e.code(err, CodeNotFound)
		_, err = e.CreateRecord(e.ctx, a, e.app, e.orders, map[string]any{e.title: "x"})
		e.code(err, CodeNotFound)
		_, err = e.ListRecordTasks(e.ctx, a, e.app, e.orders, id)
		e.code(err, CodeForbidden)
	}
	manager := e.role("管理", ActionAppManage)
	if h, r := fields(e.user("g@example.com", manager)); h || r {
		t.Fatal("アプリの管理者まで制限された")
	}

	// 設定を消すと、制限のない状態に戻る
	e.access(e.orders)
	e.ok(set(e.login("m@example.com"), "14"))
}

func TestAccessSettings(t *testing.T) {
	e := setupApp(t)
	m := e.user("m@example.com", "member")
	_, err := e.Access(e.ctx, m, e.app)
	e.code(err, CodeForbidden)
	e.code(e.SaveAccess(e.ctx, m, e.app, e.orders, nil), CodeForbidden)
	bad := func(want string, rules ...AccessRule) {
		t.Helper()
		e.code(e.SaveAccess(e.ctx, e.admin, e.app, e.orders, rules), want)
	}
	bad(CodeInvalid, AccessRule{Grants: map[string]string{"member": "all"}})
	bad(CodeNotFound, AccessRule{Grants: map[string]string{"nobody": "read"}})
	bad(CodeConflict, AccessRule{FieldID: e.name}) // 別のテーブルの項目
	bad(CodeInvalid, AccessRule{}, AccessRule{})
	e.code(e.SaveAccess(e.ctx, e.admin, e.app+"@x", e.orders, nil), CodeNotFound)

	e.access(e.orders, AccessRule{FieldID: e.qty, Grants: map[string]string{"member": "read"}}, AccessRule{FieldID: e.amount})
	e.access(e.customers, AccessRule{Grants: map[string]string{"member": "write"}})
	// 項目を消しても設定は残る。復元で項目が戻ったときに、制限が外れないようにするため
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.amount))
	e.access(e.orders)
	got, err := e.Access(e.ctx, e.admin, e.app)
	e.ok(err)
	if len(got.Rules) != 2 || !slices.ContainsFunc(got.Rules, func(r AccessRule) bool { return r.FieldID == e.amount }) {
		t.Fatalf("%+v", got.Rules)
	}
	if len(got.Roles) != 2 || !slices.Equal(got.Roles[1].Actions, []string{ActionRecordRead, ActionRecordWrite}) {
		t.Fatalf("%+v", got.Roles)
	}
}

// 見えない項目の名前と値が、呼べるAPIのどの結果にもエラーにも現れないことを確かめる。
func TestHiddenFieldsDoNotLeak(t *testing.T) {
	e := setupApp(t)
	const secret = "ヒミツ" // 隠す項目・テーブルの名前と値には、必ずこれを含める
	m := e.user("m@example.com", "member")
	note := e.field(e.orders, Field{Label: secret + "メモ", Type: TypeText})
	level := e.field(e.orders, Field{Label: secret + "度", Type: TypeInteger})
	vault, err := e.CreateObject(e.ctx, e.admin, e.app, ObjectInput{Label: secret + "金庫"})
	e.ok(err)
	vname := e.field(vault, Field{Label: "名前", Type: TypeText})
	link := e.field(e.orders, Field{Label: "金庫", Type: TypeRelation, Options: FieldOptions{TargetObjectID: vault}})
	back := e.field(vault, Field{Label: "受注", Type: TypeRelation, Options: FieldOptions{TargetObjectID: e.orders}})
	direct := e.formula(e.orders, "数式1", "["+secret+"メモ] & \"!\"", 0)
	nested := e.formula(e.orders, "数式2", "[数式1] & [件名]", 0)
	fine := e.formula(e.orders, "数式3", "[数量] * 2", 0)
	// 見える項目の入力規則が、見えない項目を使う
	_, err = e.UpdateField(e.ctx, e.admin, e.app, e.orders, e.qty, Field{Label: "数量", Type: TypeInteger,
		Options: FieldOptions{Rule: &Rule{Max: json.Number("1000"), Formula: "[数量] <= [" + secret + "度]"}}})
	e.ok(err)
	// 見えない項目の入力規則が、見える項目を使う
	_, err = e.UpdateField(e.ctx, e.admin, e.app, e.orders, level, Field{Label: secret + "度", Type: TypeInteger,
		Options: FieldOptions{Rule: &Rule{Formula: "[納期] <> DATE(2026,1,1)", Message: secret + "の規則"}}})
	e.ok(err)
	e.ok(e.UpdateObject(e.ctx, e.admin, e.app, e.orders, ObjectInput{Label: "受注", TitleFieldID: note})) // 見出しも隠れる
	_, err = e.SaveView(e.ctx, e.admin, e.app, e.orders, "", "条件つき", ViewConfig{Filters: []Filter{{Field: note, Op: "contains", Value: secret}}})
	e.ok(err)
	_, err = e.SaveView(e.ctx, e.admin, e.app, e.orders, "", "列だけ", ViewConfig{Columns: []string{e.title, note}, Sort: []Sort{{Field: level}}})
	e.ok(err)

	v := e.create(vault, map[string]any{vname: secret + "の品"})
	id := e.create(e.orders, map[string]any{e.title: "公開", note: secret + "1", level: json.Number("50"), e.qty: json.Number("5"), link: v})
	other := e.create(e.orders, map[string]any{e.title: "公開2", note: secret + "2", level: json.Number("60")})
	e.create(vault, map[string]any{vname: secret, back: other})
	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, 1, map[string]any{note: secret + "3"}))
	branch, err := e.CreateBranch(e.ctx, e.admin, e.app, e.orders, "b")
	e.ok(err)
	e.ok(e.UpdateBranchRecord(e.ctx, e.admin, e.app, e.orders, branch, id, 0, map[string]any{note: secret + "4", e.qty: json.Number("6")}))
	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, 2, map[string]any{note: secret + "5"})) // 見えない項目で競合

	e.access(e.orders, AccessRule{FieldID: note}, AccessRule{FieldID: level})
	e.access(vault, AccessRule{})
	m = e.login("m@example.com")

	clean := func(what string, v any, err error) {
		t.Helper()
		b, _ := json.Marshal(v)
		out := string(b)
		var se *Error
		if errors.As(err, &se) {
			b, _ := json.Marshal(se)
			out += string(b)
		} else if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		for _, bad := range []string{secret, note, level} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: %q が漏れている: %s", what, bad, out)
			}
		}
	}
	list := func(q RecordQuery) (RecordPage, error) { return e.ListRecords(e.ctx, m, e.app, e.orders, q) }

	sc, err := e.Schema(e.ctx, m, e.app)
	clean("定義", sc, err)
	o, err := sc.object(e.orders)
	e.ok(err)
	for id, want := range map[string]bool{direct: false, nested: false, fine: true, e.qty: true, link: true} {
		if _, ok := o.field(id); ok != want {
			t.Errorf("項目 %s: 見える=%v", e.label(id), ok)
		}
	}
	if f, _ := o.field(link); !f.ReadOnly {
		t.Error("見えないテーブルへの参照が編集できる")
	}
	if f, _ := o.field(e.qty); f.Options.Rule == nil || f.Options.Rule.Formula != "" || f.Options.Rule.Max == nil {
		t.Errorf("入力規則: %+v", f.Options.Rule)
	}
	if len(o.Views) != 1 || len(o.Views[0].Config.Columns) != 1 || len(o.Views[0].Config.Sort) != 0 {
		t.Errorf("ビュー: %+v", o.Views)
	}

	for _, b := range []string{"", branch} {
		page, err := list(RecordQuery{BranchID: b})
		clean("一覧", page, err)
		if page.Total != 2 || page.Records[1].Title != "公開" {
			t.Errorf("一覧: %+v", page)
		}
		if page, err = list(RecordQuery{BranchID: b, Search: secret}); err != nil || page.Total != 0 {
			t.Errorf("検索で見つかる: %d件 %v", page.Total, err)
		}
		_, err = list(RecordQuery{BranchID: b, Filters: []Filter{{Field: direct, Op: "contains", Value: "x"}}})
		e.code(err, CodeNotFound)
		_, err = list(RecordQuery{BranchID: b, Filters: []Filter{{Field: note, Op: "not_empty"}}})
		e.code(err, CodeNotFound)
		_, err = list(RecordQuery{BranchID: b, Sort: []Sort{{Field: level}}})
		e.code(err, CodeNotFound)
		page, err = e.GetBranchRecord(e.ctx, m, e.app, e.orders, b, id)
		clean("詳細", page, err)
		vals, err := e.FieldValues(e.ctx, m, e.app, e.orders, link, "", RecordQuery{BranchID: b})
		clean("値の一覧", vals, err)
		if vals, err = e.FieldValues(e.ctx, m, e.app, e.orders, link, secret, RecordQuery{BranchID: b}); err != nil || len(vals.Values) != 0 {
			t.Errorf("見えない見出しで値が見つかる: %+v %v", vals, err)
		}
		_, err = e.FieldValues(e.ctx, m, e.app, e.orders, note, "", RecordQuery{BranchID: b})
		e.code(err, CodeNotFound)
		sum, err := e.Pivot(e.ctx, m, e.app, e.orders, RecordQuery{BranchID: b}, PivotConfig{Rows: []PivotAxis{{Field: link}}})
		clean("集計", sum, err)
		for _, p := range []PivotConfig{{Rows: []PivotAxis{{Field: note}}}, {Values: []PivotValue{{Field: level, Fn: "sum"}}}, {Columns: []PivotAxis{{Field: direct}}}} {
			_, err = e.Pivot(e.ctx, m, e.app, e.orders, RecordQuery{BranchID: b}, p)
			e.code(err, CodeNotFound)
			clean("見えない項目の集計", nil, err)
		}
	}
	found, err := e.SearchApp(e.ctx, m, e.app, "公開")
	clean("全体の検索", found, err)
	if len(found) != 1 || len(found[0].Hits) != 2 {
		t.Errorf("全体の検索: %+v", found)
	}
	if found, err = e.SearchApp(e.ctx, m, e.app, secret); err != nil || len(found) != 0 {
		t.Errorf("全体の検索で見つかる: %+v %v", found, err)
	}
	h, err := e.History(e.ctx, m, e.app, e.orders, id)
	clean("履歴", h, err)
	if len(h) != 1 {
		t.Errorf("見えない項目だけの変更が履歴に残っている: %d件", len(h))
	}
	bs, err := e.ListBranches(e.ctx, m, e.app, e.orders)
	clean("ブランチ一覧", bs, err)
	d, err := e.BranchDiff(e.ctx, m, e.app, e.orders, branch, 0, 0)
	clean("差分", d, err)
	if d.Conflicts != 1 || d.Hidden != 1 || !d.Entries[0].Locked || len(d.Entries[0].Cells) != 1 || d.Entries[0].Title != "公開" {
		t.Errorf("差分: %+v", d.Entries[0])
	}
	err = e.ResolveBranch(e.ctx, m, e.app, e.orders, branch, d.Seq, []Resolution{{RecordID: id, Take: map[string]string{note: "main"}}})
	e.code(err, CodeForbidden)
	clean("競合の解消", nil, err)
	err = e.RevertBranchRecord(e.ctx, m, e.app, e.orders, branch, id)
	e.code(err, CodeForbidden)
	clean("取り消し", nil, err)

	cur := e.get(e.orders, id).Version
	update := func(what, want string, v map[string]any) {
		t.Helper()
		err := e.UpdateRecord(e.ctx, m, e.app, e.orders, id, cur, v)
		e.code(err, want)
		clean(what, nil, err)
	}
	update("見えない項目を使う規則", CodeInvalid, map[string]any{e.qty: json.Number("51")})
	update("見えない項目の規則", CodeInvalid, map[string]any{e.due: "2026-01-01"})
	update("見えないテーブルへの参照", CodeInvalid, map[string]any{link: nil})
	err = e.UpdateRecord(e.ctx, m, e.app, e.orders, id, cur, map[string]any{note: "x"})
	e.code(err, CodeInvalid)
	if strings.Contains(err.Error(), secret) {
		t.Error("見えない項目の名前がエラーに出る")
	}
	bulk := func(in BulkEdit) error {
		_, err := e.BulkEditBranch(e.ctx, m, e.app, e.orders, branch, in)
		return err
	}
	e.code(bulk(BulkEdit{FieldID: note, Op: "set", Value: "x"}), CodeNotFound)
	e.code(bulk(BulkEdit{FieldID: level, Op: "add", Value: "1"}), CodeNotFound)
	e.code(bulk(BulkEdit{FieldID: link, Op: "set"}), CodeForbidden)
	e.code(bulk(BulkEdit{FieldID: e.title, Op: "set", Value: "x", Filters: []Filter{{Field: note, Op: "contains", Value: secret}}}), CodeNotFound)
	err = bulk(BulkEdit{FieldID: e.due, Op: "set", Value: "2026-01-01"})
	e.code(err, CodeInvalid)
	clean("一括編集", nil, err)
	err = e.DeleteRecord(e.ctx, m, e.app, e.orders, other, 1)
	e.code(err, CodeConflict)
	clean("参照されているレコードの削除", nil, err)

	// 通知の本文にも、受け取る人に見えない内容を入れない
	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, cur, map[string]any{e.owner: m.ID}))
	e.ok(e.DrainOutbox(e.ctx))
	ns, _, err := e.ListNotifications(e.ctx, m)
	clean("通知", ns, err)
	if len(ns) != 1 || ns[0].Body != "受注 公開" {
		t.Errorf("通知: %+v", ns)
	}
	e.access(e.orders, AccessRule{FieldID: e.owner})
	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, other, 1, map[string]any{e.owner: m.ID}))
	e.ok(e.DrainOutbox(e.ctx))
	if ns, _, _ = e.ListNotifications(e.ctx, m); len(ns) != 1 {
		t.Errorf("見えない項目に設定されたことが通知された: %+v", ns)
	}

	// 見える範囲の編集はできる
	_, err = e.CreateRecord(e.ctx, e.login("m@example.com"), e.app, e.orders, map[string]any{e.title: "新規"})
	e.ok(err)
}

func (e *env) label(id string) string {
	sc, err := e.Schema(e.ctx, e.admin, e.app)
	e.ok(err)
	for _, o := range sc.Objects {
		if f, ok := o.field(id); ok {
			return f.Label
		}
	}
	return id
}

func TestAccessOnCreateAndMerge(t *testing.T) {
	e := setupApp(t)
	approve := e.role("承認", ActionBranchMerge)
	draft := e.role("起案", ActionBranchWrite)
	price := e.field(e.orders, Field{Label: "原価", Type: TypeInteger, Options: FieldOptions{Default: json.Number("7")}})
	rules := []AccessRule{{FieldID: price}, {FieldID: e.qty, Grants: map[string]string{approve: "read", draft: "write", "member": "read"}}}
	e.access(e.orders, rules...)
	m, a, d := e.user("m@example.com", "member"), e.user("a@example.com", approve), e.user("d@example.com", draft)

	// 見えない項目にも初期値が入る
	id, err := e.CreateRecord(e.ctx, m, e.app, e.orders, map[string]any{e.title: "新規"})
	e.ok(err)
	if v := e.get(e.orders, id).Values[price]; v != int64(7) {
		t.Fatalf("初期値 %v", v)
	}
	branch := func(who Actor, v map[string]any) (string, int64) {
		t.Helper()
		b, err := e.CreateBranch(e.ctx, who, e.app, e.orders, "b")
		e.ok(err)
		e.ok(e.UpdateBranchRecord(e.ctx, who, e.app, e.orders, b, id, 0, v))
		diff, err := e.BranchDiff(e.ctx, who, e.app, e.orders, b, 0, 0)
		e.ok(err)
		e.ok(e.SetBranchStatus(e.ctx, who, e.app, e.orders, b, statusInReview, diff.Branch.Version))
		return b, diff.Branch.Version + 1
	}
	// 承認者は、閲覧だけできる項目の変更を反映できる
	b, version := branch(d, map[string]any{e.qty: json.Number("3")})
	e.ok(e.MergeBranch(e.ctx, a, e.app, e.orders, b, version))
	if v := e.get(e.orders, id).Values[e.qty]; v != int64(3) {
		t.Fatalf("反映後 %v", v)
	}
	// 見えない項目の変更を、見ないまま反映することはできない
	b, version = branch(e.admin, map[string]any{price: json.Number("9")})
	diff, err := e.BranchDiff(e.ctx, a, e.app, e.orders, b, 0, 0)
	e.ok(err)
	if diff.Hidden != 1 || len(diff.Entries[0].Cells) != 0 {
		t.Fatalf("%+v", diff.Entries[0])
	}
	e.code(e.MergeBranch(e.ctx, a, e.app, e.orders, b, version), CodeForbidden)
	e.ok(e.MergeBranch(e.ctx, e.admin, e.app, e.orders, b, version))

	// 必須なのに入力できない項目があれば、作成できない理由を伝える
	_, err = e.UpdateField(e.ctx, e.admin, e.app, e.orders, price, Field{Label: "原価", Type: TypeInteger, Required: true})
	e.ok(err)
	_, err = e.CreateRecord(e.ctx, m, e.app, e.orders, map[string]any{e.title: "新規"})
	if se := e.code(err, CodeInvalid); len(se.Fields) != 0 || strings.Contains(se.Message, "原価") {
		t.Fatalf("%+v", se)
	}

	// テーブルが見えない承認者には、レビューの依頼を通知しない
	e.ok(e.DrainOutbox(e.ctx))
	before, _, err := e.ListNotifications(e.ctx, a)
	e.ok(err)
	if len(before) == 0 {
		t.Fatal("承認者に通知されていない")
	}
	e.access(e.orders, append(rules, AccessRule{Grants: map[string]string{draft: "write"}})...)
	branch(e.login("d@example.com"), map[string]any{e.qty: json.Number("4")})
	e.ok(e.DrainOutbox(e.ctx))
	if after, _, _ := e.ListNotifications(e.ctx, a); len(after) != len(before) {
		t.Fatalf("%+v", after[0])
	}
}

package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

type branchEnv struct {
	*env
	obj, id string
}

func (e *env) branch(obj string) *branchEnv {
	e.Helper()
	id, err := e.CreateBranch(e.ctx, e.admin, e.app, obj, "改定")
	e.ok(err)
	return &branchEnv{e, obj, id}
}

func (b *branchEnv) list(q RecordQuery) string {
	b.Helper()
	q.BranchID = b.id
	p, err := b.ListRecords(b.ctx, b.admin, b.app, b.obj, q)
	b.ok(err)
	var out []string
	for _, r := range p.Records {
		out = append(out, r.Title+strings.ToLower(r.Action[:min(1, len(r.Action))]))
	}
	if q.Limit == 0 && p.Total != len(out) {
		b.Errorf("total = %d, len = %d", p.Total, len(out))
	}
	return strings.Join(out, ",")
}

func (b *branchEnv) rec(id string) Record {
	b.Helper()
	p, err := b.GetBranchRecord(b.ctx, b.admin, b.app, b.obj, b.id, id)
	b.ok(err)
	return p.Records[0]
}

func (b *branchEnv) add(v map[string]any) string {
	b.Helper()
	id, err := b.CreateBranchRecord(b.ctx, b.admin, b.app, b.obj, b.id, v)
	b.ok(err)
	return id
}

func (b *branchEnv) edit(id string, v map[string]any) {
	b.Helper()
	b.ok(b.UpdateBranchRecord(b.ctx, b.admin, b.app, b.obj, b.id, id, b.rec(id).Version, v))
}

func (b *branchEnv) del(id string) {
	b.Helper()
	b.ok(b.DeleteBranchRecord(b.ctx, b.admin, b.app, b.obj, b.id, id, b.rec(id).Version))
}

func (b *branchEnv) diff() *Diff {
	b.Helper()
	d, err := b.BranchDiff(b.ctx, b.admin, b.app, b.obj, b.id, 0, 0)
	b.ok(err)
	return d
}

func (b *branchEnv) status(s string) error {
	b.Helper()
	return b.SetBranchStatus(b.ctx, b.admin, b.app, b.obj, b.id, s, b.diff().Branch.Version)
}

func (b *branchEnv) merge() error {
	b.Helper()
	if b.diff().Branch.Status == statusDraft {
		b.ok(b.status(statusInReview))
	}
	return b.MergeBranch(b.ctx, b.admin, b.app, b.obj, b.id, b.diff().Branch.Version)
}

func (b *branchEnv) resolve(id, key, take string) error {
	return b.ResolveBranch(b.ctx, b.admin, b.app, b.obj, b.id, b.diff().Seq, []Resolution{{id, map[string]string{key: take}}})
}

func (e *env) update(obj, id string, v map[string]any) {
	e.Helper()
	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, obj, id, e.get(obj, id).Version, v))
}

func TestBranchOverlay(t *testing.T) {
	e := setupApp(t)
	a := e.create(e.orders, map[string]any{e.title: "A", e.amount: "10", e.status: e.choices["完了"], e.tags: []any{e.choices["急ぎ"]}, e.due: "2026-01-01"})
	bb := e.create(e.orders, map[string]any{e.title: "B", e.amount: "20"})
	c := e.create(e.orders, map[string]any{e.title: "C", e.amount: "30"})
	b := e.branch(e.orders)
	b.edit(a, map[string]any{e.amount: "99.5", e.due: nil, e.tags: []any{e.choices["大口"]}})
	b.del(bb)
	d := b.add(map[string]any{e.title: "D", e.amount: "25", e.owner: e.admin.ID})

	// 本番は変わらない
	if r := e.get(e.orders, a); r.Values[e.amount] != "10.00" || r.Version != 1 {
		t.Fatalf("%+v", r)
	}
	r := b.rec(a)
	want := []string{e.amount, e.due, e.tags}
	slices.Sort(want)
	if r.Values[e.amount] != "99.50" || r.Values[e.due] != nil || r.Values[e.status] != e.choices["完了"] ||
		string(r.Values[e.tags].(json.RawMessage)) != `["`+e.choices["大口"]+`"]` || !slices.Equal(r.Changed, want) {
		t.Fatalf("%+v", r)
	}
	// 絞り込み・並べ替え・ページングは合成後の値に対して行う
	f := func(field, op string, v any) RecordQuery {
		return RecordQuery{Filters: []Filter{{field, op, v}}, Sort: []Sort{{Field: e.title}}}
	}
	for _, x := range []struct {
		q    RecordQuery
		want string
	}{
		{RecordQuery{}, "Dc,C,Bd,Au"},
		{RecordQuery{Sort: []Sort{{Field: e.amount, Desc: true}}}, "Au,C,Dc,Bd"},
		{RecordQuery{Sort: []Sort{{Field: e.amount, Desc: true}}, Limit: 2, Offset: 1}, "C,Dc"},
		{f(e.amount, "gte", "25"), "Au,C,Dc"},
		{f(e.due, "empty", nil), "Au,Bd,C,Dc"},
		{f(e.tags, "contains", e.choices["急ぎ"]), ""},
		{f(e.owner, "eq", "@me"), "Dc"},
		{RecordQuery{Search: "d"}, "Dc"},
	} {
		if got := b.list(x.q); got != x.want {
			t.Errorf("%+v = %q, want %q", x.q, got, x.want)
		}
	}
	// ブランチで触れていない列には、その後の本番の変更が見える
	e.update(e.orders, a, map[string]any{e.title: "A2"})
	if b.rec(a).Title != "A2" {
		t.Fatal("本番の変更が見えない")
	}
	// 元の値に戻せば変更なしになる
	b.edit(a, map[string]any{e.amount: "10", e.due: "2026-01-01", e.tags: []any{e.choices["急ぎ"]}})
	if b.rec(a).Action != "" {
		t.Fatal("変更が残っている")
	}
	b.edit(d, map[string]any{e.title: "D2"})
	b.del(d) // ブランチ内で作った行の削除
	e.ok(b.RevertBranchRecord(e.ctx, e.admin, e.app, e.orders, b.id, bb))
	if got := b.list(RecordQuery{}); got != "C,B,A2" {
		t.Fatal(got)
	}
	e.code(b.status(statusInReview), CodeInvalid) // 変更なし
	e.code(b.UpdateBranchRecord(e.ctx, e.admin, e.app, e.orders, b.id, c, 5, map[string]any{e.title: "x"}), CodeConflict)
}

func TestMergeAppliesEverything(t *testing.T) {
	e := setupApp(t)
	cu := e.create(e.customers, map[string]any{e.name: "顧客"})
	a := e.create(e.orders, map[string]any{e.title: "A", e.amount: "10", e.qty: json.Number("1")})
	bb := e.create(e.orders, map[string]any{e.title: "B"})
	m := e.user("m@example.com", "member")
	b := e.branch(e.orders)
	b.edit(a, map[string]any{e.amount: "11", e.owner: m.ID})
	b.del(bb)
	d := b.add(map[string]any{e.title: "D", e.customer: cu, e.owner: m.ID, e.tags: []any{e.choices["大口"]}})
	e.update(e.orders, a, map[string]any{e.qty: json.Number("2")}) // 別のセルの変更は競合しない
	e.code(b.MergeBranch(e.ctx, e.admin, e.app, e.orders, b.id, b.diff().Branch.Version), CodeConflict)
	seen := b.diff().Branch.Version
	e.ok(b.status(statusInReview))
	e.code(b.UpdateBranchRecord(e.ctx, e.admin, e.app, e.orders, b.id, d, 1, map[string]any{e.title: "x"}), CodeConflict) // レビュー中は編集不可
	e.code(b.MergeBranch(e.ctx, e.admin, e.app, e.orders, b.id, seen), CodeConflict)                                      // 古い版を見ていた承認
	e.ok(b.merge())

	r := e.get(e.orders, a)
	if r.Values[e.amount] != "11.00" || r.Values[e.qty] != int64(2) || r.Version != 3 {
		t.Fatalf("%+v", r)
	}
	if r := e.get(e.orders, d); r.Title != "D" || r.Values[e.customer] != cu || r.Version != 1 {
		t.Fatalf("%+v", r)
	}
	_, err := e.GetRecord(e.ctx, e.admin, e.app, e.orders, bb)
	e.code(err, CodeNotFound)
	h, err := e.History(e.ctx, e.admin, e.app, e.orders, a)
	e.ok(err)
	if h[0].Branch != "改定" || !strings.Contains(string(h[0].Changes), `"old":"10.00","new":"11.00"`) || h[1].Branch != "" {
		t.Fatalf("%+v", h)
	}
	if h, _ = e.History(e.ctx, e.admin, e.app, e.orders, bb); h[0].Action != "DELETE" {
		t.Fatalf("%+v", h)
	}
	// 完了したブランチは、反映した内容の記録として見られるが変更はできない
	e.update(e.orders, a, map[string]any{e.amount: "500"})
	done := b.diff()
	if done.Branch.Status != statusMerged || done.Total != 3 || done.Conflicts+done.Problems != 0 {
		t.Fatalf("%+v", done)
	}
	for _, x := range done.Entries {
		if x.RecordID == a && (x.Cells[0].Base != "10.00" || x.Cells[0].Branch != "11.00") {
			t.Fatalf("%+v", x)
		}
	}
	_, err = e.ListRecords(e.ctx, e.admin, e.app, e.orders, RecordQuery{BranchID: b.id})
	e.code(err, CodeConflict)
	e.code(b.status(statusDraft), CodeConflict)
	// 担当者への通知は1通にまとめる
	e.ok(e.DrainOutbox(e.ctx))
	ns, _, err := e.ListNotifications(e.ctx, m)
	e.ok(err)
	if len(ns) != 1 || !strings.HasPrefix(ns[0].Title, "2件") {
		t.Fatalf("%+v", ns)
	}
}

func TestCellConflict(t *testing.T) {
	e := setupApp(t)
	a := e.create(e.orders, map[string]any{e.title: "A", e.amount: "10"})
	b := e.branch(e.orders)
	b.edit(a, map[string]any{e.amount: "11", e.title: "A'"})

	e.update(e.orders, a, map[string]any{e.amount: "12"})
	d := b.diff()
	i := slices.IndexFunc(d.Entries[0].Cells, func(c DiffCell) bool { return c.FieldID == e.amount })
	c := d.Entries[0].Cells[i]
	if d.Conflicts != 1 || !c.Conflict || string(c.Base.(json.RawMessage)) != `"10.00"` || c.Main != "12.00" || c.Branch != "11.00" {
		t.Fatalf("%+v %+v", d, c)
	}
	e.code(b.merge(), CodeConflict)
	if e.get(e.orders, a).Title != "A" {
		t.Fatal("競合があるのに一部が反映された")
	}
	// 本番が元の値に戻った場合や、両者が同じ値にした場合は競合ではない
	e.update(e.orders, a, map[string]any{e.amount: "10"})
	if b.diff().Conflicts != 0 {
		t.Fatal("元に戻したのに競合している")
	}
	e.update(e.orders, a, map[string]any{e.amount: "11"})
	if b.diff().Conflicts != 0 {
		t.Fatal("同じ値なのに競合している")
	}
	e.update(e.orders, a, map[string]any{e.amount: "13"})
	e.code(b.resolve(a, "", "branch"), CodeConflict) // セルごとに選ぶ必要がある
	e.code(b.ResolveBranch(e.ctx, e.admin, e.app, e.orders, b.id, 1<<40, []Resolution{{a, map[string]string{e.amount: "branch"}}}), CodeInvalid)
	e.ok(b.resolve(a, e.amount, "branch"))
	if b.diff().Conflicts != 0 {
		t.Fatal("解消したのに競合している")
	}
	e.update(e.orders, a, map[string]any{e.amount: "14"}) // 解消した後の変更は、また競合になる
	if b.diff().Conflicts != 1 {
		t.Fatal("解消後の変更を見落とした")
	}
	// 比較した後に本番が変わったら、見ていない変更まで解消済みにしない
	seen := b.diff().Seq
	e.update(e.orders, a, map[string]any{e.amount: "15"})
	e.ok(b.ResolveBranch(e.ctx, e.admin, e.app, e.orders, b.id, seen, []Resolution{{a, map[string]string{e.amount: "branch"}}}))
	if b.diff().Conflicts != 1 {
		t.Fatal("見ていない変更を解消済みにした")
	}
	e.ok(b.resolve(a, e.amount, "main"))
	e.ok(b.merge())
	if r := e.get(e.orders, a); r.Values[e.amount] != "15.00" || r.Title != "A'" {
		t.Fatalf("%+v", r)
	}
}

func TestDeleteConflicts(t *testing.T) {
	e := setupApp(t)
	ids := map[string]string{}
	for _, n := range []string{"更新→本番削除", "削除→本番更新1", "削除→本番更新2", "両方削除"} {
		ids[n] = e.create(e.orders, map[string]any{e.title: n})
	}
	b := e.branch(e.orders)
	b.edit(ids["更新→本番削除"], map[string]any{e.amount: "1"})
	for _, n := range []string{"削除→本番更新1", "削除→本番更新2", "両方削除"} {
		b.del(ids[n])
	}
	e.ok(e.DeleteRecord(e.ctx, e.admin, e.app, e.orders, ids["更新→本番削除"], 1))
	e.ok(e.DeleteRecord(e.ctx, e.admin, e.app, e.orders, ids["両方削除"], 1))
	e.update(e.orders, ids["削除→本番更新1"], map[string]any{e.amount: "5"})
	e.update(e.orders, ids["削除→本番更新2"], map[string]any{e.amount: "5"})
	if d := b.diff(); d.Conflicts != 3 {
		t.Fatalf("%+v", d)
	}
	e.code(b.resolve(ids["更新→本番削除"], "", "branch"), CodeInvalid)
	e.ok(b.resolve(ids["更新→本番削除"], "", "main"))
	e.ok(b.resolve(ids["削除→本番更新1"], "", "branch"))
	e.ok(b.resolve(ids["削除→本番更新2"], "", "main"))
	e.ok(b.merge())
	p, err := e.ListRecords(e.ctx, e.admin, e.app, e.orders, RecordQuery{})
	e.ok(err)
	if p.Total != 1 || p.Records[0].Title != "削除→本番更新2" {
		t.Fatalf("%+v", p.Records)
	}
}

func TestBranchProblemsBlockMerge(t *testing.T) {
	e := setupApp(t)
	x := e.create(e.customers, map[string]any{e.name: "X"})
	y := e.create(e.customers, map[string]any{e.name: "Y"})
	z := e.create(e.customers, map[string]any{e.name: "Z"})
	b := e.branch(e.customers)
	_, err := e.CreateBranchRecord(e.ctx, e.admin, e.app, e.customers, b.id, map[string]any{e.name: "X"})
	e.code(err, CodeInvalid) // 合成後の一意性
	b.edit(x, map[string]any{e.name: "tmp"})
	b.edit(y, map[string]any{e.name: "X"})
	b.edit(x, map[string]any{e.name: "Y"}) // X と Y の入れ替え
	n := b.add(map[string]any{e.name: "N"})
	b.del(z)

	// 本番側の後からの変更で入れられなくなる
	dup := e.create(e.customers, map[string]any{e.name: "N"})
	o := e.create(e.orders, map[string]any{e.title: "o", e.customer: z})
	d := b.diff()
	if d.Problems != 2 || d.Conflicts != 0 {
		t.Fatalf("%+v", d)
	}
	e.code(b.merge(), CodeConflict)
	e.ok(e.DeleteRecord(e.ctx, e.admin, e.app, e.customers, dup, 1))
	e.update(e.orders, o, map[string]any{e.customer: nil})
	e.ok(b.merge())
	if e.get(e.customers, x).Title != "Y" || e.get(e.customers, y).Title != "X" || e.get(e.customers, n).Title != "N" {
		t.Fatal("入れ替えが反映されていない")
	}
}

func TestBranchSelfReference(t *testing.T) {
	e := setupApp(t)
	parent := e.field(e.customers, Field{Label: "親会社", Type: TypeRelation, Options: FieldOptions{TargetObjectID: e.customers}})
	b := e.branch(e.customers)
	first := b.add(map[string]any{e.name: "子"})
	second := b.add(map[string]any{e.name: "親"})
	b.edit(first, map[string]any{parent: second}) // 先に作る行が、後に作る行を参照する
	if p, err := e.GetBranchRecord(e.ctx, e.admin, e.app, e.customers, b.id, first); err != nil || p.Refs[second] != "親" {
		t.Fatal(p, err)
	}
	e.code(e.DeleteBranchRecord(e.ctx, e.admin, e.app, e.customers, b.id, second, b.rec(second).Version), CodeConflict)
	e.ok(e.RevertBranchRecord(e.ctx, e.admin, e.app, e.customers, b.id, second))
	if d := b.diff(); d.Problems != 1 {
		t.Fatalf("参照先のない変更を見落とした: %+v", d)
	}
	third := b.add(map[string]any{e.name: "親2"})
	b.edit(first, map[string]any{parent: third})
	e.ok(b.merge())
	if e.get(e.customers, first).Values[parent] != third {
		t.Fatal("参照が反映されていない")
	}
	var bad int
	e.ok(e.apps[e.app].Read(e.ctx, func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&bad)
	}))
	if bad != 0 {
		t.Fatal("参照整合性が壊れている")
	}
}

func TestBulkEdit(t *testing.T) {
	e := setupApp(t)
	for i, amt := range []any{"100", "0.05", nil, "-0.05"} {
		e.create(e.orders, map[string]any{e.title: fmt.Sprint(i), e.amount: amt, e.qty: json.Number(fmt.Sprint(i))})
	}
	b := e.branch(e.orders)
	first := b.add(map[string]any{e.title: "new", e.amount: "200"})
	bulk := func(want int, in BulkEdit) {
		t.Helper()
		if n, err := e.BulkEditBranch(e.ctx, e.admin, e.app, e.orders, b.id, in); err != nil || n != want {
			t.Fatalf("%+v = %d, %v; want %d", in, n, err, want)
		}
	}
	amounts := func() string {
		p, err := e.ListRecords(e.ctx, e.admin, e.app, e.orders, RecordQuery{BranchID: b.id, Sort: []Sort{{Field: "createdAt"}, {Field: e.title}}})
		e.ok(err)
		m := map[string]any{}
		for _, r := range p.Records {
			m[r.Title] = r.Values[e.amount]
		}
		return strings.TrimSpace(fmt.Sprintln(m["0"], m["1"], m["2"], m["3"], m["new"]))
	}
	bulk(4, BulkEdit{FieldID: e.amount, Op: "percent", Value: "10"})
	if got := amounts(); got != "110.00 0.06 <nil> -0.06 220.00" { // 0.055 -> 0.06 (四捨五入)
		t.Fatal(got)
	}
	bulk(1, BulkEdit{FieldID: e.amount, Op: "add", Value: "-10", Filters: []Filter{{e.title, "eq", "0"}}})
	if b.rec(first).Action != actionCreate || !strings.HasPrefix(amounts(), "100.00") {
		t.Fatal(amounts())
	}
	if d := b.diff(); d.Branch.Updates != 2 { // 0番は元の値に戻ったので変更に数えない
		t.Fatalf("%+v", d.Branch)
	}
	bulk(5, BulkEdit{FieldID: e.status, Op: "set", Value: e.choices["完了"]})
	bulk(0, BulkEdit{FieldID: e.status, Op: "set", Value: e.choices["完了"]})
	for _, in := range []BulkEdit{{FieldID: e.title, Op: "set"}, {FieldID: e.title, Op: "percent", Value: "1"}, {FieldID: e.amount, Op: "percent"},
		{FieldID: e.amount, Op: "percent", Value: "x"}, {FieldID: e.amount, Op: "add", Value: "92233720368547758"}, {FieldID: e.status, Op: "set", Value: "x"}} {
		if _, err := e.BulkEditBranch(e.ctx, e.admin, e.app, e.orders, b.id, in); err == nil {
			t.Errorf("%+v は拒否するはず", in)
		}
	}
	e.ok(b.merge())
}

func TestSchemaChangesRespectOpenBranches(t *testing.T) {
	e := setupApp(t)
	a := e.create(e.orders, map[string]any{e.title: "A"})
	b := e.branch(e.orders)
	b.edit(a, map[string]any{e.status: e.choices["完了"], e.qty: json.Number("3")})
	e.code(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.qty), CodeConflict)
	e.code(e.DeleteObject(e.ctx, e.admin, e.app, e.orders), CodeConflict)
	drop := Field{Label: "状態", Type: TypeSelect, Options: FieldOptions{Choices: []Choice{{ID: e.choices["未着手"], Label: "未着手"}}}}
	_, err := e.UpdateField(e.ctx, e.admin, e.app, e.orders, e.status, drop)
	e.code(err, CodeConflict)
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.due)) // 使っていない項目は消せる
	// ブランチの作成後に増えた項目も扱える
	req := e.field(e.orders, Field{Label: "新", Type: TypeText, Required: true})
	b.edit(a, map[string]any{req: "値"})
	e.ok(b.status(statusDiscarded))
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.qty))
	if d := b.diff(); d.Total != 1 { // 破棄した内容も残る
		t.Fatalf("%+v", d)
	}
	e.ok(e.DeleteObject(e.ctx, e.admin, e.app, e.orders))
}

func TestBranchPermissionsAndNotifications(t *testing.T) {
	e := setupApp(t)
	role := func(name, action string) string {
		id, err := e.SaveRole(e.ctx, e.admin, Role{Name: name, Permissions: []Permission{{e.app, action}}})
		e.ok(err)
		return id
	}
	drafter := e.user("draft@example.com", role("起案", ActionBranchWrite))
	approver := e.user("ok@example.com", role("承認", ActionBranchMerge))
	viewer := e.user("view@example.com", role("閲覧", ActionRecordRead))
	a := e.create(e.orders, map[string]any{e.title: "A"})

	_, err := e.CreateBranch(e.ctx, viewer, e.app, e.orders, "x")
	e.code(err, CodeForbidden)
	id, err := e.CreateBranch(e.ctx, drafter, e.app, e.orders, "起案")
	e.ok(err)
	b := &branchEnv{e, e.orders, id}
	e.code(e.UpdateRecord(e.ctx, drafter, e.app, e.orders, a, 1, map[string]any{e.title: "x"}), CodeForbidden) // 本番は触れない
	e.ok(e.UpdateBranchRecord(e.ctx, drafter, e.app, e.orders, id, a, 0, map[string]any{e.title: "B"}))
	e.code(e.UpdateBranchRecord(e.ctx, approver, e.app, e.orders, id, a, 1, map[string]any{e.title: "C"}), CodeForbidden)
	set := func(who Actor, s string) error {
		return e.SetBranchStatus(e.ctx, who, e.app, e.orders, id, s, b.diff().Branch.Version)
	}
	e.code(set(viewer, statusInReview), CodeForbidden)
	e.code(set(viewer, statusDiscarded), CodeForbidden)
	e.ok(set(drafter, statusInReview))
	e.ok(set(approver, statusDraft))
	e.ok(set(drafter, statusInReview))
	v := b.diff().Branch.Version
	e.code(e.MergeBranch(e.ctx, drafter, e.app, e.orders, id, v), CodeForbidden)
	e.update(e.orders, a, map[string]any{e.title: "本番"})
	res := []Resolution{{a, map[string]string{e.title: "branch"}}}
	e.code(e.ResolveBranch(e.ctx, drafter, e.app, e.orders, id, b.diff().Seq, res), CodeForbidden) // レビュー中は承認者だけ
	e.ok(e.ResolveBranch(e.ctx, approver, e.app, e.orders, id, b.diff().Seq, res))
	e.ok(e.MergeBranch(e.ctx, approver, e.app, e.orders, id, b.diff().Branch.Version))
	if r := e.get(e.orders, a); r.Title != "B" || r.UpdatedBy != approver.ID {
		t.Fatalf("%+v", r)
	}

	e.ok(e.DrainOutbox(e.ctx))
	events := func(who Actor) (out []string) {
		ns, _, err := e.ListNotifications(e.ctx, who)
		e.ok(err)
		for _, n := range ns {
			out = append(out, n.EventType)
		}
		slices.Sort(out)
		return
	}
	if got := fmt.Sprint(events(approver), events(e.admin), events(drafter), events(viewer)); got !=
		"[branch.submitted branch.submitted] [branch.submitted branch.submitted] [branch.merged branch.returned] []" {
		t.Fatal(got)
	}
}

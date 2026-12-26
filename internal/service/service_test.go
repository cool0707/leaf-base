package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cool0707/leaf-base/internal/store"
)

type env struct {
	*testing.T
	*Service
	ctx                context.Context
	admin              Actor
	app                string
	customers, orders  string
	name, vip          string // customers
	title, amount, qty string // orders
	status, tags       string
	due, at, owner     string
	customer           string
	choices            map[string]string
}

const pw = "correct horse battery"

func setup(t *testing.T) *env {
	t.Helper()
	t.Parallel()
	e := &env{T: t, ctx: t.Context(), choices: map[string]string{}}
	var err error
	e.Service, err = Open(e.ctx, Options{DataDir: t.TempDir(), BackupKeep: 2})
	e.ok(err)
	t.Cleanup(func() { e.Service.Close() })
	e.ok(e.Setup(e.ctx, e.SetupToken(), "Admin@Example.com", "管理者", pw))
	e.admin = e.login("admin@example.com")
	return e
}

func (e *env) ok(err error) {
	e.Helper()
	if err != nil {
		e.Fatal(err)
	}
}

func (e *env) code(err error, want string) *Error {
	e.Helper()
	var se *Error
	if !errors.As(err, &se) || se.Code != want {
		e.Fatalf("err = %v, want code %q", err, want)
	}
	return se
}

func (e *env) login(email string) Actor {
	e.Helper()
	tok, err := e.Login(e.ctx, email, pw)
	e.ok(err)
	a, err := e.Authenticate(e.ctx, tok)
	e.ok(err)
	return a
}

func (e *env) user(email string, roles ...string) Actor {
	e.Helper()
	_, err := e.CreateUser(e.ctx, e.admin, UserInput{Email: email, DisplayName: email, Password: pw, RoleIDs: roles})
	e.ok(err)
	return e.login(email)
}

func (e *env) field(obj string, f Field) string {
	e.Helper()
	id, err := e.CreateField(e.ctx, e.admin, e.app, obj, f)
	e.ok(err)
	return id
}

func setupApp(t *testing.T) *env {
	e := setup(t)
	var err error
	e.app, err = e.CreateApp(e.ctx, e.admin, AppInput{Name: "販売管理"})
	e.ok(err)
	e.customers, err = e.CreateObject(e.ctx, e.admin, e.app, ObjectInput{Label: "顧客"})
	e.ok(err)
	e.orders, err = e.CreateObject(e.ctx, e.admin, e.app, ObjectInput{Label: "受注"})
	e.ok(err)
	e.name = e.field(e.customers, Field{Label: "名前", Type: TypeText, Required: true, Unique: true})
	e.vip = e.field(e.customers, Field{Label: "VIP", Type: TypeBoolean})
	e.title = e.field(e.orders, Field{Label: "件名", Type: TypeText, Required: true})
	e.amount = e.field(e.orders, Field{Label: "金額", Type: TypeDecimal, Options: FieldOptions{Scale: 2}})
	e.qty = e.field(e.orders, Field{Label: "数量", Type: TypeInteger})
	e.status = e.field(e.orders, Field{Label: "状態", Type: TypeSelect, Options: FieldOptions{Choices: []Choice{{Label: "未着手"}, {Label: "完了"}}}})
	e.tags = e.field(e.orders, Field{Label: "タグ", Type: TypeMultiSelect, Options: FieldOptions{Choices: []Choice{{Label: "急ぎ"}, {Label: "大口"}}}})
	e.due = e.field(e.orders, Field{Label: "納期", Type: TypeDate})
	e.at = e.field(e.orders, Field{Label: "受付", Type: TypeDateTime})
	e.owner = e.field(e.orders, Field{Label: "担当", Type: TypeUser, Options: FieldOptions{Notify: true}})
	e.customer = e.field(e.orders, Field{Label: "顧客", Type: TypeRelation, Options: FieldOptions{TargetObjectID: e.customers}})
	sc, err := e.Schema(e.ctx, e.admin, e.app)
	e.ok(err)
	for _, f := range sc.Objects[1].Fields {
		for _, c := range f.Options.Choices {
			e.choices[c.Label] = c.ID
		}
	}
	return e
}

func (e *env) create(obj string, v map[string]any) string {
	e.Helper()
	id, err := e.CreateRecord(e.ctx, e.admin, e.app, obj, v)
	e.ok(err)
	return id
}

func (e *env) get(obj, id string) Record {
	e.Helper()
	p, err := e.GetRecord(e.ctx, e.admin, e.app, obj, id)
	e.ok(err)
	return p.Records[0]
}

func TestRecordRoundTripAndHistory(t *testing.T) {
	e := setupApp(t)
	c := e.create(e.customers, map[string]any{e.name: "山田商店"})
	id := e.create(e.orders, map[string]any{
		e.title: "初回", e.amount: "1234.5", e.qty: json.Number("9007199254740991"),
		e.status: e.choices["完了"], e.tags: []any{e.choices["大口"], e.choices["急ぎ"]},
		e.due: "2026-12-31", e.at: "2026-12-31T09:00:00+09:00", e.owner: e.admin.ID, e.customer: c,
	})
	page, err := e.GetRecord(e.ctx, e.admin, e.app, e.orders, id)
	e.ok(err)
	r := page.Records[0]
	want := map[string]any{
		e.title: "初回", e.amount: "1234.50", e.qty: int64(9007199254740991), e.status: e.choices["完了"],
		e.tags: json.RawMessage(fmt.Sprintf(`["%s","%s"]`, e.choices["急ぎ"], e.choices["大口"])),
		e.due:  "2026-12-31", e.at: "2026-12-31T00:00:00.000Z", e.owner: e.admin.ID, e.customer: c,
	}
	if !reflect.DeepEqual(r.Values, want) || r.Title != "初回" || page.Refs[c] != "山田商店" {
		t.Fatalf("got %+v refs %v", r, page.Refs)
	}

	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, 1, map[string]any{e.title: "改訂", e.amount: "1234.50"}))
	e.code(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, 1, map[string]any{e.title: "古い版"}), CodeConflict)
	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, 2, map[string]any{e.title: "改訂"})) // 変更なし
	if got := e.get(e.orders, id); got.Version != 2 || got.Values[e.qty] != int64(9007199254740991) {
		t.Fatalf("%+v", got)
	}
	e.ok(e.DeleteRecord(e.ctx, e.admin, e.app, e.orders, id, 2))
	h, err := e.History(e.ctx, e.admin, e.app, e.orders, id)
	e.ok(err)
	if len(h) != 3 || h[0].Action != "DELETE" || h[1].Action != "UPDATE" || h[2].Action != "CREATE" {
		t.Fatalf("%+v", h)
	}
	if got := string(h[1].Changes); got != fmt.Sprintf(`{"%s":{"old":"初回","new":"改訂"}}`, e.title) {
		t.Fatalf("実際に変わったセルだけを記録するはず: %s", got)
	}
}

func TestValidation(t *testing.T) {
	e := setupApp(t)
	_, err := e.CreateRecord(e.ctx, e.admin, e.app, e.orders, map[string]any{
		e.amount: "1.234", e.qty: "abc", e.status: "?", e.tags: []any{"?"}, e.due: "2026-02-30", e.at: "きのう", e.owner: "x", e.customer: "x",
	})
	if se := e.code(err, CodeInvalid); len(se.Fields) != 9 {
		t.Fatalf("%v", se.Fields)
	}
	e.create(e.customers, map[string]any{e.name: "A"})
	_, err = e.CreateRecord(e.ctx, e.admin, e.app, e.customers, map[string]any{e.name: "A"})
	if se := e.code(err, CodeInvalid); se.Fields[e.name] == "" {
		t.Fatal(se)
	}
	_, err = e.CreateRecord(e.ctx, e.admin, e.app, e.customers, map[string]any{`x" --`: "A"})
	e.code(err, CodeInvalid)
	var n int
	e.ok(e.apps[e.app].Read(e.ctx, func(tx *sql.Tx) error { return tx.QueryRow("SELECT count(*) FROM record_changes").Scan(&n) }))
	if n != 1 {
		t.Fatalf("失敗した書き込みが変更ログに残っている: %d", n)
	}
}

func TestDecimal(t *testing.T) {
	for in, want := range map[string]string{"0": "0.00", "-0.5": "-0.50", "12": "12.00", "-3.10": "-3.10", "1.2300": "1.23",
		"92233720368547758.07": "92233720368547758.07"} {
		v, err := parseDecimal(in, 2)
		if err != nil || formatDecimal(v.(int64), 2) != want {
			t.Errorf("%s -> %v %v", in, v, err)
		}
	}
	for _, in := range []string{"", "-", ".", "1.", ".5", "1e3", "+1", "--1", "1.234", "92233720368547758.08", "１"} {
		if v, err := parseDecimal(in, 2); err == nil {
			t.Errorf("%q は拒否するはず: %v", in, v)
		}
	}
}

func TestFilterSortSearch(t *testing.T) {
	e := setupApp(t)
	e.create(e.orders, map[string]any{e.title: "100%綿", e.amount: "9", e.status: e.choices["完了"], e.tags: []any{e.choices["急ぎ"]}, e.owner: e.admin.ID})
	e.create(e.orders, map[string]any{e.title: "1000枚", e.amount: "10", e.status: e.choices["未着手"], e.due: "2026-01-01"})
	e.create(e.orders, map[string]any{e.title: "空"})
	titles := func(q RecordQuery) string {
		t.Helper()
		p, err := e.ListRecords(e.ctx, e.admin, e.app, e.orders, q)
		e.ok(err)
		var out []string
		for _, r := range p.Records {
			out = append(out, r.Title)
		}
		if q.Limit == 0 && p.Total != len(out) {
			t.Errorf("total %d != %d", p.Total, len(out))
		}
		return strings.Join(out, ",")
	}
	f := func(field, op string, v any) RecordQuery {
		return RecordQuery{Filters: []Filter{{field, op, v}}, Sort: []Sort{{Field: "createdAt"}, {Field: e.title}}}
	}
	for _, c := range []struct {
		q    RecordQuery
		want string
	}{
		{RecordQuery{}, "空,1000枚,100%綿"},
		{RecordQuery{Sort: []Sort{{Field: e.amount}}}, "100%綿,1000枚,空"}, // 数値順。空は常に最後
		{RecordQuery{Sort: []Sort{{Field: e.amount, Desc: true}}}, "1000枚,100%綿,空"},
		{RecordQuery{Sort: []Sort{{Field: e.status}}}, "1000枚,100%綿,空"}, // 選択肢の定義順
		{RecordQuery{Limit: 1, Offset: 1}, "1000枚"},
		{RecordQuery{Search: "100%"}, "100%綿"}, // % はワイルドカードにならない
		{f(e.title, "starts", "100"), "100%綿,1000枚"},
		{f(e.amount, "gte", "10"), "1000枚"},
		{f(e.amount, "ne", json.Number("9")), "1000枚,空"}, // 空も「9ではない」
		{f(e.tags, "contains", e.choices["急ぎ"]), "100%綿"},
		{f(e.owner, "eq", "@me"), "100%綿"},
		{f(e.due, "empty", nil), "100%綿,空"},
		{f(e.due, "lt", "2026-01-02"), "1000枚"},
	} {
		if got := titles(c.q); got != c.want {
			t.Errorf("%+v = %s, want %s", c.q, got, c.want)
		}
	}
	for _, q := range []RecordQuery{f(e.title, "gt", "a"), f(e.title, "'; DROP TABLE x", "a"), f("zz", "eq", 1), f(e.amount, "gt", "x"),
		f(e.amount, "gt", nil), f(e.tags, "eq", "x"), {Sort: []Sort{{Field: e.tags}}}} {
		if _, err := e.ListRecords(e.ctx, e.admin, e.app, e.orders, q); err == nil {
			t.Errorf("%+v は拒否するはず", q)
		}
	}
}

func TestReferencesBlockDeletion(t *testing.T) {
	e := setupApp(t)
	c := e.create(e.customers, map[string]any{e.name: "A"})
	o := e.create(e.orders, map[string]any{e.title: "1", e.customer: c})
	e.code(e.DeleteRecord(e.ctx, e.admin, e.app, e.customers, c, 1), CodeConflict)
	e.code(e.DeleteObject(e.ctx, e.admin, e.app, e.customers), CodeConflict)
	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, o, 1, map[string]any{e.customer: nil}))
	e.ok(e.DeleteRecord(e.ctx, e.admin, e.app, e.customers, c, 1))
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.customer))
	e.ok(e.DeleteObject(e.ctx, e.admin, e.app, e.customers))
	if got := e.get(e.orders, o); got.Title != "1" {
		t.Fatal(got)
	}
}

func TestSchemaChanges(t *testing.T) {
	e := setupApp(t)
	id := e.create(e.orders, map[string]any{e.title: "同じ", e.status: e.choices["完了"]})
	e.create(e.orders, map[string]any{e.title: "同じ"})
	upd := func(id string, f Field) error {
		_, err := e.UpdateField(e.ctx, e.admin, e.app, e.orders, id, f)
		return err
	}

	e.code(upd(e.title, Field{Label: "件名", Type: TypeText, Unique: true}), CodeConflict) // 重複あり
	e.code(upd(e.title, Field{Label: "件名", Type: TypeInteger}), CodeInvalid)
	keep := Choice{ID: e.choices["未着手"], Label: "未着手"}
	e.code(upd(e.status, Field{Label: "状態", Type: TypeSelect, Options: FieldOptions{Choices: []Choice{keep}}}), CodeConflict) // 使用中
	e.ok(upd(e.status, Field{Label: "進捗", Type: TypeSelect, Options: FieldOptions{Choices: []Choice{keep, {ID: e.choices["完了"], Label: "終了"}}}}))
	if got := e.get(e.orders, id); got.Values[e.status] != e.choices["完了"] {
		t.Fatal("ラベル変更で値が変わった")
	}

	// 既存レコードに空の必須項目があっても、他の項目は編集できる
	req := e.field(e.orders, Field{Label: "必須", Type: TypeText, Required: true})
	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, 1, map[string]any{e.qty: json.Number("1")}))
	e.code(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, 2, map[string]any{req: ""}), CodeInvalid)

	view, err := e.SaveView(e.ctx, e.admin, e.app, e.orders, "", "一覧", ViewConfig{Columns: []string{e.title, e.qty},
		Filters: []Filter{{e.qty, "gt", json.Number("0")}}, Sort: []Sort{{Field: e.qty}}})
	e.ok(err)
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.qty))
	sc, err := e.Schema(e.ctx, e.admin, e.app)
	e.ok(err)
	if v := sc.Objects[1].Views[0]; v.ID != view || len(v.Config.Columns) != 1 || len(v.Config.Filters)+len(v.Config.Sort) != 0 {
		t.Fatalf("削除したフィールドがビューに残っている: %+v", v)
	}
	before := sc.Version
	_, err = e.CreateField(e.ctx, e.admin, e.app, e.orders, Field{Label: "壊", Type: "blob"})
	e.code(err, CodeInvalid)
	if sc, _ = e.Schema(e.ctx, e.admin, e.app); sc.Version != before {
		t.Fatal("失敗した変更で版が進んだ")
	}
}

func TestPermissions(t *testing.T) {
	e := setupApp(t)
	none, member := e.user("none@example.com"), e.user("m@example.com", "member")
	other, err := e.CreateApp(e.ctx, e.admin, AppInput{Name: "人事"})
	e.ok(err)
	role, err := e.SaveRole(e.ctx, e.admin, Role{Name: "販売閲覧", Permissions: []Permission{{e.app, ActionRecordRead}}})
	e.ok(err)
	viewer := e.user("v@example.com", role)

	list := func(a Actor, app string) error {
		_, err := e.Schema(e.ctx, a, app)
		return err
	}
	create := func(a Actor) error {
		_, err := e.CreateRecord(e.ctx, a, e.app, e.customers, map[string]any{e.name: a.Email})
		return err
	}
	e.code(list(none, e.app), CodeForbidden)
	e.ok(list(viewer, e.app))
	e.code(list(viewer, other), CodeForbidden)
	e.code(create(viewer), CodeForbidden)
	e.ok(create(member))
	_, err = e.CreateObject(e.ctx, member, e.app, ObjectInput{Label: "x"})
	e.code(err, CodeForbidden)
	_, err = e.ListUsers(e.ctx, member)
	e.code(err, CodeForbidden)
	_, err = e.CreateBackup(e.ctx, member)
	e.code(err, CodeForbidden)
	if apps, _ := e.ListApps(e.ctx, viewer); len(apps) != 1 || apps[0].CanWrite {
		t.Fatalf("%+v", apps)
	}
}

func TestAccounts(t *testing.T) {
	e := setup(t)
	e.code(e.Setup(e.ctx, e.SetupToken(), "x@example.com", "x", pw), CodeConflict)
	self := UserInput{Email: e.admin.Email, DisplayName: "管理者", RoleIDs: []string{"admin"}}
	e.code(e.UpdateUser(e.ctx, e.admin, e.admin.ID, self), CodeConflict) // 最後の管理者は無効にできない
	self.Active, self.RoleIDs = true, nil
	e.code(e.UpdateUser(e.ctx, e.admin, e.admin.ID, self), CodeConflict)

	u := e.user("u@example.com", "member")
	tok, err := e.Login(e.ctx, "U@example.com ", pw)
	e.ok(err)
	e.ok(e.UpdateUser(e.ctx, e.admin, u.ID, UserInput{Email: u.Email, DisplayName: "u"}))
	_, err = e.Authenticate(e.ctx, tok)
	e.code(err, CodeUnauthorized)
	_, err = e.Login(e.ctx, u.Email, pw)
	e.code(err, CodeUnauthorized)

	for range loginMaxFails {
		_, err = e.Login(e.ctx, e.admin.Email, "wrong")
		e.code(err, CodeUnauthorized)
	}
	_, err = e.Login(e.ctx, e.admin.Email, pw)
	e.code(err, CodeRateLimited)
}

func TestTasksAndNotifications(t *testing.T) {
	e := setupApp(t)
	m, x := e.user("m@example.com", "member"), e.user("x@example.com", "member")
	id, err := e.CreateTask(e.ctx, e.admin, Task{Title: "確認", AssigneeID: &m.ID})
	e.ok(err)
	e.code(e.UpdateTask(e.ctx, x, id, Task{Title: "a", Status: "done", Priority: "low"}), CodeForbidden)
	e.ok(e.UpdateTask(e.ctx, m, id, Task{Title: "確認", Status: "done", Priority: "low", AssigneeID: &m.ID}))
	ns, unread, err := e.ListNotifications(e.ctx, m)
	e.ok(err)
	if len(ns) != 1 || unread != 1 || ns[0].EventType != "task.assigned" {
		t.Fatalf("%+v", ns)
	}
	e.ok(e.MarkRead(e.ctx, x, ns[0].ID)) // 他人の通知は変えられない
	if _, unread, _ = e.ListNotifications(e.ctx, m); unread != 1 {
		t.Fatal("他人が既読にできた")
	}
	e.ok(e.MarkRead(e.ctx, m, ""))
	if _, unread, _ = e.ListNotifications(e.ctx, m); unread != 0 {
		t.Fatal("既読にならない")
	}
	bad := "zz"
	_, err = e.CreateTask(e.ctx, m, Task{Title: "a", AppID: &e.app, TargetObjectID: &e.orders, TargetRecordID: &bad})
	e.code(err, CodeNotFound)
}

func TestOutboxDeliversExactlyOnce(t *testing.T) {
	e := setupApp(t)
	m := e.user("m@example.com", "member")
	id := e.create(e.orders, map[string]any{e.title: "件名A", e.owner: m.ID})
	e.ok(e.UpdateRecord(e.ctx, e.admin, e.app, e.orders, id, 1, map[string]any{e.title: "件名B"})) // 担当は変わらない
	db := e.apps[e.app]
	type row struct{ id, typ, payload string }
	var ev row
	e.ok(db.Read(e.ctx, func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT event_id, event_type, payload FROM outbox").Scan(&ev.id, &ev.typ, &ev.payload)
	}))
	e.ok(e.DrainOutbox(e.ctx))
	// core へ反映した直後、outbox から消す前に落ちた場合を再現する
	e.ok(db.Write(e.ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO outbox (event_id,event_type,payload,created_at) VALUES (?,?,?,?)", ev.id, ev.typ, ev.payload, store.Now())
		return err
	}))
	e.ok(e.DrainOutbox(e.ctx))
	ns, _, err := e.ListNotifications(e.ctx, m)
	e.ok(err)
	if len(ns) != 1 || !strings.Contains(ns[0].Body, "件名A") || ns[0].LinkURL != "#/apps/"+e.app+"/"+e.orders+"/"+id {
		t.Fatalf("%+v", ns)
	}
	var left int
	e.ok(db.Read(e.ctx, func(tx *sql.Tx) error { return tx.QueryRow("SELECT count(*) FROM outbox").Scan(&left) }))
	if left != 0 {
		t.Fatalf("left = %d", left)
	}
}

func TestBackupCanBeOpened(t *testing.T) {
	e := setupApp(t)
	id := e.create(e.customers, map[string]any{e.name: "控え"})
	e.opts.BackupCopyTo = t.TempDir()
	e.ok(os.MkdirAll(filepath.Join(e.backupDir(), "手動保存"), 0o700))
	for _, old := range []string{"20200101T000000Z", "20210101T000000Z"} {
		e.ok(os.MkdirAll(filepath.Join(e.backupDir(), old), 0o700))
	}
	name, err := e.CreateBackup(e.ctx, e.admin)
	e.ok(err)
	entries, _ := os.ReadDir(e.backupDir())
	if len(entries) != 3 { // 2世代 + 自分で作っていないもの
		t.Fatalf("%v", entries)
	}
	restored, err := Open(e.ctx, Options{DataDir: filepath.Join(e.opts.BackupCopyTo, name)})
	e.ok(err)
	defer restored.Close()
	p, err := restored.GetRecord(e.ctx, e.admin, e.app, e.customers, id)
	e.ok(err)
	if p.Records[0].Title != "控え" {
		t.Fatal(p)
	}
}

func TestReopenAndDeleteApp(t *testing.T) {
	e := setupApp(t)
	id := e.create(e.customers, map[string]any{e.name: "永続"})
	e.ok(e.Service.Close())
	s, err := Open(e.ctx, e.opts)
	e.ok(err)
	e.Service = s
	if e.SetupToken() != "" || e.get(e.customers, id).Title != "永続" {
		t.Fatal("再起動後に読めない")
	}
	e.ok(e.DeleteApp(e.ctx, e.admin, e.app))
	_, err = e.Schema(e.ctx, e.admin, e.app)
	e.code(err, CodeNotFound)
	if _, err := os.Stat(filepath.Join(e.opts.DataDir, appPath(e.app))); err != nil {
		t.Fatal("DBファイルは残すはず", err)
	}
}

func TestAppColor(t *testing.T) {
	e := setupApp(t)
	color := func() string {
		apps, err := e.ListApps(e.ctx, e.admin)
		e.ok(err)
		return apps[0].Color
	}
	set := func(a Actor, c *string) error {
		return e.UpdateApp(e.ctx, a, e.app, AppInput{Name: "販売管理", Color: c})
	}
	str := func(s string) *string { return &s }
	if got := color(); got != "" {
		t.Fatalf("初めの色 = %q", got)
	}
	e.ok(set(e.admin, str("#1D63B8")))
	e.ok(set(e.admin, nil)) // 色を指定しない更新では変わらない
	if got := color(); got != "#1d63b8" {
		t.Fatalf("色 = %q", got)
	}
	for _, bad := range []string{"red", "#fff", "#12345g", "#1d63b8;", "#1d63b8\n"} {
		e.code(set(e.admin, &bad), CodeInvalid)
	}
	e.code(set(e.user("m@example.com", "member"), str("#000000")), CodeForbidden)
	e.ok(set(e.admin, str("")))
	if got := color(); got != "" {
		t.Fatalf("標準に戻した色 = %q", got)
	}
	id, err := e.CreateApp(e.ctx, e.admin, AppInput{Name: "人事", Color: str("#6b46b5")})
	e.ok(err)
	apps, err := e.ListApps(e.ctx, e.admin)
	e.ok(err)
	if i := slices.IndexFunc(apps, func(a App) bool { return a.ID == id }); apps[i].Color != "#6b46b5" {
		t.Fatalf("作成時の色 = %+v", apps[i])
	}
}

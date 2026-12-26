package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// dev は開発ブランチを操作する環境。app だけが違い、レコードや構造の操作は本番と同じように行える。
type devEnv struct {
	*env
	id, main string
	takes    map[string]string
}

func (e *env) dev(withData bool) *devEnv {
	e.Helper()
	id, err := e.CreateDevBranch(e.ctx, e.admin, e.app, "改修", withData)
	e.ok(err)
	in := *e
	in.app = e.app + "@" + id
	return &devEnv{&in, id, e.app, map[string]string{}}
}

func (d *devEnv) diff() *SchemaDiff {
	d.Helper()
	x, err := d.DevBranchDiff(d.ctx, d.admin, d.main, d.id, d.takes)
	d.ok(err)
	return x
}

func (d *devEnv) merge() error {
	d.Helper()
	return d.MergeDevBranch(d.ctx, d.admin, d.main, d.id, d.diff().Fingerprint, d.takes)
}

func (e *env) object(id string) *Object {
	e.Helper()
	sc, err := e.Schema(e.ctx, e.admin, e.app)
	e.ok(err)
	o, err := sc.object(id)
	e.ok(err)
	return o
}

func (e *env) change(obj, id string, fn func(*Field)) error {
	e.Helper()
	f, ok := e.object(obj).field(id)
	if !ok {
		e.Fatal("項目がない")
	}
	fn(&f)
	_, err := e.UpdateField(e.ctx, e.admin, e.app, obj, id, f)
	return err
}

// summary は「種類 対象 操作 属性:前>本番>ブランチ」を並べる。
func (d *SchemaDiff) summary() string {
	var out []string
	for _, c := range d.Changes {
		s := c.Kind + " " + c.Name + " " + c.Action
		if c.Conflict != "" {
			s += " !" + c.Conflict
		}
		for _, p := range c.Props {
			s += fmt.Sprintf(" %s:%s>%s>%s", p.Name, p.Base, p.Main, p.Branch)
			if p.Conflict {
				s += "!"
			}
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

// checkIntegrity は、定義と実際の表・索引が一致し、参照が壊れていないことを確かめる。
func (e *env) checkIntegrity() {
	e.Helper()
	db, err := e.Service.app(e.app)
	e.ok(err)
	e.ok(db.Read(e.ctx, func(tx *sql.Tx) error {
		sc, err := loadSchema(e.ctx, tx)
		e.ok(err)
		var want, got []string
		for _, o := range sc.Objects {
			for _, f := range o.Fields {
				want = append(want, o.physical+"."+f.physical+" "+f.Type.sqlType())
				if f.Unique {
					want = append(want, strings.Trim(uniqueIndex(f), `"`))
				}
				if f.Type == TypeRelation {
					target, err := sc.object(f.Options.TargetObjectID)
					e.ok(err)
					want = append(want, o.physical+"."+f.physical+" -> "+target.physical)
				}
			}
		}
		for _, q := range []string{
			"SELECT m.name || '.' || c.name || ' ' || c.type FROM sqlite_master m, pragma_table_info(m.name) c WHERE m.type = 'table' AND m.name LIKE 't\\_%' ESCAPE '\\' AND c.name NOT LIKE '\\_%' ESCAPE '\\'",
			"SELECT name FROM sqlite_master WHERE type = 'index' AND name LIKE 'u\\_%' ESCAPE '\\'",
			"SELECT m.name || '.' || k.\"from\" || ' -> ' || k.\"table\" FROM sqlite_master m, pragma_foreign_key_list(m.name) k WHERE m.type = 'table' AND m.name LIKE 't\\_%' ESCAPE '\\'",
		} {
			rows, err := stringList(e.ctx, tx, q)
			e.ok(err)
			got = append(got, rows...)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(want, got) {
			e.Fatalf("定義と表が違う:\n定義 %v\n実際 %v", want, got)
		}
		bad, err := stringList(e.ctx, tx, "SELECT \"table\" FROM pragma_foreign_key_check UNION ALL SELECT integrity_check FROM pragma_integrity_check WHERE integrity_check <> 'ok'")
		e.ok(err)
		if len(bad) > 0 {
			e.Fatal(bad)
		}
		return nil
	}))
}

func TestDevBranchIsolation(t *testing.T) {
	e := setupApp(t)
	c := e.create(e.customers, map[string]any{e.name: "A社"})
	e.create(e.orders, map[string]any{e.title: "受注", e.customer: c})
	_, err := e.SaveView(e.ctx, e.admin, e.app, e.orders, "", "多い", ViewConfig{Filters: []Filter{{e.qty, "gte", json.Number("5")}}})
	e.ok(err)
	e.branch(e.orders)

	empty, full := e.dev(false), e.dev(true)
	mainSchema, err := e.Schema(e.ctx, e.admin, e.app)
	e.ok(err)
	for _, d := range []*devEnv{empty, full} {
		sc, err := d.Schema(e.ctx, e.admin, d.app)
		e.ok(err)
		if jsonOf(sc.Objects) != jsonOf(mainSchema.Objects) {
			t.Fatalf("構造が違う\n%s\n%s", jsonOf(sc.Objects), jsonOf(mainSchema.Objects))
		}
		d.checkIntegrity()
		if s := d.diff(); len(s.Changes) != 0 {
			t.Fatal(s.summary())
		}
		e.code(d.merge(), CodeConflict) // 変更なし
		if bs, err := d.ListBranches(e.ctx, e.admin, d.app, e.orders); err != nil || len(bs) != 0 {
			t.Fatal("データブランチが複製された", bs, err)
		}
	}
	count := func(app string) int {
		p, err := e.ListRecords(e.ctx, e.admin, app, e.orders, RecordQuery{})
		e.ok(err)
		return p.Total
	}
	if count(empty.app) != 0 || count(full.app) != 1 {
		t.Fatal("複製したレコードの数が違う")
	}
	full.create(e.orders, map[string]any{e.title: "試し", e.owner: e.user("m@example.com", "member").ID})
	if count(e.app) != 1 {
		t.Fatal("本番に影響した")
	}
	e.ok(e.DrainOutbox(e.ctx))
	if ns, _, _ := e.ListNotifications(e.ctx, e.login("m@example.com")); len(ns) != 0 {
		t.Fatal("開発ブランチから通知された")
	}

	// アプリの管理権限がなければ、開発ブランチの中は見えない
	m := e.login("m@example.com")
	_, err = e.ListRecords(e.ctx, m, full.app, e.orders, RecordQuery{})
	e.code(err, CodeForbidden)
	_, err = e.ListDevBranches(e.ctx, m, e.app)
	e.code(err, CodeForbidden)
	e.code(e.MergeDevBranch(e.ctx, m, e.app, full.id, "", nil), CodeForbidden)
	e.code(e.DiscardDevBranch(e.ctx, m, e.app, full.id), CodeForbidden)
	_, err = e.CreateDevBranch(e.ctx, e.admin, full.app, "入れ子", false)
	e.code(err, CodeNotFound)
	app, obj, rec := full.app, e.orders, "x"
	_, err = e.CreateTask(e.ctx, e.admin, Task{Title: "t", AppID: &app, TargetObjectID: &obj, TargetRecordID: &rec})
	e.code(err, CodeNotFound)

	// バックアップと再起動
	name, err := e.CreateBackup(e.ctx, e.admin)
	e.ok(err)
	if _, err := os.Stat(filepath.Join(e.opts.DataDir, "backups", name, appPath(full.app))); err != nil {
		t.Fatal(err)
	}
	e.ok(e.DiscardDevBranch(e.ctx, e.admin, e.app, empty.id))
	e.code(e.DiscardDevBranch(e.ctx, e.admin, e.app, empty.id), CodeConflict)
	if _, err := os.Stat(filepath.Join(e.opts.DataDir, appPath(empty.app))); !os.IsNotExist(err) {
		t.Fatal("ファイルが残っている", err)
	}
	broken := e.dev(false)
	e.ok(e.Service.Close())
	e.ok(os.Remove(filepath.Join(e.opts.DataDir, appPath(broken.app))))
	reopened, err := Open(e.ctx, e.opts) // 壊れた開発ブランチがあっても本番は起動する
	e.ok(err)
	t.Cleanup(func() { reopened.Close() })
	bs, err := reopened.ListDevBranches(e.ctx, e.admin, e.app)
	e.ok(err)
	if len(bs) != 3 || !bs[0].Broken || bs[1].Broken || bs[2].Status != devDiscarded {
		t.Fatalf("%+v", bs)
	}
	if p, err := reopened.ListRecords(e.ctx, e.admin, full.app, e.orders, RecordQuery{}); err != nil || p.Total != 2 {
		t.Fatal(p.Total, err)
	}
	e.ok(reopened.DiscardDevBranch(e.ctx, e.admin, e.app, broken.id))
}

func TestMergeStructure(t *testing.T) {
	e := setupApp(t)
	c := e.create(e.customers, map[string]any{e.name: "A社", e.vip: true})
	o := e.create(e.orders, map[string]any{e.title: "受注", e.customer: c, e.qty: json.Number("3"), e.amount: "10.50",
		e.status: e.choices["完了"], e.tags: []any{e.choices["急ぎ"], e.choices["大口"]}, e.due: "2026-01-02"})
	view, err := e.SaveView(e.ctx, e.admin, e.app, e.orders, "", "数量", ViewConfig{Columns: []string{e.title, e.qty},
		Filters: []Filter{{e.qty, "gte", json.Number("1")}, {e.status, "eq", e.choices["完了"]}}, Sort: []Sort{{Field: e.due}}})
	e.ok(err)
	d := e.dev(false)
	d.create(e.customers, map[string]any{e.name: "試験データ"})

	// ブランチでの変更: 追加・削除・型変更・新しいテーブルと相互の参照
	e.ok(d.UpdateObject(e.ctx, e.admin, d.app, e.orders, ObjectInput{Label: "注文", TitleFieldID: e.title}))
	products, err := d.CreateObject(e.ctx, e.admin, d.app, ObjectInput{Label: "商品"})
	e.ok(err)
	pname := d.field(products, Field{Label: "商品名", Type: TypeText, Unique: true})
	porder := d.field(products, Field{Label: "注文", Type: TypeRelation, Options: FieldOptions{TargetObjectID: e.orders}})
	product := d.field(e.orders, Field{Label: "商品", Type: TypeRelation, Options: FieldOptions{TargetObjectID: products}})
	e.ok(d.DeleteField(e.ctx, e.admin, d.app, e.orders, e.due))
	e.ok(d.change(e.orders, e.qty, func(f *Field) { f.Type, f.Options.Scale = TypeDecimal, 1 }))
	e.ok(d.change(e.orders, e.amount, func(f *Field) { f.Type = TypeText }))
	e.ok(d.change(e.orders, e.tags, func(f *Field) { f.Type = TypeText }))
	e.ok(d.change(e.customers, e.vip, func(f *Field) { f.Type = TypeText }))
	e.ok(d.ReorderFields(e.ctx, e.admin, d.app, e.customers, []string{e.vip, e.name}))
	d.checkIntegrity()

	// その間の本番の変更は残る
	memo := e.field(e.orders, Field{Label: "メモ", Type: TypeText})
	e.ok(e.change(e.orders, e.title, func(f *Field) { f.Label = "タイトル" }))

	if v := e.object(e.orders).Views[0]; len(v.Config.Filters) != 2 {
		t.Fatal("本番のビューが変わった")
	}
	diff := d.diff()
	got := diff.summary()
	for _, line := range []string{
		"object 注文 UPDATE テーブル名:受注>受注>注文 見出しの項目:自動>自動>件名",
		"field 金額 UPDATE 型:小数(2桁)>小数(2桁)>文字列(1行)", "field 数量 UPDATE 型:整数>整数>小数(1桁)",
		"field タグ UPDATE 型:選択(複数)>選択(複数)>文字列(1行)", "field 納期 DELETE", "field 商品 CREATE", "object 商品 CREATE",
		"object 顧客 UPDATE 項目の並び順:名前、VIP>名前、VIP>VIP、名前",
	} {
		if !slices.Contains(strings.Split(got, "\n"), line) {
			t.Errorf("差分にない: %s\n--\n%s", line, got)
		}
	}
	if diff.Blocked+diff.Unresolved != 0 || strings.Contains(got, "メモ") || strings.Contains(got, "ビュー") {
		t.Fatalf("%+v\n%s", diff, got)
	}
	e.ok(d.merge())
	e.checkIntegrity()

	r := e.get(e.orders, o)
	if r.Values[e.qty] != "3.0" || r.Values[e.amount] != "10.50" || r.Values[e.tags] != "急ぎ、大口" || r.Values[product] != nil ||
		r.Values[e.customer] != c || r.Title != "受注" {
		t.Fatalf("%+v", r.Values)
	}
	if e.get(e.customers, c).Values[e.vip] != "はい" {
		t.Fatal("チェックの変換")
	}
	obj := e.object(e.orders)
	if f, ok := obj.field(memo); !ok || f.Label != "メモ" || obj.Label != "注文" {
		t.Fatal("本番の変更が失われた")
	}
	if f, _ := obj.field(e.title); f.Label != "タイトル" {
		t.Fatal("本番の改名が失われた")
	}
	if cu := e.object(e.customers); cu.Fields[0].ID != e.vip {
		t.Fatal("並び順が反映されていない")
	}
	if v := obj.Views[0]; v.ID != view || len(v.Config.Filters) != 2 || len(v.Config.Sort) != 0 {
		t.Fatalf("%+v", v)
	}
	if p, err := e.ListRecords(e.ctx, e.admin, e.app, e.customers, RecordQuery{}); err != nil || p.Total != 1 {
		t.Fatal("ブランチのデータが混ざった", p.Total, err)
	}
	p := e.create(products, map[string]any{pname: "りんご", porder: o})
	e.update(e.orders, o, map[string]any{product: p, e.qty: "4.5"})

	// 型を変える前の履歴は、当時の表示で読める
	h, err := e.History(e.ctx, e.admin, e.app, e.orders, o)
	e.ok(err)
	if s := string(h[1].Changes); !strings.Contains(s, `{"text":"急ぎ、大口"}`) || !strings.Contains(s, `{"text":"10.50"}`) || !strings.Contains(string(h[0].Changes), `"old":"3.0","new":"4.5"`) {
		t.Fatalf("%s\n%s", h[0].Changes, h[1].Changes)
	}
	bs, err := e.ListDevBranches(e.ctx, e.admin, e.app)
	e.ok(err)
	if bs[0].Status != devMerged || !strings.Contains(string(bs[0].Summary), "納期") {
		t.Fatalf("%+v", bs[0])
	}
	_, err = d.Schema(e.ctx, e.admin, d.app)
	e.code(err, CodeNotFound)
}

func TestStructureConflicts(t *testing.T) {
	e := setupApp(t)
	d := e.dev(false)
	rename := func(x *env, id, label string) {
		x.Helper()
		x.ok(x.change(e.orders, id, func(f *Field) { f.Label = label }))
	}
	addChoice := func(x *env, id, label string) {
		x.Helper()
		x.ok(x.change(e.orders, id, func(f *Field) { f.Options.Choices = append(f.Options.Choices, Choice{Label: label}) }))
	}
	// 名前の競合、同じ変更、選択肢の両立する追加と両立しない追加
	rename(d.env, e.title, "ブランチ名")
	rename(e, e.title, "本番名")
	rename(d.env, e.due, "期限")
	rename(e, e.due, "期限")
	addChoice(d.env, e.status, "保留")
	addChoice(e, e.status, "中止")
	addChoice(d.env, e.tags, "新規")
	addChoice(e, e.tags, "新規")
	// 削除と変更
	e.ok(d.DeleteField(e.ctx, e.admin, d.app, e.orders, e.qty))
	rename(e, e.qty, "個数")
	rename(d.env, e.at, "受付日時")
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.at))

	keys := map[string]string{"title": "field:" + e.title + "/label", "tags": "field:" + e.tags + "/choices", "qty": "field:" + e.qty, "at": "field:" + e.at}
	x := d.diff()
	if x.Unresolved != 4 || strings.Contains(x.summary(), "期限") || !strings.Contains(x.summary(), "選択肢:未着手、完了、中止>未着手、完了、中止>未着手、完了、保留、中止") {
		t.Fatalf("%d\n%s", x.Unresolved, x.summary())
	}
	e.code(d.merge(), CodeConflict)
	d.takes = map[string]string{keys["title"]: "branch", keys["tags"]: "main", keys["qty"]: "branch", keys["at"]: "branch"}
	if x := d.diff(); x.Unresolved != 1 { // 本番で削除された項目への変更は、取り下げしかできない
		t.Fatal(x.Unresolved)
	}
	d.takes[keys["at"]] = "main"
	seen := d.diff()
	if seen.Unresolved != 0 || seen.Blocked != 0 {
		t.Fatalf("%+v", seen)
	}
	rename(e, e.amount, "合計") // 確認した後に本番が変わった
	e.code(e.MergeDevBranch(e.ctx, e.admin, e.app, d.id, seen.Fingerprint, d.takes), CodeConflict)
	e.ok(d.merge())
	e.checkIntegrity()
	o := e.object(e.orders)
	labels := strings.Join(mapped(o.Fields, func(f Field) string { return f.Label }), ",")
	if labels != "ブランチ名,合計,状態,タグ,期限,担当,顧客" {
		t.Fatal(labels)
	}
	if f, _ := o.field(e.status); len(f.Options.Choices) != 4 {
		t.Fatalf("%+v", f.Options.Choices)
	}
}

func TestStructureBlockers(t *testing.T) {
	e := setupApp(t)
	for i, title := range []string{"1", "二", "1", "3"} {
		e.create(e.customers, map[string]any{e.name: fmt.Sprint(i)})
		e.create(e.orders, map[string]any{e.title: title, e.status: e.choices["完了"]})
	}
	d := e.dev(false)
	blocked := func(want string) {
		t.Helper()
		x := d.diff()
		if x.Blocked == 0 || !strings.Contains(jsonOf(x), want) {
			t.Fatalf("「%s」がない: %s", want, jsonOf(x))
		}
		e.code(d.merge(), CodeConflict)
	}
	fix := func() { // ブランチを作り直して次の確認に移る
		t.Helper()
		e.ok(e.DiscardDevBranch(e.ctx, e.admin, e.app, d.id))
		d = e.dev(false)
	}
	e.ok(d.change(e.orders, e.title, func(f *Field) { f.Type = TypeInteger }))
	blocked("1件の値を変換できません。例: 「二」(整数を入力してください)")
	fix()
	e.ok(d.change(e.orders, e.title, func(f *Field) { f.Unique = true }))
	blocked("重複した値が1種類")
	fix()
	e.ok(d.change(e.orders, e.status, func(f *Field) { f.Options.Choices = f.Options.Choices[:1] }))
	blocked("選択肢「完了」は4件のレコードで使用中")
	fix()
	// 本番で追加された参照の、参照先を削除する
	e.ok(d.DeleteField(e.ctx, e.admin, d.app, e.orders, e.customer))
	e.ok(d.DeleteObject(e.ctx, e.admin, d.app, e.customers))
	ref := e.field(e.orders, Field{Label: "紹介元", Type: TypeRelation, Options: FieldOptions{TargetObjectID: e.customers}})
	blocked("「紹介元」が参照しているテーブルがなくなります")
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, ref))
	if x := d.diff(); x.Blocked != 0 || !strings.Contains(jsonOf(x), "4件のレコードが失われます") {
		t.Fatal(jsonOf(x))
	}
	b := e.branch(e.customers) // データブランチが使っている間は反映できない
	blocked("データブランチ「改定」が未完了です")
	e.ok(b.status(statusDiscarded))
	e.ok(d.merge())
	e.checkIntegrity()

	d = e.dev(false)
	b = e.branch(e.orders)
	b.add(map[string]any{e.title: "7", e.amount: "1.25"})
	e.ok(d.change(e.orders, e.amount, func(f *Field) { f.Options.Scale = 3 }))
	blocked("データブランチ「改定」で「金額」を変更中です")
	e.ok(b.merge())
	e.ok(d.merge())
	// 完了したデータブランチは、反映した時の値のまま見える
	if x := jsonOf(b.diff()); !strings.Contains(x, `{"text":"1.25"}`) {
		t.Fatal(x)
	}

	// 本番では、値の変換を伴う変更はできない
	e.code(e.change(e.orders, e.amount, func(f *Field) { f.Type = TypeText }), CodeInvalid)
	d = e.dev(true)
	e.code(d.change(e.orders, e.owner, func(f *Field) { f.Type = TypeText }), CodeConflict)
	e.code(d.change(e.orders, e.title, func(f *Field) { f.Type = TypeDate }), CodeConflict)
}

func TestDataBranchAfterConversion(t *testing.T) {
	e := setupApp(t)
	o := e.create(e.orders, map[string]any{e.title: "A", e.qty: json.Number("1")})
	b := e.branch(e.orders)
	e.update(e.orders, o, map[string]any{e.qty: json.Number("2")})
	d := e.dev(false)
	e.ok(d.change(e.orders, e.qty, func(f *Field) { f.Type = TypeText }))
	e.ok(d.merge())
	b.edit(o, map[string]any{e.qty: "三"}) // 変換後の値「2」を見て編集している
	if x := b.diff(); x.Conflicts != 0 || x.Entries[0].Cells[0].Base != "2" {
		t.Fatal(jsonOf(x))
	}
	e.update(e.orders, o, map[string]any{e.qty: "9"})
	if x := b.diff(); x.Conflicts != 1 {
		t.Fatal(jsonOf(x))
	}
}

func TestRestoreApp(t *testing.T) {
	e := setupApp(t)
	o := e.create(e.orders, map[string]any{e.title: "A", e.qty: json.Number("1"), e.due: "2026-01-01"})
	d := e.dev(false)
	e.ok(d.DeleteField(e.ctx, e.admin, d.app, e.orders, e.due))
	e.ok(d.merge())
	later := e.create(e.orders, map[string]any{e.title: "後から"})
	ps, err := e.ListRestorePoints(e.ctx, e.admin, e.app)
	e.ok(err)
	if len(ps) != 1 || ps[0].Branch != "改修" || ps[0].Kind != pointMerge {
		t.Fatalf("%+v", ps)
	}
	db, err := e.Service.app(e.app)
	e.ok(err)
	e.ok(db.Read(e.ctx, func(tx *sql.Tx) error { // 読み取り中でも復元でき、読み取り側は元の内容を見続ける
		var n int
		e.ok(tx.QueryRow("SELECT count(*) FROM record_changes").Scan(&n))
		e.ok(e.RestoreApp(e.ctx, e.admin, e.app, ps[0].Name))
		var again int
		e.ok(tx.QueryRow("SELECT count(*) FROM record_changes").Scan(&again))
		if n != again {
			t.Error("読み取り中の内容が変わった")
		}
		return nil
	}))
	e.checkIntegrity()
	if e.get(e.orders, o).Values[e.due] != "2026-01-01" {
		t.Fatal("値が戻っていない")
	}
	_, err = e.GetRecord(e.ctx, e.admin, e.app, e.orders, later)
	e.code(err, CodeNotFound)
	e.update(e.orders, o, map[string]any{e.title: "B"}) // 復元後も書き込める
	ps, err = e.ListRestorePoints(e.ctx, e.admin, e.app)
	e.ok(err)
	i := slices.IndexFunc(ps, func(p RestorePoint) bool { return p.Kind == pointRestore })
	e.ok(e.RestoreApp(e.ctx, e.admin, e.app, ps[i].Name)) // 復元そのものも取り消せる
	e.get(e.orders, later)
	if _, ok := e.object(e.orders).field(e.due); ok {
		t.Fatal("復元前の構造に戻っていない")
	}
	ps, err = e.ListRestorePoints(e.ctx, e.admin, e.app)
	e.ok(err)
	if len(ps) != 2 { // BackupKeep
		t.Fatalf("%+v", ps)
	}
	for _, bad := range []string{"../../core.db", "x", "20260101T000000Z_merge_" + d.id + ".db"} {
		e.code(e.RestoreApp(e.ctx, e.admin, e.app, bad), CodeNotFound)
	}
	e.ok(e.Service.Close())
	again, err := Open(e.ctx, e.opts)
	e.ok(err)
	again.Close()
}

func TestConvert(t *testing.T) {
	sel := FieldOptions{Choices: []Choice{{ID: "a", Label: "赤"}, {ID: "b", Label: "青"}}}
	f := func(t FieldType, o ...FieldOptions) Field {
		if len(o) > 0 {
			return Field{Type: t, Options: o[0]}
		}
		return Field{Type: t}
	}
	dec := func(n int) Field { return f(TypeDecimal, FieldOptions{Scale: n}) }
	const bad = "失敗"
	for _, x := range []struct {
		from, to  Field
		raw, want any
	}{
		{f(TypeText), f(TypeInteger), " 12 ", int64(12)}, {f(TypeText), f(TypeInteger), "12.00", int64(12)}, {f(TypeText), f(TypeInteger), "12.5", bad},
		{f(TypeText), f(TypeInteger), "1,234", bad}, {f(TypeText), dec(2), "1.5", int64(150)}, {f(TypeText), dec(2), "1.555", bad},
		{f(TypeText), f(TypeDate), "2026/1/5", "2026-01-05"}, {f(TypeText), f(TypeDate), "2026-02-30", bad},
		{f(TypeText), f(TypeSelect, sel), "赤", "a"}, {f(TypeText), f(TypeSelect, sel), "緑", bad}, {f(TypeText), f(TypeMultiSelect, sel), "青、赤", `["a","b"]`},
		{f(TypeText), f(TypeBoolean), "はい", int64(1)}, {f(TypeText), f(TypeBoolean), "たぶん", bad}, {f(TypeText), f(TypeInteger), "  ", nil},
		{f(TypeLongText), f(TypeText), "a\nb", bad}, {f(TypeInteger), dec(2), int64(-3), int64(-300)}, {dec(2), f(TypeInteger), int64(1200), int64(12)},
		{dec(2), f(TypeInteger), int64(1250), bad}, {dec(2), dec(4), int64(-5), int64(-500)}, {dec(3), dec(1), int64(1500), int64(15)}, {dec(3), dec(1), int64(1501), bad},
		{f(TypeSelect, sel), f(TypeMultiSelect, sel), "b", `["b"]`}, {f(TypeMultiSelect, sel), f(TypeSelect, sel), `["b"]`, "b"},
		{f(TypeMultiSelect, sel), f(TypeSelect, sel), `["a","b"]`, bad}, {f(TypeSelect, sel), f(TypeText), "a", "赤"}, {f(TypeBoolean), f(TypeText), nil, "いいえ"},
		{f(TypeInteger), f(TypeText), nil, nil},
	} {
		got, err := convert(x.from, x.to, x.raw)
		if err != nil {
			got = bad
		}
		if got != x.want {
			t.Errorf("%s -> %s: %v = %v, want %v (%v)", x.from.Type, x.to.Type, x.raw, got, x.want, err)
		}
	}
}

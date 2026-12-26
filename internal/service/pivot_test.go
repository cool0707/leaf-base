package service

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFold(t *testing.T) {
	for _, c := range [][2]string{{"ＡＢＣ１２", "abc12"}, {"ﾃｽﾄ", "てすと"}, {"ガﾞ", "が\u3099"}, {"Ünicode", "ünicode"}, {"㈱タナカ", "(株)たなか"}, {"ﾊﾞｽ", "ばす"}} {
		if got := fold(c[0]); got != c[1] {
			t.Errorf("fold(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func (e *env) list(q RecordQuery) string {
	e.Helper()
	p, err := e.ListRecords(e.ctx, e.admin, e.app, e.orders, q)
	e.ok(err)
	out := []string{}
	for _, r := range p.Records {
		out = append(out, r.Title)
	}
	return strings.Join(out, ",")
}

func TestSearchSeesDisplayedValues(t *testing.T) {
	e := setupApp(t)
	e.user("other@example.com") // 名前はメールアドレスと同じ
	users, err := e.ListUserRefs(e.ctx)
	e.ok(err)
	i := slices.IndexFunc(users, func(u UserRef) bool { return u.ID != e.admin.ID })
	other := users[i]
	acme := e.create(e.customers, map[string]any{e.name: "㈱アクメ"})
	e.create(e.orders, map[string]any{e.title: "Ａ棟の机", e.amount: "1234.5", e.qty: json.Number("780"), e.status: e.choices["完了"], e.tags: []any{e.choices["急ぎ"]}, e.customer: acme, e.owner: other.ID})
	e.create(e.orders, map[string]any{e.title: "B棟のイス", e.due: "2026-04-05", e.status: e.choices["未着手"], e.owner: e.admin.ID})
	both := "B棟のイス,Ａ棟の机"
	for q, want := range map[string]string{
		"a棟": "Ａ棟の机", "いす": "B棟のイス", "ｲｽ b": "B棟のイス", "棟　机": "Ａ棟の机", "机 イス": "", "78": "Ａ棟の机", "1,234.50": "Ａ棟の机",
		"完了": "Ａ棟の机", "急ぎ": "Ａ棟の机", "あくめ": "Ａ棟の机", "(株) 完了": "Ａ棟の机", "2026/4": "", "2026/04": "B棟のイス", "2026-04": "B棟のイス",
		"管理者": "B棟のイス", other.DisplayName: "Ａ棟の机", "  ": both, "%": "", "_": "",
	} {
		if got := e.list(RecordQuery{Search: q}); got != want {
			t.Errorf("検索 %q = %q, want %q", q, got, want)
		}
	}
	for _, c := range []struct {
		f    Filter
		want string
	}{
		{Filter{e.title, "contains", "ｲｽ"}, "B棟のイス"},
		{Filter{e.title, "starts", "b棟"}, "B棟のイス"},
		{Filter{e.title, "in", []any{"Ａ棟の机", "ない"}}, "Ａ棟の机"},
		{Filter{e.due, "in", []any{nil}}, "Ａ棟の机"},
		{Filter{e.due, "in", []any{nil, "2026-04-05"}}, both},
		{Filter{e.qty, "in", []any{"780"}}, "Ａ棟の机"},
		{Filter{e.amount, "in", []any{"1234.50"}}, "Ａ棟の机"},
		{Filter{e.status, "in", []any{e.choices["完了"], e.choices["未着手"]}}, both},
		{Filter{e.tags, "in", []any{e.choices["急ぎ"], e.choices["大口"]}}, "Ａ棟の机"},
		{Filter{e.tags, "in", []any{e.choices["大口"], nil}}, "B棟のイス"},
		{Filter{e.tags, "eq", []any{e.choices["急ぎ"]}}, "Ａ棟の机"},
		{Filter{e.owner, "in", []any{"@me"}}, "B棟のイス"},
	} {
		if got := e.list(RecordQuery{Filters: []Filter{c.f}}); got != c.want {
			t.Errorf("%+v = %q, want %q", c.f, got, c.want)
		}
	}
	for _, f := range []Filter{{e.title, "in", nil}, {e.title, "in", []any{}}, {e.title, "in", "x"}, {e.status, "in", []any{"x"}}, {e.tags, "in", []any{"x"}}} {
		if _, err := e.ListRecords(e.ctx, e.admin, e.app, e.orders, RecordQuery{Filters: []Filter{f}}); err == nil {
			t.Errorf("%+v は拒否するはず", f)
		}
	}
	// ユーザーは名前順、参照は見出し順
	names := []string{"管理者", other.DisplayName}
	want := "B棟のイス,Ａ棟の机"
	if names[0] > names[1] {
		want = "Ａ棟の机,B棟のイス"
	}
	if got := e.list(RecordQuery{Sort: []Sort{{Field: e.owner}}}); got != want {
		t.Errorf("ユーザー順: %s", got)
	}
	e.create(e.orders, map[string]any{e.title: "C", e.customer: e.create(e.customers, map[string]any{e.name: "あ"})})
	if got := e.list(RecordQuery{Sort: []Sort{{Field: e.customer}}}); got != "C,Ａ棟の机,B棟のイス" {
		t.Errorf("参照順: %s", got)
	}
	// 自分のテーブルへの参照でも、参照先の見出しで並ぶ
	parent := e.field(e.orders, Field{Label: "親", Type: TypeRelation, Options: FieldOptions{TargetObjectID: e.orders}})
	id := e.create(e.orders, map[string]any{e.title: "Z"})
	e.create(e.orders, map[string]any{e.title: "子1", parent: id})
	e.create(e.orders, map[string]any{e.title: "子2", parent: e.create(e.orders, map[string]any{e.title: "Y"})})
	if got := e.list(RecordQuery{Sort: []Sort{{Field: parent}}, Limit: 2}); got != "子2,子1" {
		t.Errorf("自分のテーブルへの参照順: %s", got)
	}
	if got := e.list(RecordQuery{Search: "z"}); got != "子1,Z" {
		t.Errorf("参照先の見出しで検索: %s", got)
	}

	groups, err := e.SearchApp(e.ctx, e.admin, e.app, "アクメ")
	e.ok(err)
	if len(groups) != 2 || groups[0].Label != "顧客" || groups[0].Hits[0].Title != "㈱アクメ" || groups[1].Hits[0].Title != "Ａ棟の机" {
		t.Errorf("全体の検索: %+v", groups)
	}
	groups, err = e.SearchApp(e.ctx, e.admin, e.app, "棟 急ぎ")
	e.ok(err)
	if len(groups) != 1 || groups[0].Hits[0].Field != "タグ" || groups[0].Hits[0].Text != "急ぎ" {
		t.Errorf("一致した項目: %+v", groups)
	}
	groups, err = e.SearchApp(e.ctx, e.admin, e.app, "Ａ棟 アクメ") // 参照先の名前で一致したことも分かる
	e.ok(err)
	if len(groups) != 1 || groups[0].Hits[0].Text != "㈱アクメ" {
		t.Errorf("参照で一致した項目: %+v", groups)
	}
	groups, err = e.SearchApp(e.ctx, e.admin, e.app, "Ａ棟 "+other.DisplayName)
	e.ok(err)
	if len(groups) != 1 || groups[0].Hits[0].Field != "担当" {
		t.Errorf("担当で一致した項目: %+v", groups)
	}
}

func (r PivotResult) String() string {
	out := []string{}
	for _, c := range r.Cells {
		out = append(out, fmt.Sprintf("%v%v=%v", r.Rows[c.Row], r.Columns[c.Column], c.Values))
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func TestPivot(t *testing.T) {
	e := setupApp(t)
	done, todo := e.choices["完了"], e.choices["未着手"]
	add := func(title, amount, status, due string, qty any) string {
		return e.create(e.orders, map[string]any{e.title: title, e.amount: amount, e.status: status, e.due: due, e.qty: qty})
	}
	add("a", "10.10", done, "2026-03-31", json.Number("5"))
	add("b", "0.05", done, "2026-04-01", json.Number("-5"))
	last := add("a", "-3", todo, "2026-04-30", json.Number("15"))
	add("c", "", todo, "", nil)
	pivot := func(q RecordQuery, p PivotConfig) PivotResult {
		t.Helper()
		r, err := e.Pivot(e.ctx, e.admin, e.app, e.orders, q, p)
		e.ok(err)
		for _, heads := range [][][]any{r.Rows, r.Columns} { // 同じ見出しが2つあると、画面が値を見つけられない
			seen := map[string]bool{}
			for _, path := range heads {
				if key := jsonOf(path); seen[key] {
					t.Errorf("見出しの重複: %v", heads)
				} else {
					seen[key] = true
				}
			}
		}
		return r
	}
	check := func(what string, r PivotResult, want string) {
		t.Helper()
		got := strings.NewReplacer(done, "完了", todo, "未着手").Replace(r.String())
		sorted := func(s string) string {
			cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"), "] [")
			slices.Sort(cells)
			return strings.Join(cells, "|")
		}
		if sorted(got) != sorted(want) {
			t.Errorf("%s:\n got %s\nwant %s", what, got, want)
		}
	}
	check("件数だけ", pivot(RecordQuery{}, PivotConfig{}), "[][]=[4]")
	check("合計と平均", pivot(RecordQuery{}, PivotConfig{Rows: []PivotAxis{{Field: e.status}}, Values: []PivotValue{{e.amount, "sum"}, {e.amount, "avg"}, {e.amount, "count"}, {e.title, "distinct"}}}),
		"[][]=[7.15 2.3833 3 3] [完了][]=[10.15 5.0750 2 2] [未着手][]=[-3.00 -3.0000 1 2]")
	check("月ごと", pivot(RecordQuery{}, PivotConfig{Rows: []PivotAxis{{Field: e.due, Unit: "month"}}, Columns: []PivotAxis{{Field: e.status}}, Values: []PivotValue{{e.qty, "sum"}}}),
		"[2026-03][]=[5] [2026-03][完了]=[5] [2026-04][]=[10] [2026-04][完了]=[-5] [2026-04][未着手]=[15] [<nil>][]=[<nil>] [<nil>][未着手]=[<nil>] [][]=[15] [][完了]=[0] [][未着手]=[15]")
	check("年度と最小・最大", pivot(RecordQuery{Filters: []Filter{{e.due, "not_empty", nil}}}, PivotConfig{Rows: []PivotAxis{{Field: e.due, Unit: "fiscal"}}, Values: []PivotValue{{e.due, "min"}, {e.due, "max"}, {e.amount, "min"}}}),
		"[2025][]=[2026-03-31 2026-03-31 10.10] [2026][]=[2026-04-01 2026-04-30 -3.00] [][]=[2026-03-31 2026-04-30 -3.00]")
	check("幅", pivot(RecordQuery{Search: "a"}, PivotConfig{Rows: []PivotAxis{{Field: e.qty, Step: "10"}}}), "[0][]=[1] [10][]=[1] [][]=[2]")
	check("負の幅", pivot(RecordQuery{Search: "b"}, PivotConfig{Rows: []PivotAxis{{Field: e.qty, Step: "10"}}}), "[-10][]=[1] [][]=[1]")
	check("2段", pivot(RecordQuery{Filters: []Filter{{e.status, "eq", done}}}, PivotConfig{Rows: []PivotAxis{{Field: e.status}, {Field: e.title}}}), "[][]=[2] [完了 a][]=[1] [完了 b][]=[1] [完了][]=[2]")
	check("該当なし", pivot(RecordQuery{Search: "なし"}, PivotConfig{Rows: []PivotAxis{{Field: e.title}}}), "")

	// 64ビットに収まらない合計
	const big = 9007199254740991
	for range 3 {
		e.create(e.orders, map[string]any{e.title: "大", e.qty: json.Number(fmt.Sprint(big)), e.amount: "90000000000000000"})
	}
	check("大きな値", pivot(RecordQuery{Search: "大"}, PivotConfig{Values: []PivotValue{{e.qty, "sum"}, {e.amount, "sum"}}}), "[][]=[27021597764222973 270000000000000000.00]")

	// ブランチの変更を反映した値で集計し、削除予定は数えない
	b := e.branch(e.orders)
	b.edit(last, map[string]any{e.qty: json.Number("100")})
	check("ブランチ", pivot(RecordQuery{BranchID: b.id, Filters: []Filter{{e.status, "eq", todo}}}, PivotConfig{Values: []PivotValue{{e.qty, "sum"}}}), "[][]=[100]")
	e.ok(e.DeleteBranchRecord(e.ctx, e.admin, e.app, e.orders, b.id, last, b.rec(last).Version))
	check("削除予定", pivot(RecordQuery{BranchID: b.id, Filters: []Filter{{e.status, "eq", todo}}}, PivotConfig{}), "[][]=[1]")

	for _, p := range []PivotConfig{
		{Rows: []PivotAxis{{Field: "x"}}}, {Rows: []PivotAxis{{Field: e.title, Unit: "month"}}}, {Rows: []PivotAxis{{Field: e.due, Unit: "x"}}},
		{Rows: []PivotAxis{{Field: e.qty, Step: "0"}}}, {Rows: []PivotAxis{{Field: e.qty, Step: "x"}}}, {Rows: []PivotAxis{{Field: e.title}}, Columns: []PivotAxis{{Field: e.title}}},
		{Values: []PivotValue{{e.title, "sum"}}}, {Values: []PivotValue{{"", "sum"}}}, {Values: []PivotValue{{e.qty, "x"}}}, {Show: "x"}, {Order: "x"},
	} {
		if _, err := e.Pivot(e.ctx, e.admin, e.app, e.orders, RecordQuery{}, p); err == nil {
			t.Errorf("%+v は拒否するはず", p)
		}
	}
}

func TestPeriod(t *testing.T) {
	d := func(s string) time.Time { v, _ := time.Parse(time.DateOnly, s); return v }
	for _, c := range [][3]string{{"fiscal", "2026-03-31", "2025"}, {"fiscal", "2026-04-01", "2026"}, {"fiscal", "2026-05-31", "2026"}, {"quarter", "2026-12-01", "2026-Q4"},
		{"week", "2026-12-27", "2026-12-21"}, {"week", "2026-12-21", "2026-12-21"}, {"month", "2026-12-21", "2026-12"}, {"year", "2026-12-21", "2026"}, {"day", "2026-12-21", "2026-12-21"}} {
		if got := period(c[0], d(c[1])); got != c[2] {
			t.Errorf("%s %s = %s, want %s", c[0], c[1], got, c[2])
		}
	}
}

func TestFieldValues(t *testing.T) {
	e := setupApp(t)
	x, y := e.create(e.customers, map[string]any{e.name: "乙"}), e.create(e.customers, map[string]any{e.name: "丙"})
	e.create(e.orders, map[string]any{e.title: "い", e.qty: json.Number("2"), e.tags: []any{e.choices["急ぎ"], e.choices["大口"]}, e.customer: x, e.status: e.choices["完了"]})
	e.create(e.orders, map[string]any{e.title: "い", e.qty: json.Number("10"), e.tags: []any{e.choices["大口"]}, e.customer: y, e.status: e.choices["未着手"]})
	e.create(e.orders, map[string]any{e.title: "あ"})
	values := func(field, contains string, q RecordQuery) string {
		t.Helper()
		r, err := e.FieldValues(e.ctx, e.admin, e.app, e.orders, field, contains, q)
		e.ok(err)
		out := []string{}
		for _, v := range r.Values {
			s := fmt.Sprint(v.Value)
			for label, id := range e.choices {
				s = strings.ReplaceAll(s, id, label)
			}
			if name := r.Refs[s]; name != "" {
				s = name
			}
			out = append(out, fmt.Sprintf("%s:%d", s, v.Count))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ field, contains, want string }{
		{e.title, "", "あ:1 い:2"}, {e.title, "ア", "あ:1"}, {e.qty, "", "2:1 10:1 <nil>:1"}, {e.tags, "", "大口:2 急ぎ:1 <nil>:1"},
		{e.status, "", "未着手:1 完了:1 <nil>:1"}, {e.customer, "", "丙:1 乙:1 <nil>:1"}, {e.customer, "乙", "乙:1"},
	} {
		if got := values(c.field, c.contains, RecordQuery{}); got != c.want && c.field != e.tags {
			t.Errorf("%s = %s, want %s", e.label(c.field), got, c.want)
		} else if c.field == e.tags && (!strings.HasPrefix(got, "大口:2") || !strings.Contains(got, "急ぎ:1") || !strings.Contains(got, "<nil>:1")) {
			t.Errorf("タグ = %s", got)
		}
	}
	if got := values(e.title, "", RecordQuery{Filters: []Filter{{e.qty, "gt", "5"}}}); got != "い:1" {
		t.Errorf("絞り込み中: %s", got)
	}
}

func TestViewLook(t *testing.T) {
	e := setupApp(t)
	parent := e.field(e.orders, Field{Label: "親", Type: TypeRelation, Options: FieldOptions{TargetObjectID: e.orders}})
	cfg := ViewConfig{Columns: []string{e.title}, Filters: []Filter{{e.status, "in", []any{e.choices["完了"], nil}}}, Mode: viewPivot, Pinned: []string{e.title, e.qty}, Widths: map[string]int{e.qty: 120},
		Card:  &CardConfig{Group: e.status},
		WBS:   &WBSConfig{Start: e.due, End: e.due, Progress: e.qty, Tree: parent, Depends: parent, Scale: "day", Line: true},
		Pivot: &PivotConfig{Rows: []PivotAxis{{Field: e.due, Unit: "month"}, {Field: e.qty, Step: "10"}}, Columns: []PivotAxis{{Field: e.status}}, Values: []PivotValue{{Fn: "count"}, {e.qty, "sum"}}, Show: "row", Heat: true}}
	id, err := e.SaveView(e.ctx, e.admin, e.app, e.orders, "", "全部", cfg)
	e.ok(err)
	view := func() ViewConfig { return find(e.object(e.orders).Views, id, viewID).Config }
	if got, want := jsonOf(view()), jsonOf(cfg); got != want {
		t.Errorf("保存した内容:\n got %s\nwant %s", got, want)
	}
	if got := describeView(e.object(e.orders), cfg); !strings.Contains(got, "状態が「完了・空」のいずれか") || !strings.Contains(got, "行 納期(月)、数量(10ごと)、列 状態、値 レコード数・数量の合計、行の割合、色分け") {
		t.Error(got)
	}
	for _, bad := range []ViewConfig{{Mode: "x"}, {Pinned: []string{"x"}}, {Widths: map[string]int{e.qty: 1}}, {Widths: map[string]int{"x": 100}}, {Card: &CardConfig{Group: e.title}},
		{WBS: &WBSConfig{Start: e.title}}, {WBS: &WBSConfig{Depends: e.customer}}, {WBS: &WBSConfig{Scale: "x"}}, {Pivot: &PivotConfig{Values: []PivotValue{{e.title, "sum"}}}}} {
		if _, err := e.SaveView(e.ctx, e.admin, e.app, e.orders, "", "x", bad); err == nil {
			t.Errorf("%s は拒否するはず", jsonOf(bad))
		}
	}
	// 項目を消すと、その項目を使う設定だけが外れる
	e.ok(e.DeleteField(e.ctx, e.admin, e.app, e.orders, e.qty))
	got := view()
	if len(got.Pinned) != 1 || len(got.Widths) != 0 || got.WBS.Progress != "" || got.WBS.Start != e.due || len(got.Pivot.Rows) != 1 || len(got.Pivot.Values) != 1 || got.Card.Group != e.status {
		t.Errorf("削除後: %s", jsonOf(got))
	}
}

func TestChoiceColors(t *testing.T) {
	e := setupApp(t)
	d := e.dev(false)
	paint := func(app, label, color string) {
		t.Helper()
		f := func() Field {
			sc, err := e.Schema(e.ctx, e.admin, app)
			e.ok(err)
			o, err := sc.object(e.orders)
			e.ok(err)
			f, _ := o.field(e.status)
			return f
		}()
		for i := range f.Options.Choices {
			if f.Options.Choices[i].Label == label {
				f.Options.Choices[i].Color = color
			}
		}
		_, err := e.UpdateField(e.ctx, e.admin, app, e.orders, e.status, f)
		if color == "x" {
			e.code(err, CodeInvalid)
			return
		}
		e.ok(err)
	}
	paint(e.app, "完了", "x")
	paint(e.app, "完了", "green")
	paint(d.app, "未着手", "red")
	e.ok(d.merge())
	f, _ := e.object(e.orders).field(e.status)
	if got := jsonOf(f.Options.Choices); !strings.Contains(got, `"未着手","color":"red"`) || !strings.Contains(got, `"完了","color":"green"`) {
		t.Error(got)
	}
}

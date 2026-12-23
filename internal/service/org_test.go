package service

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func (e *env) dep(parent, level, name string) string {
	e.Helper()
	id, err := e.SaveDepartment(e.ctx, e.admin, Department{ParentID: parent, LevelID: level, Name: name})
	e.ok(err)
	return id
}

// path は部署を「局/部/課」の形にする。
func (e *env) path(id string) string {
	e.Helper()
	o, err := e.Org(e.ctx)
	e.ok(err)
	var names []string
	for id != "" {
		d := o.Departments[slices.IndexFunc(o.Departments, func(d Department) bool { return d.ID == id })]
		names, id = append([]string{d.Name}, names...), d.ParentID
	}
	return strings.Join(names, "/")
}

func TestDepartments(t *testing.T) {
	e := setup(t)
	kyoku := e.dep("", "l1", "総務局")
	bu := e.dep(kyoku, "l2", " 人事部 ")
	ka := e.dep(bu, "l3", "採用課")
	direct := e.dep(kyoku, "l3", "秘書課") // 段階は飛ばせる
	if p := e.path(ka); p != "総務局/人事部/採用課" {
		t.Fatal(p)
	}
	save := func(d Department) error { _, err := e.SaveDepartment(e.ctx, e.admin, d); return err }
	e.code(save(Department{ParentID: ka, LevelID: "l2", Name: "逆"}), CodeConflict)
	e.code(save(Department{ParentID: bu, LevelID: "l2", Name: "同じ段階"}), CodeConflict)
	e.code(save(Department{ID: kyoku, ParentID: ka, LevelID: "l1", Name: "循環"}), CodeConflict)
	e.code(save(Department{ID: bu, ParentID: kyoku, LevelID: "l3", Name: "人事部"}), CodeConflict) // 下に課がある
	e.code(save(Department{ParentID: kyoku, LevelID: "l2", Name: "人事部"}), CodeConflict)
	e.code(save(Department{LevelID: "x", Name: "x"}), CodeInvalid)
	e.code(save(Department{ParentID: "x", LevelID: "l2", Name: "x"}), CodeNotFound)
	if p := e.path(bu); p != "総務局/人事部" { // 拒否した変更は残らない
		t.Fatal(p)
	}
	eigyo := e.dep("", "l1", "営業局")
	e.ok(save(Department{ID: bu, ParentID: eigyo, LevelID: "l2", Name: "営業人事部"})) // 下ごと移る
	if p := e.path(ka); p != "営業局/営業人事部/採用課" {
		t.Fatal(p)
	}

	u := e.user("u@example.com")
	in := UserInput{Email: u.Email, DisplayName: "u", Active: true, DepartmentID: ka, Title: " 課長 "}
	e.ok(e.UpdateUser(e.ctx, e.admin, u.ID, in))
	if x := e.users()[u.ID]; x.DepartmentID != ka || x.Title != "課長" {
		t.Fatalf("%+v", x)
	}
	in.DepartmentID = "x"
	e.code(e.UpdateUser(e.ctx, e.admin, u.ID, in), CodeNotFound)
	e.code(e.DeleteDepartment(e.ctx, e.admin, bu), CodeConflict)
	e.code(e.DeleteDepartment(e.ctx, e.admin, ka), CodeConflict)
	e.ok(e.DeleteDepartment(e.ctx, e.admin, direct))
	e.code(e.DeleteDepartment(e.ctx, u, eigyo), CodeForbidden)

	levels := func(l ...OrgLevel) error { return e.SaveOrgLevels(e.ctx, e.admin, l) }
	l1, l2, l3 := OrgLevel{"l1", "本部"}, OrgLevel{"l2", "部"}, OrgLevel{"l3", "課"}
	e.ok(levels(l1, OrgLevel{"", "室"}, l2, l3, OrgLevel{"", "係"})) // 間にも足せる
	o, err := e.Org(e.ctx)
	e.ok(err)
	if len(o.Levels) != 5 || o.Levels[0].Name != "本部" || o.Levels[1].ID == "" {
		t.Fatalf("%+v", o.Levels)
	}
	e.code(levels(l1, l2), CodeConflict)     // 課は使われている
	e.code(levels(l2, l1, l3), CodeConflict) // 上下が逆になる
	e.code(levels(l1, l2, l3, OrgLevel{"", "部"}), CodeInvalid)
	e.code(levels(l1, l2, l3, OrgLevel{"zz", "x"}), CodeConflict)
	e.code(levels(), CodeInvalid)
	e.ok(levels(l1, l2, l3))
}

func TestSplitOrg(t *testing.T) {
	for _, c := range []struct {
		in, sep string
		want    []string
	}{
		{"営業局/営業部/第一課", "/", []string{"営業局", "営業部", "第一課"}},
		{"営業局／営業部", "/", []string{"営業局", "営業部"}},
		{"営業局//第一課", "/", []string{"営業局", "", "第一課"}},
		{" 営業局　営業部  第一課 ", " ", []string{"営業局", "営業部", "第一課"}},
		{"a b c d", " ", []string{"a", "b", "c d"}},
		{"a/b/c/d", "/", []string{"a", "b", "c/d"}},
		{"営業局･営業部", "・", []string{"営業局", "営業部"}},
		{" ", "/", nil},
	} {
		if got := splitOrg(c.in, c.sep, 3); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %q", c.in, got)
		}
	}
}

func TestDirectoryDepartment(t *testing.T) {
	e := setup(t)
	d := &stubDirectory{attrs: map[string][]string{"company": {"営業局"}, "department": {"営業部"}, "extensionattribute1": {"第一課"}, "title": {"課長"}}}
	e.opts.Directory = &DirectoryOptions{d, 3, 30 * time.Minute}
	login := func(name string) User {
		e.Helper()
		tok, err := e.LoginDirectory(e.ctx, name, pw)
		e.ok(err)
		a, err := e.Authenticate(e.ctx, tok)
		e.ok(err)
		return e.users()[a.ID]
	}
	kyoku := e.dep("", "l1", "営業局")
	old := login("old") // 設定する前からいる人
	set := DirectorySettings{Title: "title", Department: DepartmentSource{Mode: "levels", Levels: map[string]string{"l1": "company", "l2": "department", "l3": "extensionAttribute1"}}}
	e.ok(e.SaveDirectorySettings(e.ctx, e.admin, set))

	a := login("alice")
	if e.path(a.DepartmentID) != "営業局/営業部/第一課" || a.Title != "課長" {
		t.Fatalf("%+v", a)
	}
	d.attrs["department"] = []string{"営業　部"}
	if b := login("bob"); e.path(b.DepartmentID) != "営業局/営業 部/第一課" {
		t.Fatal(e.path(b.DepartmentID))
	}
	d.attrs["department"], d.attrs["title"] = []string{"営業部"}, []string{"部長"}
	if x := login("alice"); x.Title != "課長" || login("old").DepartmentID != "" { // 更新する設定ではない
		t.Fatalf("%+v", x)
	}
	set.Sync = true
	e.ok(e.SaveDirectorySettings(e.ctx, e.admin, set))
	delete(d.attrs, "extensionattribute1")
	if x := login("alice"); e.path(x.DepartmentID) != "営業局/営業部" || x.Title != "部長" {
		t.Fatalf("%+v", x)
	}
	if x := login("old"); x.ID != old.ID || e.path(x.DepartmentID) != "営業局/営業部" {
		t.Fatalf("%+v", x)
	}
	o, _ := e.Org(e.ctx)
	if n := len(slices.DeleteFunc(o.Departments, func(d Department) bool { return d.LevelID != "l1" })); n != 1 {
		t.Fatal("手で作った部署があるのに、同じ部署が作られた", kyoku)
	}

	// 1つの属性を区切る。ADで空になれば所属なしにする
	d.attrs = map[string][]string{"department": {"総務局／人事部"}}
	set.Department = DepartmentSource{Mode: "split", Attribute: "department", Separator: "/"}
	r, err := e.TestDirectory(e.ctx, e.admin, "boss", pw, "alice", set)
	e.ok(err)
	if len(r.Department) != 2 || r.Department[1] != (OrgPart{"l2", "人事部"}) || r.Title != "" {
		t.Fatalf("%+v", r)
	}
	e.ok(e.SaveDirectorySettings(e.ctx, e.admin, set))
	if x := login("alice"); e.path(x.DepartmentID) != "総務局/人事部" || x.Title != "" {
		t.Fatalf("%+v", x)
	}
	d.attrs = nil
	if x := login("alice"); x.DepartmentID != "" {
		t.Fatalf("%+v", x)
	}

	for _, s := range []DirectorySettings{
		{Title: "personalTitle"},
		{Department: DepartmentSource{Mode: "levels"}},
		{Department: DepartmentSource{Mode: "levels", Levels: map[string]string{"l2": "physicalDeliveryOfficeName"}}},
		{Department: DepartmentSource{Mode: "split", Attribute: "department", Separator: "--"}},
	} {
		e.code(e.SaveDirectorySettings(e.ctx, e.admin, s), CodeInvalid)
	}
	e.code(e.SaveDirectorySettings(e.ctx, e.admin, DirectorySettings{Department: DepartmentSource{Mode: "levels", Levels: map[string]string{"zz": "department"}}}), CodeConflict)
}

func TestServerSettings(t *testing.T) {
	e := setup(t)
	if _, ok, err := e.ServerSettings(e.ctx); ok || err != nil {
		t.Fatal(ok, err)
	}
	applied := 0
	apply := func() error { applied++; return nil }
	st := ServerSettings{Port: 9000, LAN: true}
	e.code(e.ChangeServerSettings(e.ctx, e.user("u@example.com"), st, apply), CodeForbidden)
	e.code(e.ChangeServerSettings(e.ctx, e.admin, ServerSettings{Port: 70000}, apply), CodeInvalid)
	e.ok(e.ChangeServerSettings(e.ctx, e.admin, st, apply))
	e.code(e.ChangeServerSettings(e.ctx, e.admin, ServerSettings{Port: 1}, func() error { return invalid("使えない") }), CodeInvalid)
	if got, ok, err := e.ServerSettings(e.ctx); got != st || !ok || err != nil || applied != 1 { // 切り替えに失敗したら保存しない
		t.Fatalf("%+v %v %v %d", got, ok, err, applied)
	}
}

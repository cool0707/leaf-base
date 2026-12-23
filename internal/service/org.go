package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/cool0707/leaf-base/internal/store"
)

// OrgLevel は部署の段階(局・部・課など)。並び順が上下関係を表す。
type OrgLevel struct {
	ID   string `json:"id"` // 新しい段階は空
	Name string `json:"name"`
}

// Department は部署。上の部署は、必ず上の段階にある(段階は飛ばしてよい)。
type Department struct {
	ID       string `json:"id"`
	ParentID string `json:"parentId"` // 最上位は空
	LevelID  string `json:"levelId"`
	Name     string `json:"name"`
}

type Org struct {
	Levels      []OrgLevel   `json:"levels"`
	Departments []Department `json:"departments"`
}

const maxOrgLevels, maxOrgName = 8, 100

func orgLevels(ctx context.Context, q querier) (out []OrgLevel, err error) {
	var raw string
	if err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'org_levels'").Scan(&raw); err != nil {
		return nil, err
	}
	return out, json.Unmarshal([]byte(raw), &out)
}

func levelIndex(levels []OrgLevel, id string) int {
	return slices.IndexFunc(levels, func(l OrgLevel) bool { return l.ID == id })
}

func readOrg(ctx context.Context, q querier) (o Org, err error) {
	if o.Levels, err = orgLevels(ctx, q); err != nil {
		return
	}
	o.Departments, err = collect(ctx, q, func(r *sql.Rows) (d Department, err error) {
		err = r.Scan(&d.ID, &d.ParentID, &d.LevelID, &d.Name)
		return
	}, "SELECT id, coalesce(parent_id, ''), level_id, name FROM departments ORDER BY name, id")
	if o.Departments == nil {
		o.Departments = []Department{}
	}
	return
}

// checkTree は、すべての部署が上の部署より下の段階にあることを確かめる。循環もこれで起こらない。
func (o Org) checkTree() error {
	byID := map[string]Department{}
	for _, d := range o.Departments {
		byID[d.ID] = d
	}
	for _, d := range o.Departments {
		at := levelIndex(o.Levels, d.LevelID)
		if at < 0 {
			return fail(CodeConflict, "「%s」などの部署が使っている段階は削除できません", d.Name)
		}
		if p, ok := byID[d.ParentID]; ok && levelIndex(o.Levels, p.LevelID) >= at {
			return fail(CodeConflict, "「%s」は、上の部署「%s」より下の段階にしてください", d.Name, p.Name)
		}
	}
	return nil
}

// Org は部署の一覧。担当者の表示などに使うため、全利用者に公開する。
func (s *Service) Org(ctx context.Context) (o Org, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error { o, err = readOrg(ctx, tx); return err })
	return
}

// writeOrg は部署を変更し、変更後の全体が正しいことを確かめる。
func (s *Service) writeOrg(ctx context.Context, a Actor, change func(tx *sql.Tx) error) error {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return err
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		if err := change(tx); err != nil {
			return err
		}
		o, err := readOrg(ctx, tx)
		if err != nil {
			return err
		}
		return o.checkTree()
	})
}

func orgName(what, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxOrgName {
		return "", invalid("%sは1〜%d文字で入力してください", what, maxOrgName)
	}
	return s, nil
}

// SaveOrgLevels は段階の名前・数・順番を置き換える。
func (s *Service) SaveOrgLevels(ctx context.Context, a Actor, levels []OrgLevel) error {
	if len(levels) == 0 || len(levels) > maxOrgLevels {
		return invalid("段階は1〜%d個にしてください", maxOrgLevels)
	}
	return s.writeOrg(ctx, a, func(tx *sql.Tx) error {
		cur, err := orgLevels(ctx, tx)
		if err != nil {
			return err
		}
		seen, out := map[string]bool{}, slices.Clone(levels)
		for i := range out {
			l := &out[i]
			if l.Name, err = orgName("段階の名前", l.Name); err != nil {
				return err
			}
			if l.ID == "" {
				l.ID = newID()
			} else if levelIndex(cur, l.ID) < 0 {
				return fail(CodeConflict, "段階がほかの人に変更されました。開き直してください")
			}
			if seen[l.ID] || seen["name:"+foldValue(l.Name)] {
				return invalid("同じ段階が2つあります: %s", l.Name)
			}
			seen[l.ID], seen["name:"+foldValue(l.Name)] = true, true
		}
		raw, err := json.Marshal(out)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE settings SET value = ?, updated_by = ?, updated_at = ? WHERE key = 'org_levels'", string(raw), a.ID, store.Now())
		return err
	})
}

func null(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// SaveDepartment は部署を作成または変更する。d.ID が空なら作成。
func (s *Service) SaveDepartment(ctx context.Context, a Actor, d Department) (string, error) {
	name, err := orgName("部署名", d.Name)
	if err != nil {
		return "", err
	}
	err = s.writeOrg(ctx, a, func(tx *sql.Tx) error {
		levels, err := orgLevels(ctx, tx)
		if err != nil {
			return err
		}
		if levelIndex(levels, d.LevelID) < 0 {
			return invalid("段階を選んでください")
		}
		if d.ParentID != "" {
			if err := departmentExists(ctx, tx, d.ParentID); err != nil {
				return err
			}
		}
		if same, err := childDepartment(ctx, tx, d.ParentID, d.LevelID, name); err != nil {
			return err
		} else if same != "" && same != d.ID {
			return fail(CodeConflict, "同じ場所に、同じ名前の部署があります")
		}
		if d.ID == "" {
			d.ID = newID()
			return insertDepartment(ctx, tx, d.ID, d.ParentID, d.LevelID, name)
		}
		res, err := tx.ExecContext(ctx, "UPDATE departments SET parent_id = ?, level_id = ?, name = ? WHERE id = ?", null(d.ParentID), d.LevelID, name, d.ID)
		return affected(res, err, "部署")
	})
	return d.ID, err
}

// DeleteDepartment は、下の部署も所属する人もいない部署を削除する。
func (s *Service) DeleteDepartment(ctx context.Context, a Actor, id string) error {
	return s.writeOrg(ctx, a, func(tx *sql.Tx) error {
		var children, users, disabled int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM departments WHERE parent_id = ?1),
			(SELECT count(*) FROM users WHERE department_id = ?1), (SELECT count(*) FROM users WHERE department_id = ?1 AND status <> 'active')`, id).
			Scan(&children, &users, &disabled); err != nil {
			return err
		}
		if children > 0 {
			return fail(CodeConflict, "下に部署が%d件あるため削除できません", children)
		}
		if users > 0 {
			return fail(CodeConflict, "所属するユーザーが%d人(うち無効%d人)いるため削除できません", users, disabled)
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM departments WHERE id = ?", id)
		return affected(res, err, "部署")
	})
}

func departmentExists(ctx context.Context, tx *sql.Tx, id string) error {
	var ok bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM departments WHERE id = ?)", id).Scan(&ok); err != nil {
		return err
	} else if !ok {
		return notFound("部署")
	}
	return nil
}

func insertDepartment(ctx context.Context, tx *sql.Tx, id, parent, level, name string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO departments VALUES (?,?,?,?)", id, null(parent), level, name)
	return err
}

// childDepartment は、同じ場所にある同じ名前(大文字小文字・全角半角の違いは無視)の部署を返す。
func childDepartment(ctx context.Context, tx *sql.Tx, parent, level, name string) (string, error) {
	ds, err := collect(ctx, tx, func(r *sql.Rows) (d Department, err error) { err = r.Scan(&d.ID, &d.Name); return },
		"SELECT id, name FROM departments WHERE parent_id IS ? AND level_id = ?", null(parent), level)
	for _, d := range ds {
		if foldValue(d.Name) == foldValue(name) {
			return d.ID, err
		}
	}
	return "", err
}

// OrgPart は、部署を上から順に表した1段。
type OrgPart struct {
	LevelID string `json:"levelId"`
	Name    string `json:"name"`
}

// resolveDepartment は、上から順に部署をたどり、なければ作る。path が空なら空を返す。
func resolveDepartment(ctx context.Context, tx *sql.Tx, path []OrgPart) (parent string, err error) {
	for _, p := range path {
		id, err := childDepartment(ctx, tx, parent, p.LevelID, p.Name)
		if err != nil {
			return "", err
		}
		if id == "" {
			id = newID()
			if err := insertDepartment(ctx, tx, id, parent, p.LevelID, p.Name); err != nil {
				return "", err
			}
			slog.Info("ADに基づいて部署を作りました", "department", id, "name", p.Name)
		}
		parent = id
	}
	return parent, nil
}

// --- ADとの対応 ---

// DepartmentSource は、ADの属性から部署を決める方法。
type DepartmentSource struct {
	Mode      string            `json:"mode"`                // 空(使わない) / levels / split
	Levels    map[string]string `json:"levels,omitempty"`    // levels: 段階のID -> 属性
	Attribute string            `json:"attribute,omitempty"` // split: 「営業局/営業部/第一課」のような値を持つ属性
	Separator string            `json:"separator,omitempty"` // split: 区切り文字(1文字)
}

func (d *DepartmentSource) normalize() error {
	switch d.Mode {
	case "":
		*d = DepartmentSource{}
	case "levels":
		levels := map[string]string{}
		for id, attr := range d.Levels {
			if attr = strings.TrimSpace(attr); attr == "" {
				continue
			}
			if err := checkAttribute(attr); err != nil {
				return err
			}
			levels[id] = attr
		}
		if len(levels) == 0 {
			return invalid("部署に使う属性を、1つ以上選んでください")
		}
		*d = DepartmentSource{Mode: d.Mode, Levels: levels}
	case "split":
		if err := checkAttribute(d.Attribute); err != nil {
			return err
		}
		if utf8.RuneCountInString(d.Separator) != 1 {
			return invalid("部署の区切り文字を1文字で指定してください")
		}
		*d = DepartmentSource{Mode: d.Mode, Attribute: d.Attribute, Separator: d.Separator}
	default:
		return invalid("不明な設定です: %s", d.Mode)
	}
	return nil
}

func (d DepartmentSource) attrs() (out []string) {
	if d.Mode == "split" {
		return []string{d.Attribute}
	}
	for _, a := range d.Levels {
		out = append(out, a)
	}
	slices.Sort(out)
	return
}

// path は属性の値を、上から順の部署にする。
func (d DepartmentSource) path(id Identity, levels []OrgLevel) (out []OrgPart) {
	out = []OrgPart{}
	add := func(level, name string) {
		if r := []rune(strings.Join(strings.Fields(name), " ")); len(r) > 0 {
			out = append(out, OrgPart{level, string(r[:min(len(r), maxOrgName)])})
		}
	}
	switch d.Mode {
	case "levels":
		for _, l := range levels {
			if a := d.Levels[l.ID]; a != "" {
				add(l.ID, id.attr(a))
			}
		}
	case "split":
		for i, name := range splitOrg(id.attr(d.Attribute), d.Separator, len(levels)) {
			add(levels[i].ID, name)
		}
	}
	return
}

// splitOrg は値を最大 n 個に分ける。全角の区切り文字も同じとみなす。
// 空白以外の区切りでは、空の部分も1段と数える(「営業局//第一課」は部がない)。
func splitOrg(value, sep string, n int) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	if strings.TrimSpace(sep) == "" {
		fs := strings.Fields(value)
		if len(fs) > n {
			fs = append(fs[:n-1], strings.Join(fs[n-1:], " "))
		}
		return fs
	}
	want := norm.NFKC.String(sep)
	value = strings.Map(func(r rune) rune {
		if norm.NFKC.String(string(r)) == want {
			return []rune(sep)[0]
		}
		return r
	}, value)
	return strings.SplitN(value, sep, n)
}

// applyProfile は、対応する設定がある役職と部署を利用者に反映する。ADで空なら空にする。
func applyProfile(ctx context.Context, tx *sql.Tx, userID string, id Identity, st *directoryState) error {
	if st.Title != "" {
		title := []rune(strings.TrimSpace(id.attr(st.Title)))
		if _, err := tx.ExecContext(ctx, "UPDATE users SET title = ? WHERE id = ?", string(title[:min(len(title), maxOrgName)]), userID); err != nil {
			return err
		}
	}
	if st.Department.Mode == "" {
		return nil
	}
	levels, err := orgLevels(ctx, tx)
	if err != nil {
		return err
	}
	dep, err := resolveDepartment(ctx, tx, st.Department.path(id, levels))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE users SET department_id = ? WHERE id = ?", null(dep), userID)
	return err
}

// attr は属性の最初の値。なければ空。
func (id Identity) attr(name string) string {
	for _, v := range id.Attrs[strings.ToLower(name)] {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

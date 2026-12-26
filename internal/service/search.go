package service

import (
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/cool0707/leaf-base/internal/store"
)

// fold は、検索で同じとみなす文字をそろえる。全角と半角、大文字と小文字、ひらがなとカタカナを区別しない。
func fold(s string) string {
	ascii := true
	for i := 0; i < len(s) && ascii; i++ {
		ascii = s[i] < 0x80
	}
	if ascii {
		return strings.ToLower(s)
	}
	return strings.Map(func(r rune) rune {
		if r >= 'ァ' && r <= 'ヶ' {
			return r - ('ァ' - 'ぁ')
		}
		return unicode.ToLower(r)
	}, norm.NFKC.String(s))
}

func init() {
	// leaf_contains(語, 値...) はどれかの値が語を含むか、leaf_starts は語で始まるかを返す。語は fold しておく。
	for name, test := range map[string]func(string, string) bool{"leaf_contains": strings.Contains, "leaf_starts": strings.HasPrefix} {
		store.RegisterFunction(name, func(args []driver.Value) (driver.Value, error) {
			word, _ := args[0].(string)
			for _, v := range args[1:] {
				switch x := v.(type) {
				case string:
					if test(fold(x), word) {
						return int64(1), nil
					}
				case int64:
					if test(strconv.FormatInt(x, 10), word) {
						return int64(1), nil
					}
				}
			}
			return int64(0), nil
		})
	}
}

// lookup は、レコードの値だけでは決まらない検索と並べ替え(ユーザーの名前や、参照先の見出し)に使う。
type lookup struct {
	sc    *Schema // 見える範囲に絞った定義
	srcOf sources
	users []UserRef
}

func (s *Service) lookup(ctx context.Context, sc *Schema, srcOf sources) (*lookup, error) {
	users, err := s.ListUserRefs(ctx)
	slices.SortStableFunc(users, func(x, y UserRef) int { return cmp.Compare(x.DisplayName, y.DisplayName) })
	return &lookup{sc, srcOf, users}, err
}

func (lk *lookup) userIDs(match func(UserRef) bool) []string {
	ids := []string{}
	for _, u := range lk.users {
		if match(u) {
			ids = append(ids, u.ID)
		}
	}
	return ids
}

// target は参照先の読み取り元と、見出しの列を返す。見えないテーブルなら ok は false。
func (lk *lookup) target(f Field) (src source, title string, ok bool) {
	if lk == nil {
		return
	}
	o, err := lk.sc.object(f.Options.TargetObjectID)
	if err != nil {
		return
	}
	t, ok := o.titleField()
	return lk.srcOf(o), t.col(), ok
}

const (
	maxWords   = 10
	matchBatch = 100 // SQLite の関数に渡せる引数の数には上限がある
)

func searchWords(search string) []string {
	words := strings.Fields(fold(search))
	return words[:min(len(words), maxWords)]
}

// search は、空白で区切ったすべての語が、fields のどれかの見えている値に含まれる条件を返す。
func (lk *lookup) search(fields []Field, search string) (string, []any) {
	conds, args := []string{"1"}, []any{}
	for _, w := range searchWords(search) {
		or, cols := []string{"0"}, []string{}
		has := func(cond string, vals ...any) { or, args = append(or, cond), append(args, vals...) }
		choices := func(f Field) string {
			ids := []string{}
			for _, c := range f.Options.Choices {
				if strings.Contains(fold(c.Label), w) {
					ids = append(ids, c.ID)
				}
			}
			return jsonOf(ids)
		}
		for _, f := range fields {
			f = f.value()
			switch f.Type {
			case TypeText, TypeLongText, TypeInteger:
				cols = append(cols, f.col())
			case TypeDate:
				cols = append(cols, f.col(), "replace("+f.col()+",'-','/')")
			case TypeDecimal:
				if n, err := parseDecimal(strings.ReplaceAll(w, ",", ""), f.Options.Scale); err == nil {
					has(f.col()+" = ?", n)
				}
			case TypeSelect:
				has(f.col()+" IN (SELECT value FROM json_each(?))", choices(f))
			case TypeMultiSelect:
				has("EXISTS (SELECT 1 FROM json_each("+f.col()+") WHERE value IN (SELECT value FROM json_each(?)))", choices(f))
			case TypeUser:
				has(f.col()+" IN (SELECT value FROM json_each(?))", jsonOf(lk.userIDs(func(u UserRef) bool { return strings.Contains(fold(u.DisplayName), w) })))
			case TypeRelation:
				if src, title, ok := lk.target(f); ok {
					has(f.col()+" IN (SELECT _id FROM "+src.sql+" WHERE leaf_contains(?,"+title+"))", src.with(w)...)
				}
			}
		}
		for c := range slices.Chunk(cols, matchBatch) {
			has("leaf_contains(?,"+strings.Join(c, ",")+")", w)
		}
		conds = append(conds, "("+strings.Join(or, " OR ")+")")
	}
	return strings.Join(conds, " AND "), args
}

// where は絞り込みと検索を合わせた条件を返す。
func (lk *lookup) where(o *Object, a Actor, filters []Filter, search string) (string, []any, error) {
	where, args, err := buildWhere(o, a, filters)
	if err != nil {
		return "", nil, err
	}
	found, vals := lk.search(o.Fields, search)
	return where + " AND " + found, append(args, vals...), nil
}

// SearchHit はアプリ全体の検索で見つかったレコード。
type SearchHit struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Field string `json:"field,omitempty"` // 見出し以外で一致した項目の名前と値
	Text  string `json:"text,omitempty"`
}

type SearchGroup struct {
	ObjectID string      `json:"objectId"`
	Label    string      `json:"label"`
	Hits     []SearchHit `json:"hits"`
	More     bool        `json:"more"`
}

const searchHits = 5

// SearchApp はアプリの見えるテーブルすべてからレコードを探す。見出しで一致したものを先に返す。
func (s *Service) SearchApp(ctx context.Context, a Actor, appID, search string) ([]SearchGroup, error) {
	out := []SearchGroup{}
	words := searchWords(search)
	if err := a.require(ActionRecordRead, appID); err != nil || len(words) == 0 {
		return out, err
	}
	db, err := s.app(appID)
	if err != nil {
		return nil, err
	}
	return out, db.Read(ctx, func(tx *sql.Tx) error {
		sc, err := loadSchema(ctx, tx)
		if err != nil {
			return err
		}
		sc.restrict(a, appID)
		sc = sc.visible()
		lk, err := s.lookup(ctx, sc, mainSources)
		if err != nil {
			return err
		}
		for _, o := range sc.Objects {
			src := mainSource(o)
			where, args := lk.search(o.Fields, search)
			order := ""
			if t, ok := o.titleField(); ok {
				order, args = "leaf_contains(?,"+t.col()+") DESC, ", append(args, words[0])
			}
			ids, err := stringList(ctx, tx, "SELECT _id FROM "+src.sql+" WHERE "+where+" ORDER BY "+order+"_id DESC LIMIT ?", src.with(append(args, searchHits+1)...)...)
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				continue
			}
			g := SearchGroup{ObjectID: o.ID, Label: o.Label, Hits: []SearchHit{}, More: len(ids) > searchHits}
			records, err := selectRecords(ctx, tx, o, src, "WHERE _id IN (SELECT value FROM json_each(?))", jsonOf(ids[:min(len(ids), searchHits)]))
			if err != nil {
				return err
			}
			slices.SortFunc(records, func(x, y Record) int { return slices.Index(ids, x.ID) - slices.Index(ids, y.ID) })
			names, err := loadRefTitles(ctx, tx, sc, o, mainSources, func(f Field) (ids []string) {
				for _, r := range records {
					if id, ok := r.raw[f.ID].(string); ok {
						ids = append(ids, id)
					}
				}
				return
			})
			if err != nil {
				return err
			}
			for _, u := range lk.users {
				names[u.ID] = u.DisplayName
			}
			for _, r := range records {
				hit := SearchHit{ID: r.ID, Title: r.Title}
				hit.Field, hit.Text = o.matched(r, words, names)
				g.Hits = append(g.Hits, hit)
			}
			out = append(out, g)
		}
		return nil
	})
}

// matched は、見出しに含まれない語があるとき、その語が見つかった項目を返す。names はユーザーと参照先の名前。
func (o *Object) matched(r Record, words []string, names map[string]string) (label, text string) {
	for _, w := range words {
		if strings.Contains(fold(r.Title), w) {
			continue
		}
		for _, f := range o.Fields {
			f = f.value()
			raw := r.raw[f.ID]
			if raw == nil {
				continue
			}
			t := ""
			if id, ok := raw.(string); ok && (f.Type == TypeUser || f.Type == TypeRelation) {
				t = names[id]
			} else {
				t = f.text(raw)
			}
			if strings.Contains(fold(t), w) {
				if runes := []rune(t); len(runes) > 80 {
					t = string(runes[:80]) + "…"
				}
				return f.Label, t
			}
		}
	}
	return "", ""
}

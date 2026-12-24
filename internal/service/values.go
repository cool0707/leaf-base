package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cool0707/leaf-base/internal/store"
)

// 値の対応:
//   API(JSON)                       DB
//   integer   number                INTEGER
//   decimal   "123.45" (文字列)     INTEGER (scale 分だけ整数化)
//   boolean   true/false            INTEGER 0/1
//   date      "YYYY-MM-DD"          TEXT
//   datetime  RFC 3339              TEXT (UTC)
//   multiselect ["choiceId", ...]   TEXT (JSON)
//   formula   結果の型と同じ        なし (読むときに計算する)

const maxSafeInteger = 1<<53 - 1 // JavaScript が正確に扱える上限

func errValue(s string) error { return errors.New(s) }

// encode は JSON の値(json.Decoder.UseNumber で読んだもの)を検証し、DBの値にする。空は nil。
func (f Field) encode(v any) (any, error) {
	f = f.value()
	if f.Type == TypeBoolean {
		switch v {
		case nil, false:
			return int64(0), nil
		case true:
			return int64(1), nil
		}
		return nil, errValue("真偽値を指定してください")
	}
	if v == nil || v == "" {
		return nil, nil
	}
	if f.Type == TypeMultiSelect {
		items, ok := v.([]any)
		if !ok {
			return nil, errValue("選択肢の配列を指定してください")
		}
		var picked []string
		for _, c := range f.Options.Choices { // 選択肢の順にそろえ、同じ選択なら同じ値になるようにする
			if slices.Contains(items, any(c.ID)) {
				picked = append(picked, c.ID)
			}
		}
		for _, it := range items {
			if s, ok := it.(string); !ok || !slices.Contains(picked, s) {
				return nil, errValue("選択肢にない値です")
			}
		}
		if len(picked) == 0 {
			return nil, nil
		}
		b, err := json.Marshal(picked)
		return string(b), err
	}
	var s string
	if n, ok := v.(int64); ok { // decode した値を読み直すとき
		v = json.Number(strconv.FormatInt(n, 10))
	}
	switch x := v.(type) {
	case string:
		s = x
	case json.Number:
		if f.Type != TypeInteger && f.Type != TypeDecimal {
			return nil, errValue("文字列を指定してください")
		}
		s = x.String()
	default:
		return nil, errValue("値の形式が正しくありません")
	}
	switch f.Type {
	case TypeText:
		if strings.ContainsAny(s, "\r\n") {
			return nil, errValue("改行は使えません")
		}
		return s, nil
	case TypeLongText, TypeUser, TypeRelation: // user, relation の存在確認は呼び出し側で行う
		return s, nil
	case TypeInteger:
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, errValue("整数を入力してください")
		}
		if n > maxSafeInteger || n < -maxSafeInteger {
			return nil, errValue("値が大きすぎます")
		}
		return n, nil
	case TypeDecimal:
		return parseDecimal(s, f.Options.Scale)
	case TypeDate:
		if _, err := time.Parse(time.DateOnly, s); err != nil {
			return nil, errValue("日付が正しくありません")
		}
		return s, nil
	case TypeDateTime:
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return nil, errValue("日時が正しくありません")
		}
		if y := t.UTC().Year(); y < 0 || y > 9999 {
			return nil, errValue("日時が範囲外です")
		}
		return store.Time(t), nil
	case TypeSelect:
		if !slices.ContainsFunc(f.Options.Choices, func(c Choice) bool { return c.ID == s }) {
			return nil, errValue("選択肢にない値です")
		}
		return s, nil
	}
	return nil, fmt.Errorf("unsupported field type %q", f.Type)
}

// decode は DB の値を JSON で返す値にする。
func (f Field) decode(v any) any {
	f = f.value()
	switch f.Type {
	case TypeBoolean:
		n, _ := v.(int64) // 後から追加した列の NULL は false とみなす
		return n != 0
	case TypeDecimal:
		if n, ok := v.(int64); ok {
			return formatDecimal(n, f.Options.Scale)
		}
	case TypeMultiSelect:
		if s, ok := v.(string); ok {
			return json.RawMessage(s)
		}
	}
	return v
}

func parseDecimal(s string, scale int) (any, error) {
	bad := errValue("数値を入力してください")
	digits, neg := strings.CutPrefix(s, "-")
	whole, frac, dot := strings.Cut(digits, ".")
	if whole == "" || (dot && frac == "") {
		return nil, bad
	}
	for _, c := range whole + frac {
		if c < '0' || c > '9' {
			return nil, bad
		}
	}
	if frac = strings.TrimRight(frac, "0"); len(frac) > scale {
		return nil, errValue(fmt.Sprintf("小数は%d桁までです", scale))
	}
	n, err := strconv.ParseInt(whole+frac+strings.Repeat("0", scale-len(frac)), 10, 64)
	if err != nil {
		return nil, errValue("値が大きすぎます")
	}
	if neg {
		n = -n
	}
	return n, nil
}

func formatDecimal(n int64, scale int) string {
	s := strconv.FormatInt(n, 10)
	sign := ""
	if s[0] == '-' {
		sign, s = "-", s[1:]
	}
	if len(s) <= scale {
		s = strings.Repeat("0", scale-len(s)+1) + s
	}
	return sign + s[:len(s)-scale] + "." + s[len(s)-scale:]
}

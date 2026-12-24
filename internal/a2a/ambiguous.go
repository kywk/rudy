package a2a

import (
	"encoding/json"
	"strings"
	"unicode"
)

// nested 是內容仍為協定物件的欄位。業務資料（data）、metadata 與未知欄位的內容不在此列，
// 其中只有大小寫不同的名稱可能各有意義。
var nested = map[string]bool{}

func init() {
	for _, name := range []string{
		"task", "message", "statusUpdate", "artifactUpdate", // 送件回覆與事件。
		"status", "history", "artifacts", "artifact", "parts",
		"error", "details",
		"supportedInterfaces", "capabilities", "extensions", "skills", "signatures", // 名片。
	} {
		nested[fold(name)] = true
	}
}

// Unambiguous 檢查協定物件及其下層是否沒有重複欄位。encoding/json 不分大小寫比對欄位並採用最後一個，
// 其他解析器可能採用第一個或只認完全相同的名稱，因此重複時無法確認來源的意思。
// 格式錯誤不在此回報，由之後的解析處理。
func Unambiguous(raw []byte) bool { return unique(raw, true) }

// Distinct 只檢查最外層，供逐層解析保留其他已確認的部分。
func Distinct(raw []byte) bool { return unique(raw, false) }

// layer 是掃描中尚未結束的物件或陣列。
type layer struct {
	object, check bool
	key           bool // 下一個字串是欄位名稱。
	nested        bool // 目前欄位的內容仍為協定物件。
	seen          map[string]bool
}

// unique 只掃描一次原文，耗時不隨巢狀深度增加。
func unique(raw []byte, deep bool) bool {
	var stack []layer
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '{' || c == '[' {
			check := true
			if n := len(stack); n > 0 {
				up := &stack[n-1]
				check = deep && up.check && (!up.object || up.nested)
			}
			stack = append(stack, layer{object: c == '{', key: c == '{', check: check})
			continue
		}
		if len(stack) == 0 {
			continue
		}
		top := &stack[len(stack)-1]
		switch c {
		case '}', ']':
			stack = stack[:len(stack)-1]
		case ',':
			top.key = top.object
		case '"':
			start := i
			for i++; i < len(raw) && raw[i] != '"'; i++ {
				if raw[i] == '\\' {
					i++
				}
			}
			if i >= len(raw) {
				return true
			}
			if !top.key {
				continue
			}
			top.key = false
			if !top.check {
				continue
			}
			name := string(raw[start+1 : i])
			if strings.Contains(name, `\`) && json.Unmarshal(raw[start:i+1], &name) != nil {
				return true
			}
			name = fold(name)
			if top.seen[name] {
				return false
			}
			if top.seen == nil {
				top.seen = make(map[string]bool)
			}
			top.seen[name], top.nested = true, nested[name]
		}
	}
	return true
}

// fold 以 encoding/json 的規則忽略大小寫，含 K（U+212A）等非 ASCII 的對應字元。
func fold(name string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, name)
}

package a2a

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"
)

// nested 是內容仍為協定物件的欄位。業務資料（data）、metadata 與未知欄位的內容不在此列，
// 其中只有大小寫不同的名稱可能各有意義。
var nested = map[string]bool{}

func init() {
	for _, name := range []string{
		"task", "tasks", "message", "statusUpdate", "artifactUpdate", // 送件回覆與事件。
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

// distinct 只檢查最外層，供逐層解析保留其他已確認的部分。
func distinct(raw []byte) bool { return unique(raw, false) }

func unique(raw []byte, deep bool) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	first, err := dec.Token()
	open, composite := first.(json.Delim)
	if err != nil || !composite {
		return true
	}
	seen := make(map[string]bool)
	for dec.More() {
		var name string
		if open == '{' {
			key, err := dec.Token()
			if err != nil {
				return true
			}
			name = fold(key.(string))
			if seen[name] {
				return false
			}
			seen[name] = true
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return true
		}
		if deep && (open == '[' || nested[name]) && !unique(value, true) {
			return false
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

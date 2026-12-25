package main

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

var (
	pinyinMapOnce sync.Once
	pinyinMap     map[rune]string
)

func initPinyinMap() {
	pinyinMapOnce.Do(func() {
		pinyinMap = make(map[rune]string, 30000)
		for _, line := range strings.Split(pinyinData, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, " ", 2)
			if len(parts) != 2 {
				continue
			}
			cp, err := strconv.ParseInt(parts[0], 16, 32)
			if err != nil {
				continue
			}
			pinyinMap[rune(cp)] = parts[1]
		}
	})
}

func pinyinForRune(r rune) string {
	initPinyinMap()
	return pinyinMap[r]
}

func isCJKRune(r rune) bool {
	return (r >= 0x3400 && r <= 0x4dbf) || (r >= 0x4e00 && r <= 0x9fff)
}

func pinyinQueryNorm(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", false
	}
	var b strings.Builder
	letters := 0
	for _, r := range s {
		if isCJKRune(r) {
			return "", false
		}
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
			letters++
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case unicode.IsSpace(r) || r == '-' || r == '\'' || r == '·':
			continue
		default:
			return "", false
		}
	}
	q := b.String()
	if letters < 2 || utf8.RuneCountInString(q) > 80 {
		return "", false
	}
	return q, true
}

func titlePinyinParts(text string) (string, string) {
	var full, initials strings.Builder
	hasHanzi := false
	prevLatin := false
	for _, r := range text {
		if isCJKRune(r) {
			py := pinyinForRune(r)
			if py == "" {
				continue
			}
			hasHanzi = true
			full.WriteString(py)
			initials.WriteByte(py[0])
			prevLatin = false
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			lr := unicode.ToLower(r)
			full.WriteRune(lr)
			if hasHanzi && !prevLatin && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
				initials.WriteRune(lr)
			}
			prevLatin = true
			continue
		}
		prevLatin = false
	}
	fullStr := full.String()
	initStr := initials.String()
	if !hasHanzi {
		initStr = ""
	}
	return fullStr, initStr
}

func pinyinMatchScore(title, query string) int {
	q, ok := pinyinQueryNorm(query)
	if !ok || strings.TrimSpace(title) == "" {
		return 0
	}
	full, initials := titlePinyinParts(title)
	if full == "" {
		return 0
	}
	if full == q {
		return 98
	}
	if len(q) >= 2 && strings.HasPrefix(full, q) {
		return 90 - min(12, len(full)-len(q))
	}
	if len(q) >= 3 {
		if pos := strings.Index(full, q); pos >= 0 {
			return 78 - min(12, pos)
		}
	}
	if initials != "" {
		if initials == q {
			return 88
		}
		if len(q) >= 2 && strings.HasPrefix(initials, q) {
			return 72 - min(8, len(initials)-len(q))
		}
	}
	if len(q) >= 4 && editDistanceAtMost1(full, q) {
		return 66
	}
	if len(q) >= 4 && len(full) > len(q) {
		qr := []rune(full)
		for _, w := range wordWindows(qr, len([]rune(q))-1, len([]rune(q))+1) {
			if editDistanceAtMost1(string(w), q) {
				return 62
			}
		}
	}
	return 0
}

func titleDirectMatchScore(candidate, query string) int {
	// 跨繁简归一：候选与查询都转简体后再比较，让繁体片名能命中简体关键词。
	cn := canonTitle(toSimplified(candidate))
	q := canonTitle(toSimplified(query))
	if cn == "" || q == "" {
		return 0
	}
	if cn == q {
		return 100
	}
	if strings.HasPrefix(cn, q) {
		return 88 - min(12, utf8.RuneCountInString(cn)-utf8.RuneCountInString(q))
	}
	if pos := strings.Index(cn, q); pos >= 0 {
		return 76 - min(12, pos)
	}
	if utf8.RuneCountInString(q) >= 2 && strings.Contains(q, cn) {
		return 60 - min(10, utf8.RuneCountInString(q)-utf8.RuneCountInString(cn))
	}
	if utf8.RuneCountInString(q) >= 4 {
		qr, cr := []rune(q), []rune(cn)
		if len(cr) >= len(qr) {
			for _, w := range wordWindows(cr, len(qr)-1, len(qr)+1) {
				if editDistanceAtMost1(string(w), q) {
					return 55
				}
			}
		} else if len(qr)-len(cr) <= 1 && editDistanceAtMost1(cn, q) {
			return 55
		}
	}
	return 0
}

func titleMatchCandidates(t *Title, meta *MetaInfo) []string {
	cands := []string{t.Title, t.OriginalTitle}
	// 台译片名桥接：若命中对照表，追加陆源规范名。
	if bridged := bridgeTitle(t.Title); bridged != "" && bridged != canonTitle(t.Title) {
		cands = append(cands, bridged)
	}
	if meta != nil {
		cands = append(cands, meta.OriginalTitle)
		cands = append(cands, meta.Aliases...)
	}
	return cands
}

// fuzzyTitleScore returns a positive match score for direct, pinyin, initial
// and near-match queries. Zero means no match.
func fuzzyTitleScore(t *Title, meta *MetaInfo, query string) (int, string) {
	q := strings.TrimSpace(query)
	if q == "" {
		return 0, ""
	}
	best, reason := 0, ""
	for _, c := range titleMatchCandidates(t, meta) {
		if strings.TrimSpace(c) == "" {
			continue
		}
		if sc := titleDirectMatchScore(c, q); sc > best {
			best, reason = sc, "fuzzy"
			if sc == 100 {
				reason = "exact"
			}
		}
		if sc := pinyinMatchScore(c, q); sc > best {
			best, reason = sc, "pinyin"
		}
	}
	return best, reason
}

// resolveSearchQuery converts an ASCII pinyin/initial query to a known Chinese
// title in the local library so remote XPTX sites can be queried by that title.
func (a *App) resolveSearchQuery(query string) string {
	q := strings.TrimSpace(query)
	if a == nil || a.db == nil {
		return q
	}
	if _, ok := pinyinQueryNorm(q); !ok {
		return q
	}
	type cand struct {
		title string
		score int
		src   int
	}
	var best *cand
	for _, t := range a.db.TitlesSorted() {
		if t == nil || strings.TrimSpace(t.Title) == "" {
			continue
		}
		meta := a.db.GetMetaInfo(t.ID)
		score := 0
		for _, c := range titleMatchCandidates(t, meta) {
			if sc := pinyinMatchScore(c, q); sc > score {
				score = sc
			}
		}
		if score < 80 {
			continue
		}
		src := a.countEnabledSources(t.ID)
		if best == nil || score > best.score || (score == best.score && src > best.src) {
			best = &cand{title: t.Title, score: score, src: src}
		}
	}
	if best == nil {
		return q
	}
	return best.title
}

func (a *App) searchSuggestOut(query string, limit int) (string, []map[string]any) {
	q := strings.TrimSpace(query)
	if q == "" || a == nil || a.db == nil {
		return "", []map[string]any{}
	}
	if limit <= 0 {
		limit = 8
	}
	type item struct {
		t    *Title
		meta *MetaInfo
		sc   int
		why  string
		src  int
	}
	var list []item
	for _, t := range a.db.TitlesSorted() {
		if t == nil || strings.TrimSpace(t.Title) == "" {
			continue
		}
		meta := a.db.GetMetaInfo(t.ID)
		sc, why := fuzzyTitleScore(t, meta, q)
		if sc <= 0 {
			continue
		}
		list = append(list, item{t: t, meta: meta, sc: sc, why: why, src: a.countEnabledSources(t.ID)})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].sc != list[j].sc {
			return list[i].sc > list[j].sc
		}
		if list[i].src != list[j].src {
			return list[i].src > list[j].src
		}
		return list[i].t.Title < list[j].t.Title
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]map[string]any, 0, len(list))
	for _, it := range list {
		t := it.t
		row := map[string]any{
			"titleId": t.ID, "title": t.Title, "year": t.Year,
			"poster": t.Poster, "score": it.sc, "match": it.why, "sourceCount": it.src,
		}
		if len(t.Genres) > 0 {
			row["typeName"] = t.Genres[0]
		}
		out = append(out, row)
	}
	return a.resolveSearchQuery(q), out
}

func (a *App) handleSearchSuggest(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) > 60 {
		writeErr(w, 400, "关键词过长（最多 60 字）")
		return
	}
	resolved, items := a.searchSuggestOut(q, 8)
	writeJSON(w, 200, map[string]any{"query": q, "resolved": resolved, "items": items})
}

func addResolvedQuery(data []byte, resolved string) []byte {
	if resolved == "" {
		return data
	}
	var m map[string]any
	if err := jsonUnmarshalBytes(data, &m); err != nil {
		return data
	}
	m["resolvedQuery"] = resolved
	out, err := jsonMarshalNoEscape(m)
	if err != nil {
		return data
	}
	return out
}

func jsonUnmarshalBytes(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

func jsonMarshalNoEscape(v any) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSpace(b.String())), nil
}

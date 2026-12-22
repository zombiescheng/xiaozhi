package news

import (
	"fmt"
	"regexp"
	"strings"
)

// BuildSpeech 把新闻结果拼成适合 TTS 播报的中文。
// detail: brief 只念标题；summary 标题+RSS 导语（默认）；full 标题+抓取的正文全文。
func BuildSpeech(r *Report, detail Detail) string {
	if r == nil || len(r.Articles) == 0 {
		return "暂时没有获取到新闻，请稍后再试。"
	}
	scope := "最新"
	if r.Category != "" {
		scope = CategoryName(r.Category)
	}
	var b strings.Builder
	if kw := strings.TrimSpace(r.Keyword); kw != "" {
		fmt.Fprintf(&b, "以下是关于「%s」的%s新闻。", kw, scope)
	} else {
		fmt.Fprintf(&b, "以下是%s新闻。", scope)
	}
	for i, a := range r.Articles {
		title := strings.TrimRight(a.Title, "。！？")
		fmt.Fprintf(&b, "第%d条，%s。", i+1, title)
		switch detail {
		case DetailFull:
			if body := cleanBody(a.Content); body != "" {
				fmt.Fprintf(&b, "%s", endSentence(body))
			} else if lead := truncateSpeechText(cleanSummary(a.Description), maxSummaryRunes); lead != "" {
				fmt.Fprintf(&b, "%s", endSentence(lead))
			}
		case DetailSummary:
			if lead := truncateSpeechText(cleanSummary(a.Description), maxSummaryRunes); lead != "" {
				fmt.Fprintf(&b, "%s", endSentence(lead))
			}
		}
	}
	if src := sourceSummary(r.Articles); src != "" {
		b.WriteString(src)
	}
	return b.String()
}

// sourceSummary 根据文章实际来源生成署名尾句，如「以上新闻来自中新网·财经、人民网·科技。」
func sourceSummary(articles []Article) string {
	seen := make(map[string]bool)
	names := make([]string, 0, 4)
	for _, a := range articles {
		s := strings.TrimSpace(a.Source)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		names = append(names, s)
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return "以上新闻来自" + names[0] + "。"
	case 2:
		return "以上新闻来自" + names[0] + "、" + names[1] + "。"
	default:
		return "以上新闻来自" + names[0] + "等" + fmt.Sprintf("%d", len(names)) + "个来源。"
	}
}

// reDateline 匹配中新社电头前缀，如「中新社广东东莞12月17日电 (记者 张璐)」。
// 要求「电」前 40 字内出现 社/网/报，避免误伤正文里普通的「电」字。
var reDateline = regexp.MustCompile(`^[^。]{0,40}?[社网报][^。]{0,40}?电\s*(\([^)]*\))?\s*`)

// cleanSummary 清洗 RSS 导语：去电头与记者署名、压缩空白，保留正文首句。
func cleanSummary(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "　")
	s = reSpace.ReplaceAllString(s, " ")
	s = reDateline.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "　 ")
	return s
}

// maxSummaryRunes 单条新闻播报摘要的最大字数：RSS 描述经常是整篇正文，
// 播报时截到首个完整句子，避免一条新闻念十几秒。
const maxSummaryRunes = 100

// truncateSpeechText 超长文本在近句末处截断；没有合适断点时硬截并加省略号。
func truncateSpeechText(s string, max int) string {
	rs := []rune(s)
	if max <= 0 || len(rs) <= max {
		return s
	}
	cut := rs[:max]
	for i := len(cut) - 1; i >= max/2; i-- {
		if strings.ContainsRune("。！？；!?;", cut[i]) {
			return strings.TrimSpace(string(cut[:i+1]))
		}
	}
	return strings.TrimRight(string(cut), "，,、：:；; ") + "…"
}

// endSentence 保证文案以句号结尾，且不出现重复句号。
func endSentence(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "。")
	return s + "。"
}

// cleanBody 清洗正文：按换行分段、去多余空白，限制总长避免播报过长。
const maxBodyRunes = 600

func cleanBody(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	total := 0
	for _, ln := range lines {
		ln = strings.TrimSpace(strings.Trim(ln, "　"))
		if ln == "" {
			continue
		}
		out = append(out, ln)
		total += len([]rune(ln))
		if total >= maxBodyRunes {
			break
		}
	}
	joined := strings.Join(out, " ")
	runes := []rune(joined)
	if len(runes) > maxBodyRunes {
		joined = strings.TrimRight(string(runes[:maxBodyRunes]), "，。、；： ") + "……"
	}
	return joined
}

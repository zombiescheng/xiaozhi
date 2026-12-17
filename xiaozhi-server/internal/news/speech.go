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
	if key, ok := NormalizeCategory(r.Category); ok {
		scope = CategoryName(key)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "以下是%s新闻。", scope)
	for i, a := range r.Articles {
		title := strings.TrimRight(a.Title, "。！？")
		fmt.Fprintf(&b, "第%d条，%s。", i+1, title)
		switch detail {
		case DetailFull:
			if body := cleanBody(a.Content); body != "" {
				fmt.Fprintf(&b, "%s", endSentence(body))
			} else if lead := cleanSummary(a.Description); lead != "" {
				fmt.Fprintf(&b, "%s", endSentence(lead))
			}
		case DetailSummary:
			if lead := cleanSummary(a.Description); lead != "" {
				fmt.Fprintf(&b, "%s", endSentence(lead))
			}
		}
	}
	b.WriteString("以上新闻来自中新网。")
	return b.String()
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

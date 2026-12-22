package news

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	reArticleBlock = regexp.MustCompile(`(?is)<article[^>]*>(.*?)</article>`)
	reNoiseLine    = regexp.MustCompile(`^(责任编辑|原标题|分享到|扫一扫|关注我们|版权声明|打印本页|【纠错】|上一篇|下一篇)`)
)

// FetchContent 抓取单条新闻正文并写入 a.Content。按链接缓存，命中直接返回。
// 失败时不返回 error（正文是增强项），调用方可继续用摘要播报。
func (r *rssProvider) FetchContent(ctx context.Context, a *Article) error {
	if a == nil || a.Link == "" || a.Content != "" {
		return nil
	}
	r.contentMu.Lock()
	if e, ok := r.contentCache[a.Link]; ok && time.Since(e.at) < r.cacheTTL() {
		a.Content = e.content
		r.contentMu.Unlock()
		return nil
	}
	r.contentMu.Unlock()

	fctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fctx, http.MethodGet, a.Link, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; XiaoZhiNews/2.0)")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil
	}
	content := extractArticleContent(string(body))
	if content == "" {
		return nil
	}
	r.contentMu.Lock()
	r.contentCache[a.Link] = contentEntry{at: time.Now(), content: content}
	r.contentMu.Unlock()
	a.Content = content
	return nil
}

// extractArticleContent 先按中新网专用结构提取（历史兼容），
// 再退化为通用正文抽取：优先 <article> 容器，其次全页 <p> 段落。
func extractArticleContent(page string) string {
	if s := extractContent(page); s != "" {
		return s
	}
	cleaned := reScript.ReplaceAllString(page, " ")
	cleaned = reComm.ReplaceAllString(cleaned, " ")

	block := cleaned
	if m := reArticleBlock.FindStringSubmatch(cleaned); len(m) > 1 {
		block = m[1]
	}
	if paras := collectParagraphs(block); len(paras) > 0 {
		return joinParagraphs(paras)
	}
	return ""
}

// extractContent 从中新网文章页提取正文纯文本：取 .left_zw 容器里的 <p> 段落，
// 去掉图片说明、HTML 标签与实体，段落间保留换行。
func extractContent(page string) string {
	start := strings.Index(page, `class="left_zw"`)
	if start < 0 {
		return ""
	}
	// 从容器起点截到「正文end」标记，避免被内部嵌套 div 截断。
	block := page[start:]
	if end := strings.Index(block, "正文end"); end > 0 {
		block = block[:end]
	}
	block = rePicText.ReplaceAllString(block, "")
	paras := collectParagraphs(block)
	if len(paras) == 0 {
		return ""
	}
	return joinParagraphs(paras)
}

func collectParagraphs(block string) []string {
	matches := rePara.FindAllStringSubmatch(block, -1)
	var out []string
	for _, p := range matches {
		if len(p) < 2 {
			continue
		}
		text := reTag.ReplaceAllString(p[1], "")
		text = html.UnescapeString(text)
		text = strings.Trim(text, "　 \t\r\n")
		text = reSpace.ReplaceAllString(text, " ")
		if utf8.RuneCountInString(text) < 4 || reNoiseLine.MatchString(text) {
			continue
		}
		out = append(out, text)
	}
	return out
}

const maxArticleRunes = 4000

func joinParagraphs(paras []string) string {
	var b strings.Builder
	total := 0
	for _, p := range paras {
		n := utf8.RuneCountInString(p)
		if total > 0 {
			if total+n > maxArticleRunes {
				break
			}
			b.WriteString("\n")
		}
		b.WriteString(p)
		total += n
	}
	return b.String()
}

func (r *rssProvider) String() string {
	return fmt.Sprintf("rss(%d feeds)", len(r.feeds))
}

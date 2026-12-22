package tool

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/music"
	"github.com/local/xiaozhi-server/internal/session"
	"github.com/local/xiaozhi-server/internal/story"
)

// StoryHolder 是可热替换的故事 provider 容器（同天气/新闻 Holder）。
type StoryHolder struct {
	mu       sync.RWMutex
	provider story.StoryProvider
}

func NewStoryHolder(p story.StoryProvider) *StoryHolder {
	return &StoryHolder{provider: p}
}

func (h *StoryHolder) Swap(p story.StoryProvider) {
	h.mu.Lock()
	h.provider = p
	h.mu.Unlock()
}

func (h *StoryHolder) Get() story.StoryProvider {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.provider
}

// storyListCache 记录某会话最近一次「列出候选故事」的结果，
// 用于下一轮用户说「第二个」「就听《XXX》」时直接定位到具体一集。
type storyListCache struct {
	stories []story.Story
	at      time.Time
}

const storyListTTL = 15 * time.Minute

// storyTool 儿童故事：按关键词/分类从 RSS 故事库挑选一集，复用音乐拉流代理下发给设备播放。
// 支持两种动作：list 只列出候选标题（不播放），play 播放选定/自动挑选的一集。
type storyTool struct {
	holder     *StoryHolder
	store      *music.Store
	playPrefix string

	mu   sync.Mutex
	list map[string]storyListCache
}

// NewStoryTool 构造讲故事工具。playPrefix 是设备能访问到的本后台地址（同音乐工具）。
func NewStoryTool(holder *StoryHolder, store *music.Store, playPrefix string) Tool {
	if holder == nil {
		holder = NewStoryHolder(nil)
	}
	return &storyTool{
		holder:     holder,
		store:      store,
		playPrefix: strings.TrimRight(playPrefix, "/"),
		list:       make(map[string]storyListCache),
	}
}

func (t *storyTool) Name() string { return "tell_story" }

func (t *storyTool) Description() string {
	return "给小朋友讲儿童故事（播放真人录制的有声故事音频）或列出可讲的故事。规则：" +
		"1) 用户是在问有哪些故事（如'有哪些故事''有什么故事''有没有关于大灰狼的故事''推荐几个睡前故事'）时，必须先传 action=list，" +
		"只列出候选故事标题给用户挑选，不要直接播放；等用户选好后，下一轮再用 action=play 播放。" +
		"2) 用户直接要求播放（如'讲个故事''讲个睡前故事''讲个成语故事''播放童话故事''再讲一个'）时，用 action=play 自动挑一集播放。" +
		"3) 用户从列表里选定（如'听第二个''就第一个吧''听做好事的大灰狼'）时，用 action=play，keyword 传序号或故事标题（也可直接传 story_id）。" +
		"故事来自精选儿童故事播客，不是 AI 现编；可按关键词（角色、主题或故事名，如 孙悟空、恐龙、公主、安徒生）" +
		"和分类（睡前故事/童话故事/成语故事/寓言故事/神话故事/科普故事/绘本故事/国学启蒙）筛选。"
}

func (t *storyTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"description": "list=只列出候选故事标题让用户选择（不播放）；play=挑一集播放（默认）。",
				"enum":        []string{"play", "list"},
			},
			"keyword": map[string]any{
				"type":        "string",
				"description": "故事主题、角色、名称关键词，如'恐龙'、'孙悟空'、'公主'、'安徒生'；用户选定序号时也可传'第二个'；播放时用户没指定则留空。",
			},
			"category": map[string]any{
				"type":        "string",
				"description": "故事分类：睡前故事/童话故事/成语故事/寓言故事/神话故事/科普故事/绘本故事/国学启蒙；不指定留空。",
				"enum":        []string{"", "睡前故事", "童话故事", "成语故事", "寓言故事", "神话故事", "科普故事", "绘本故事", "国学启蒙"},
			},
			"story_id": map[string]any{
				"type":        "string",
				"description": "可选。播放上一次列表中用户选定的某一集时传它的 id；不传则按 keyword 播放。",
			},
		},
	}
}

func (t *storyTool) Execute(ctx context.Context, args map[string]any, sess *session.Context) (Result, error) {
	provider := t.holder.Get()
	if provider == nil {
		return Result{Content: "故事服务尚未配置，请在后台「儿童故事」页添加 RSS 故事源。", IsError: true}, nil
	}
	kw, _ := args["keyword"].(string)
	kw = normalizeStoryKeyword(kw)
	catRaw, _ := args["category"].(string)
	cat := story.NormalizeCategory(catRaw)
	if catRaw != "" && cat == "" && strings.TrimSpace(catRaw) != "" {
		// 不认识的中文分类按关键词处理，避免直接查空。
		if kw == "" {
			kw = strings.TrimSpace(catRaw)
		}
	}
	storyID, _ := args["story_id"].(string)
	storyID = strings.TrimSpace(storyID)

	sessionID := "_"
	if sess != nil && strings.TrimSpace(sess.SessionID) != "" {
		sessionID = sess.SessionID
	}
	userText := lastUserText(sess)

	actionRaw, _ := args["action"].(string)
	action := strings.ToLower(strings.TrimSpace(actionRaw))
	if storyID != "" {
		action = "play"
	}
	// 意图兜底：用户明确在问「有哪些故事」时强制走列表，避免模型直接播一集；
	// 用户已经在报序号选某一集时强制走播放。
	if action == "list" && isStorySelection(userText) {
		action = "play"
	}
	if action != "list" && storyID == "" && isStoryListQuestion(userText) && !isStorySelection(userText) {
		action = "list"
	}
	if action != "list" {
		action = "play"
	}

	// ===== 列出候选（不播放）=====
	if action == "list" {
		report, err := t.searchForList(ctx, provider, kw, cat, 5)
		if err != nil {
			return Result{
				Content: "搜索故事失败：" + err.Error(), IsError: true,
				Data: map[string]any{"fail_reason": "search_error", "keyword": kw, "error": err.Error()},
			}, err
		}
		if len(report.Stories) == 0 {
			msg := "没有找到合适的故事，换个说法试试吧，比如恐龙、公主或者成语故事。"
			if kw != "" {
				msg = "没有找到关于「" + kw + "」的故事，换个关键词试试吧。"
			} else if cat != "" {
				msg = "「" + cat + "」里暂时没有合适的故事，换个分类试试吧。"
			}
			return Result{
				Content: msg,
				Data: map[string]any{
					"action": "list", "count": 0, "keyword": kw, "category": cat,
					"fail_reason": "no_result", "direct_speech": true,
				},
			}, nil
		}
		t.rememberList(sessionID, report.Stories)
		return Result{
			Content: buildStoryListSpeech(report.Stories, kw, cat),
			Data: map[string]any{
				"action":        "list",
				"count":         len(report.Stories),
				"stories":       storyBriefs(report.Stories),
				"keyword":       kw,
				"category":      cat,
				"direct_speech": true,
				"fail_reason":   "",
			},
		}, nil
	}

	// ===== 播放一集 =====
	var chosen *story.Story
	if storyID != "" {
		s, e := provider.Get(ctx, storyID)
		if e != nil || s == nil {
			return Result{
				Content: "没有找到这个故事，可能已经下架了，要不要换一个？", IsError: true,
				Data: map[string]any{"fail_reason": "no_result", "story_id": storyID},
			}, nil
		}
		chosen = s
	}
	if chosen == nil {
		chosen = t.pickFromList(sessionID, kw, userText)
	}
	if chosen == nil {
		report, err := t.searchForPlay(ctx, provider, kw, cat)
		if err != nil {
			return Result{
				Content: "搜索故事失败：" + err.Error(), IsError: true,
				Data: map[string]any{"fail_reason": "search_error", "keyword": kw, "error": err.Error()},
			}, err
		}
		if len(report.Stories) == 0 {
			msg := "暂时没有找到合适的故事，请稍后再试。"
			if kw != "" {
				msg = "没有找到关于「" + kw + "」的故事，换个说法试试吧。"
			}
			return Result{
				Content: msg, IsError: true,
				Data: map[string]any{"fail_reason": "no_result", "keyword": kw, "category": cat},
			}, nil
		}
		st := report.Stories[0]
		chosen = &st
	}

	st := *chosen
	if st.AudioURL == "" {
		if full, e := provider.Get(ctx, st.ID); e == nil && full != nil {
			st = *full
		}
	}
	if st.AudioURL == "" || t.store == nil {
		return Result{
			Content: "找到故事《" + st.Title + "》但播放地址不可用。", IsError: true,
			Data: map[string]any{"fail_reason": "no_audio", "title": st.Title},
		}, nil
	}

	prefix := t.playPrefix
	if sess != nil {
		if base := sess.GetAdvertisedBase(); base != "" {
			prefix = strings.TrimRight(base, "/")
		}
	}
	id := t.store.Put(st.AudioURL, st.Title, st.Album, "", "story")
	proxyURL := prefix + "/api/stream/" + id

	return Result{
		Content: story.BuildSpeech(st),
		Data: map[string]any{
			"play_url":     proxyURL,
			"song":         st.Title,
			"singer":       st.Album,
			"title":        st.Title,
			"album":        st.Album,
			"category":     st.Category,
			"duration_sec": st.DurationSec,
			"source":       "story",
			"source_from":  "rss",
			"media_type":   "story",
			"stream_id":    id,
			"keyword":      kw,
			"fail_reason":  "",
		},
	}, nil
}

// searchForList 列表模式搜索：不把「分类没命中」强行替换为最新故事，避免答非所问。
func (t *storyTool) searchForList(ctx context.Context, provider story.StoryProvider, kw, cat string, limit int) (*story.Report, error) {
	report, err := provider.Search(ctx, kw, cat, limit)
	if err != nil {
		return nil, err
	}
	if len(report.Stories) == 0 && cat != "" {
		return provider.Search(ctx, kw, "", limit)
	}
	return report, nil
}

// searchForPlay 播放模式搜索，保留原有回退策略（分类没命中退回不限分类，兜底最新）。
func (t *storyTool) searchForPlay(ctx context.Context, provider story.StoryProvider, kw, cat string) (*story.Report, error) {
	report, err := provider.Search(ctx, kw, cat, 3)
	if err != nil {
		return nil, err
	}
	if len(report.Stories) == 0 && cat != "" {
		report, err = provider.Search(ctx, kw, "", 3)
		if err != nil {
			return nil, err
		}
	}
	if len(report.Stories) == 0 && kw == "" && cat != "" {
		// 只指定了分类但该分类暂时没有故事时，退回最新故事。
		report, err = provider.Search(ctx, "", "", 3)
		if err != nil {
			return nil, err
		}
	}
	return report, nil
}

func (t *storyTool) rememberList(sessionID string, stories []story.Story) {
	if t.list == nil {
		t.list = make(map[string]storyListCache)
	}
	cp := make([]story.Story, len(stories))
	copy(cp, stories)
	t.mu.Lock()
	t.list[sessionID] = storyListCache{stories: cp, at: time.Now()}
	t.mu.Unlock()
}

func (t *storyTool) recallList(sessionID string) []story.Story {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.list[sessionID]
	if !ok {
		return nil
	}
	if time.Since(c.at) > storyListTTL {
		delete(t.list, sessionID)
		return nil
	}
	return c.stories
}

// pickFromList 从最近一次候选列表中定位用户选定的一集：支持「第N个/2」及完整标题。
func (t *storyTool) pickFromList(sessionID, keyword, userText string) *story.Story {
	items := t.recallList(sessionID)
	if len(items) == 0 {
		return nil
	}
	for _, cand := range []string{keyword, userText} {
		if idx := parseStoryChoice(cand); idx >= 1 && idx <= len(items) {
			s := items[idx-1]
			return &s
		}
	}
	// 标题精确匹配（LLM 常把上一轮列出的标题原样作为 keyword 传回）。
	k := strings.ToLower(stripBookMarks(keyword))
	if k != "" {
		for i := range items {
			if strings.ToLower(strings.TrimSpace(items[i].Title)) == k {
				s := items[i]
				return &s
			}
		}
	}
	// 用户在话里直接提到完整标题，如「我要听《做好事的大灰狼》」。
	u := strings.ToLower(userText)
	if u != "" {
		for i := range items {
			title := strings.ToLower(strings.TrimSpace(items[i].Title))
			if title != "" && strings.Contains(u, title) {
				s := items[i]
				return &s
			}
		}
	}
	return nil
}

func lastUserText(sess *session.Context) string {
	if sess == nil {
		return ""
	}
	h := sess.HistorySnapshot()
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == "user" && strings.TrimSpace(h[i].Content) != "" {
			return strings.TrimSpace(h[i].Content)
		}
	}
	return ""
}

var (
	// 「有哪些故事 / 有什么故事 / 推荐几个故事」等列表意图。
	reStoryListQuestion = regexp.MustCompile(`(?:有哪些|有什么|都有哪些|都有什么|有啥|哪些|有没有|推荐|列出|列一下|报一下|说说).{0,12}(?:故事|可以听)|(?:故事|可以听).{0,12}(?:有哪些|有什么|都有哪些|都有什么|哪些|推荐)`)
	// 带「第」的序号选择：「第二个」「第2个吧」「就第一个」。
	reStoryChoiceDi = regexp.MustCompile(`^(?:我)?(?:想|要|就|那|还是)?(?:听|讲|播放|放|选)?\s*第\s*([0-9一二三四五六七八九十]+)\s*(?:个|集|篇|首|则|个故事|故事)?\s*(?:吧|啊|呀|呢|哦|就行|就好)?$`)
	// 纯数字序号：「2」「选2号」「听2」。
	reStoryChoiceNum = regexp.MustCompile(`^(?:我)?(?:想|要|就|听|选)?\s*([0-9]+)\s*(?:号|个)?\s*(?:吧|啊|呀|呢|哦)?$`)
)

// isStoryListQuestion 判断用户是否在问「有哪些故事」（列表意图）。
func isStoryListQuestion(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	return reStoryListQuestion.MatchString(t)
}

// isStorySelection 判断用户是否在按序号选定某一集。
func isStorySelection(text string) bool {
	return parseStoryChoice(text) > 0
}

// parseStoryChoice 把「第二个」「第2个」「2号」解析成 1 开始的序号，其他返回 0。
func parseStoryChoice(text string) int {
	s := strings.TrimSpace(stripBookMarks(text))
	if s == "" {
		return 0
	}
	s = strings.TrimRight(s, "。！!，,？? ")
	if m := reStoryChoiceDi.FindStringSubmatch(s); m != nil {
		return cnOrdinal(m[1])
	}
	if m := reStoryChoiceNum.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

func cnOrdinal(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	digits := map[rune]int{'一': 1, '二': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	rs := []rune(s)
	if len(rs) == 1 {
		if rs[0] == '十' {
			return 10
		}
		return digits[rs[0]]
	}
	if len(rs) == 2 && rs[0] == '十' {
		return 10 + digits[rs[1]]
	}
	if len(rs) == 2 && rs[1] == '十' {
		return digits[rs[0]] * 10
	}
	return 0
}

func stripBookMarks(s string) string {
	return strings.Trim(strings.TrimSpace(s), "《》「」『』\"'“”‘’")
}

func normalizeStoryKeyword(s string) string {
	s = stripBookMarks(s)
	for _, p := range []string{"关于", "有关"} {
		if strings.HasPrefix(s, p) && len([]rune(s)) > len([]rune(p)) {
			s = strings.TrimSpace(strings.TrimPrefix(s, p))
		}
	}
	for _, suf := range []string{"的故事", "故事"} {
		if strings.HasSuffix(s, suf) && len([]rune(s)) > len([]rune(suf)) {
			s = strings.TrimSpace(strings.TrimSuffix(s, suf))
		}
	}
	return strings.TrimSpace(stripBookMarks(s))
}

var storyOrdNames = []string{"第一个", "第二个", "第三个", "第四个", "第五个", "第六个", "第七个", "第八个"}

// buildStoryListSpeech 生成直接播报的候选列表文案（不经模型复述，避免被压缩/漏项）。
func buildStoryListSpeech(stories []story.Story, kw, cat string) string {
	var b strings.Builder
	switch {
	case kw != "":
		b.WriteString("找到")
		b.WriteString(strconv.Itoa(len(stories)))
		b.WriteString("个关于「")
		b.WriteString(kw)
		b.WriteString("」的故事：")
	case cat != "":
		b.WriteString("「")
		b.WriteString(cat)
		b.WriteString("」有这些故事：")
	default:
		b.WriteString("这里可以讲的故事有：")
	}
	for i, s := range stories {
		if i > 0 {
			b.WriteString("；")
		}
		if i < len(storyOrdNames) {
			b.WriteString(storyOrdNames[i])
		} else {
			b.WriteString("第" + strconv.Itoa(i+1) + "个")
		}
		b.WriteString("《")
		b.WriteString(strings.TrimSpace(s.Title))
		b.WriteString("》")
	}
	b.WriteString("。你想听哪一个？")
	return b.String()
}

func storyBriefs(stories []story.Story) []map[string]any {
	out := make([]map[string]any, 0, len(stories))
	for _, s := range stories {
		out = append(out, map[string]any{
			"id":           s.ID,
			"title":        s.Title,
			"album":        s.Album,
			"category":     s.Category,
			"duration_sec": s.DurationSec,
		})
	}
	return out
}

var _ Tool = (*storyTool)(nil)

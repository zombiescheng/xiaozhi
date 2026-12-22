package tool

import (
	"context"
	"strings"
	"sync"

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

// storyTool 儿童故事：按关键词/分类从 RSS 故事库挑选一集，复用音乐拉流代理下发给设备播放。
type storyTool struct {
	holder     *StoryHolder
	store      *music.Store
	playPrefix string
}

// NewStoryTool 构造讲故事工具。playPrefix 是设备能访问到的本后台地址（同音乐工具）。
func NewStoryTool(holder *StoryHolder, store *music.Store, playPrefix string) Tool {
	if holder == nil {
		holder = NewStoryHolder(nil)
	}
	return &storyTool{holder: holder, store: store, playPrefix: strings.TrimRight(playPrefix, "/")}
}

func (t *storyTool) Name() string { return "tell_story" }

func (t *storyTool) Description() string {
	return "给小朋友讲一个儿童故事（播放真人录制的有声故事音频）。" +
		"当用户说'讲个故事''讲个睡前故事''讲个成语故事''播放童话故事''再讲一个'时调用。" +
		"故事来自精选儿童故事播客，不是 AI 现编；可以按关键词（角色、主题或故事名，如 孙悟空、恐龙、公主、安徒生）" +
		"和分类（睡前故事/童话故事/成语故事/寓言故事/神话故事/科普故事/绘本故事/国学启蒙）挑选。" +
		"用户没指定时 keyword 和 category 都留空，会自动挑一集。"
}

func (t *storyTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"keyword": map[string]any{
				"type":        "string",
				"description": "故事主题、角色或名称关键词，如'恐龙'、'孙悟空'、'公主'、'安徒生'；用户没指定时留空。",
			},
			"category": map[string]any{
				"type":        "string",
				"description": "故事分类：睡前故事/童话故事/成语故事/寓言故事/神话故事/科普故事/绘本故事/国学启蒙；不指定留空。",
				"enum":        []string{"", "睡前故事", "童话故事", "成语故事", "寓言故事", "神话故事", "科普故事", "绘本故事", "国学启蒙"},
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
	kw = strings.TrimSpace(kw)
	catRaw, _ := args["category"].(string)
	cat := story.NormalizeCategory(catRaw)
	if catRaw != "" && cat == "" && strings.TrimSpace(catRaw) != "" {
		// 不认识的中文分类按关键词处理，避免直接查空。
		if kw == "" {
			kw = strings.TrimSpace(catRaw)
		}
	}

	report, err := provider.Search(ctx, kw, cat, 3)
	if err != nil {
		return Result{
			Content: "搜索故事失败：" + err.Error(), IsError: true,
			Data: map[string]any{"fail_reason": "search_error", "keyword": kw, "error": err.Error()},
		}, err
	}
	// 分类没命中时退回不限分类再搜一次；仍没有则尝试最新故事。
	if len(report.Stories) == 0 && cat != "" {
		report, err = provider.Search(ctx, kw, "", 3)
		if err != nil {
			return Result{
				Content: "搜索故事失败：" + err.Error(), IsError: true,
				Data: map[string]any{"fail_reason": "search_error", "keyword": kw, "error": err.Error()},
			}, err
		}
	}
	if len(report.Stories) == 0 && kw == "" {
		// 只指定了分类（或什么都没指定）但该分类暂时没有故事时，退回最新故事。
		report, err = provider.Search(ctx, "", "", 3)
		if err != nil {
			return Result{
				Content: "搜索故事失败：" + err.Error(), IsError: true,
				Data: map[string]any{"fail_reason": "search_error", "keyword": kw, "error": err.Error()},
			}, err
		}
	}
	if len(report.Stories) == 0 {
		return Result{
			Content: "暂时没有找到合适的故事，请稍后再试。", IsError: true,
			Data: map[string]any{"fail_reason": "no_result", "keyword": kw, "category": cat},
		}, nil
	}

	st := report.Stories[0]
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

var _ Tool = (*storyTool)(nil)

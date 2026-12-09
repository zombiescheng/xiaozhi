package capability

import (
	"context"
	"testing"
)

func TestRegistryRegisterSelectGet(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(NewMockASR()); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(NewMockLLM()); err != nil {
		t.Fatal(err)
	}
	// 重复注册应报错
	if err := r.Register(NewMockASR()); err == nil {
		t.Fatal("重复注册应返回错误")
	}
	// 选择未注册的实现应报错
	if err := r.Select(KindTTS, "nope"); err == nil {
		t.Fatal("选择未注册实现应报错")
	}
	if err := r.Select(KindASR, "mock"); err != nil {
		t.Fatal(err)
	}
	c, err := r.Get(KindASR)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name() != "mock" || c.Kind() != KindASR {
		t.Fatalf("Get 返回错误实现: %s/%s", c.Kind(), c.Name())
	}
}

func TestInitAllAndGetTyped(t *testing.T) {
	r := NewRegistry()
	_ = r.Register(NewMockASR())
	_ = r.Register(NewMockLLM())
	_ = r.Register(NewMockTTS())
	_ = r.Select(KindASR, "mock")
	_ = r.Select(KindLLM, "mock")
	_ = r.Select(KindTTS, "mock")

	cfg := map[Kind]Config{
		KindASR: {"mock_text": "测试识别"},
		KindLLM: {"mock_prefix": "回声："},
		KindTTS: {"mock_frames": 2},
	}
	if err := r.InitAll(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	asr, err := r.GetASR()
	if err != nil {
		t.Fatal(err)
	}
	text, err := asr.Transcribe(context.Background(), []byte("x"), 16000)
	if err != nil || text != "测试识别" {
		t.Fatalf("ASR 返回异常: text=%q err=%v", text, err)
	}
	if _, err := r.GetLLM(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GetTTS(); err != nil {
		t.Fatal(err)
	}
	r.CloseAll()
}

func TestProviderSwitch(t *testing.T) {
	// 验证 S1：换实现只改 Select，不动内核
	r := NewRegistry()
	_ = r.Register(NewMockASR())
	_ = r.Register(NewSherpaHTTPASR())
	if err := r.Select(KindASR, "sherpa-http"); err != nil {
		t.Fatal(err)
	}
	c, _ := r.Get(KindASR)
	if c.Name() != "sherpa-http" {
		t.Fatalf("切换实现失败: %s", c.Name())
	}
	_ = r.Select(KindASR, "mock")
	c, _ = r.Get(KindASR)
	if c.Name() != "mock" {
		t.Fatalf("二次切换失败: %s", c.Name())
	}
}

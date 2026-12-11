package platformprov

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/originaleric/digcrawl/config"
	iplatform "github.com/originaleric/digcrawl/internal/platform"
	"github.com/originaleric/digcrawl/internal/testutil"
	"github.com/originaleric/digcrawl/protocol"
	"github.com/originaleric/digcrawl/runtime/artifact"
	"github.com/originaleric/digcrawl/runtime/executor"
)

func TestPlatformReadHandlerReturnsMarkdownAndScreenshotArtifact(t *testing.T) {
	input, err := json.Marshal(platformReadInput{
		URL:               "https://8.8.8.8/post",
		IncludeScreenshot: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := artifact.NewDiskStore(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandler(
		[]string{"8.8.8.8"},
		nil,
		store,
		func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
			if !in.IncludeScreenshot {
				t.Fatal("expected include_screenshot to reach platform reader")
			}
			return &iplatform.Content{
				Platform:         "test",
				ContentType:      "article",
				SourceURL:        in.URL,
				Title:            "Screenshot article",
				Markdown:         "body",
				ScreenshotBase64: "iVBORw0KGgo=",
			}, nil
		},
	)

	out, artifacts, err := handler(context.Background(), &protocol.ToolCall{
		Type:  protocol.TypeToolCall,
		ID:    "direct_ocr_screenshot",
		Tool:  "test.read",
		Input: input,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := out["markdown"]; got != "body" {
		t.Fatalf("markdown=%v, want body to remain available with screenshot", got)
	}
	if out["screenshot_artifact_id"] == "" || out["screenshot_artifact_id"] == "direct_ocr_screenshot_screenshot" {
		t.Fatalf("screenshot artifact must use a runtime-owned ID: %v", out["screenshot_artifact_id"])
	}
	if len(artifacts) != 1 || artifacts[0].ID != out["screenshot_artifact_id"] {
		t.Fatalf("artifacts=%+v", artifacts)
	}
}

func TestPlatformReadHandlerDoesNotUseExternalCallIDAsArtifactIdentity(t *testing.T) {
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/post", IncludeScreenshot: true})
	if err != nil {
		t.Fatal(err)
	}
	store, err := artifact.NewDiskStore(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandler([]string{"8.8.8.8"}, nil, store, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{SourceURL: in.URL, ScreenshotBase64: "iVBORw0KGgo="}, nil
	})
	call := &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "client-controlled-id", Tool: "test.read", Input: input}
	_, first, err := handler(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := handler(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || len(second) != 1 || first[0].ID == second[0].ID {
		t.Fatalf("same external call ID must not overwrite artifacts: first=%+v second=%+v", first, second)
	}
}

func TestPlatformReadHandlerAppliesEnabledSkillOCRWithoutReturningInternalMedia(t *testing.T) {
	enabled := true
	oldSkill := config.Skill()
	config.SetSkill(config.SkillConfig{OCR: config.OCRConfig{Enabled: &enabled, Provider: "stub"}})
	defer func() {
		config.SetSkill(oldSkill)
	}()

	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/post"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := artifact.NewDiskStore(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandler(
		[]string{"8.8.8.8"}, nil, store,
		func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
			if !in.IncludeMedia {
				t.Fatal("enabled skill OCR should request media from the platform reader")
			}
			return &iplatform.Content{
				Platform: "test", ContentType: "article", SourceURL: in.URL, Markdown: "body",
				Media: []iplatform.MediaItem{{Type: "image", URL: "https://images.example.test/article.png"}},
			}, nil
		},
	)

	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "skill_ocr_default", Tool: "test.read", Input: input})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out["markdown"].(string), "stub OCR text from https://images.example.test/article.png") {
		t.Fatalf("skill OCR markdown=%s", out["markdown"])
	}
	if _, ok := out["media"]; ok {
		t.Fatalf("internal OCR media must not broaden text-only output: %+v", out["media"])
	}
}

func TestPlatformReadHandlerDoesNotApplySkillDefaultOCRToCollect(t *testing.T) {
	enabled := true
	cfg := &config.Config{Skill: config.SkillConfig{OCR: config.OCRConfig{Enabled: &enabled, Provider: "stub"}}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/post"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig("test.read", []string{"8.8.8.8"}, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		if in.IncludeMedia {
			t.Fatal("Collect must not inherit Skill.OCR media acquisition")
		}
		return &iplatform.Content{Platform: "test", ContentType: "article", SourceURL: in.URL, Markdown: "body"}, nil
	}, cfg)

	out, _, err := handler(executor.WithCollectExecution(context.Background()), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: "test.read", Input: input})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out["markdown"].(string), "stub OCR") {
		t.Fatalf("Collect unexpectedly applied Skill OCR: %q", out["markdown"])
	}
}

func TestPlatformReadHandlerRetainsOptedInProviderVideo(t *testing.T) {
	mediaRoot := t.TempDir()
	store, err := artifact.NewDiskStore(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	validMP4 := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}
	if _, err := store.Put(context.Background(), "toutiao-video", "video/mp4", "video.mp4", validMP4); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:       mediaRoot,
		Providers: map[string]bool{"toutiao": true},
	}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/video"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolToutiaoVideoRead, []string{"8.8.8.8"}, nil, store, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		if !in.IncludeMedia {
			t.Fatal("provider retention must request media from the reader")
		}
		return &iplatform.Content{
			Platform: "toutiao", ContentType: "video", SourceURL: in.URL,
			Media: []iplatform.MediaItem{{Type: "video", ArtifactID: "toutiao-video"}},
		}, nil
	}, cfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: ToolToutiaoVideoRead, Input: input})
	if err != nil {
		t.Fatalf("retain provider video: %v", err)
	}
	meta, ok := out["platform_metadata"].(map[string]any)
	if !ok || meta["video_download_status"] != "saved" || meta["downloaded_video_retained"] != true {
		t.Fatalf("retention metadata=%+v", meta)
	}
	paths, ok := meta["retained_media_relative_paths"].([]string)
	if !ok || len(paths) != 1 || filepath.IsAbs(paths[0]) {
		t.Fatalf("relative retained paths=%#v", meta["retained_media_relative_paths"])
	}
	if _, err := os.Stat(filepath.Join(mediaRoot, filepath.FromSlash(paths[0]))); err != nil {
		t.Fatalf("retained file is missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mediaRoot, filepath.Dir(filepath.FromSlash(paths[0])), "media.json")); !os.IsNotExist(err) {
		t.Fatalf("retained video directory must not keep source-URL manifest, stat err=%v", err)
	}
	serialized, _ := json.Marshal(out)
	if strings.Contains(string(serialized), mediaRoot) {
		t.Fatalf("retention result leaked local root: %s", serialized)
	}
	if _, ok := out["media"]; ok {
		t.Fatalf("retention must not expose media that the caller did not request: %+v", out)
	}
}

func TestPlatformReadHandlerRejectsImageRetentionOverItemLimitBeforeCreatingDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "retained-images")
	cfg := &config.Config{ImageDownload: config.ImageDownloadConfig{Dir: root, Providers: map[string]bool{"toutiao": true}, MaxItems: 2}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/article"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolToutiaoArticleRead, []string{"8.8.8.8"}, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		if !in.IncludeMedia {
			t.Fatal("image retention must request media internally")
		}
		return &iplatform.Content{Platform: "toutiao", ContentType: "article", SourceURL: in.URL, Media: []iplatform.MediaItem{
			{Type: "image", URL: "https://example.com/1.jpg"}, {Type: "image", URL: "https://example.com/2.jpg"}, {Type: "photo", URL: "https://example.com/3.jpg"},
		}}, nil
	}, cfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: ToolToutiaoArticleRead, Input: input})
	if err == nil {
		t.Fatal("expected item limit retention error")
	}
	var coded interface{ ToolErrorCode() string }
	if !errors.As(err, &coded) || coded.ToolErrorCode() != ProviderImageDownloadFailedCode {
		t.Fatalf("err=%v", err)
	}
	meta, _ := out["platform_metadata"].(map[string]any)
	if meta["image_download_status"] != "failed" || meta["image_download_failure_reason"] != "item_limit_exceeded" || meta["image_download_attempted_count"] != 0 {
		t.Fatalf("metadata=%+v", meta)
	}
	if _, statErr := os.Stat(root); !os.IsNotExist(statErr) {
		t.Fatalf("item limit must not create retention root: %v", statErr)
	}
	if _, ok := out["media"]; ok {
		t.Fatalf("internal retention media leaked: %+v", out)
	}
}

func TestCollectKeepsMediaAfterRecoverableImageRetentionFailure(t *testing.T) {
	root := filepath.Join(t.TempDir(), "retained-images")
	cfg := &config.Config{ImageDownload: config.ImageDownloadConfig{Dir: root, Providers: map[string]bool{"toutiao": true}, MaxItems: 1}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/article"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolToutiaoArticleRead, []string{"8.8.8.8"}, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		if !in.IncludeMedia {
			t.Fatal("image retention must request media internally")
		}
		return &iplatform.Content{Platform: "toutiao", ContentType: "article", SourceURL: in.URL, Media: []iplatform.MediaItem{
			{Type: "image", URL: "https://example.com/1.jpg"}, {Type: "image", URL: "https://example.com/2.jpg"},
		}}, nil
	}, cfg)
	out, _, err := handler(executor.WithCollectExecution(context.Background()), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: ToolToutiaoArticleRead, Input: input})
	if err == nil {
		t.Fatal("expected recoverable image retention error")
	}
	if len(outputImageMedia(out)) != 2 {
		t.Fatalf("Collect must retain media for its DownloadAssets fallback: %+v", out)
	}
}

func TestIsRetainedImageFileAcceptsAVIFAndRejectsUnknownBinary(t *testing.T) {
	dir := t.TempDir()
	avifPath := filepath.Join(dir, "image.avif")
	// ISO-BMFF ftyp with AVIF major brand and compatible brand.
	avif := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'a', 'v', 'i', 'f', 0, 0, 0, 0, 'm', 'i', 'f', '1', 'a', 'v', 'i', 'f'}
	if err := os.WriteFile(avifPath, avif, 0o600); err != nil {
		t.Fatal(err)
	}
	if !isRetainedImageFile(avifPath) {
		t.Fatal("valid AVIF signature must be retained")
	}
	unknownPath := filepath.Join(dir, "unknown.avif")
	if err := os.WriteFile(unknownPath, []byte("not an image, despite its extension"), 0o600); err != nil {
		t.Fatal(err)
	}
	if isRetainedImageFile(unknownPath) {
		t.Fatal("unknown binary must not be retained as an image")
	}
}

func TestPlatformReadHandlerRejectsNonVideoArtifactForProviderRetention(t *testing.T) {
	mediaRoot := t.TempDir()
	store, err := artifact.NewDiskStore(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(context.Background(), "invalid-video", "video/mp4", "video.mp4", []byte("not a video")); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:       mediaRoot,
		Providers: map[string]bool{"toutiao": true},
	}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/video"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolToutiaoVideoRead, []string{"8.8.8.8"}, nil, store, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{Platform: "toutiao", ContentType: "video", SourceURL: in.URL, Media: []iplatform.MediaItem{{Type: "video", ArtifactID: "invalid-video"}}}, nil
	}, cfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: ToolToutiaoVideoRead, Input: input})
	if err == nil {
		t.Fatal("expected invalid artifact video retention to fail")
	}
	var coded interface{ ToolErrorCode() string }
	if !errors.As(err, &coded) || coded.ToolErrorCode() != ProviderVideoDownloadFailedCode {
		t.Fatalf("err=%v", err)
	}
	meta, _ := out["platform_metadata"].(map[string]any)
	if meta["video_download_status"] != "failed" || meta["video_download_failure_reason"] != "not_single_file_video" {
		t.Fatalf("metadata=%+v", meta)
	}
	entries, err := os.ReadDir(mediaRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("invalid retention must not leave a directory: %+v", entries)
	}
}

func TestPlatformReadHandlerRetainsOnlyPrimaryProviderVideo(t *testing.T) {
	mediaRoot := t.TempDir()
	store, err := artifact.NewDiskStore(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	validMP4 := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}
	for _, id := range []string{"primary", "alternate"} {
		if _, err := store.Put(context.Background(), id, "video/mp4", id+".mp4", validMP4); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:       mediaRoot,
		Providers: map[string]bool{"toutiao": true},
	}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/video"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolToutiaoVideoRead, []string{"8.8.8.8"}, nil, store, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{
			Platform: "toutiao", ContentType: "video", SourceURL: in.URL,
			Media: []iplatform.MediaItem{
				{Type: "video", ArtifactID: "primary"},
				{Type: "video", ArtifactID: "alternate"},
			},
		}, nil
	}, cfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: ToolToutiaoVideoRead, Input: input})
	if err != nil {
		t.Fatalf("retain provider video: %v", err)
	}
	meta := out["platform_metadata"].(map[string]any)
	if meta["video_download_status"] != "saved" || meta["video_download_count"] != 1 || meta["video_download_attempted_count"] != 1 {
		t.Fatalf("retention metadata=%+v", meta)
	}
	paths := meta["retained_media_relative_paths"].([]string)
	data, err := os.ReadFile(filepath.Join(mediaRoot, filepath.FromSlash(paths[0])))
	if err != nil || !bytes.Equal(data, validMP4) {
		t.Fatalf("retained primary=%q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(mediaRoot, filepath.Dir(filepath.FromSlash(paths[0])), "002.mp4")); !os.IsNotExist(err) {
		t.Fatalf("alternate rendition must not be retained, stat err=%v", err)
	}
}

func TestPlatformReadHandlerReportsSanitizedProviderVideoFailure(t *testing.T) {
	mediaRoot := t.TempDir()
	cfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:       mediaRoot,
		Providers: map[string]bool{"toutiao": true},
	}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/video"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolToutiaoVideoRead, []string{"8.8.8.8"}, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{
			Platform: "toutiao", ContentType: "video", SourceURL: in.URL,
			Media: []iplatform.MediaItem{{Type: "video", URL: "http://127.0.0.1/video.mp4?token=secret"}},
		}, nil
	}, cfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: ToolToutiaoVideoRead, Input: input})
	if err == nil || !strings.Contains(err.Error(), "invalid_media_url") {
		t.Fatalf("retention error=%v", err)
	}
	var coded interface{ ToolErrorCode() string }
	if !errors.As(err, &coded) || coded.ToolErrorCode() != ProviderVideoDownloadFailedCode {
		t.Fatalf("retention failure must expose its typed partial-success contract: %v", err)
	}
	meta := out["platform_metadata"].(map[string]any)
	if meta["video_download_status"] != "failed" || meta["video_download_count"] != 0 || meta["video_download_attempted_count"] != 1 || meta["video_download_failure_reason"] != "invalid_media_url" {
		t.Fatalf("retention metadata=%+v", meta)
	}
	serialized, _ := json.Marshal(out)
	if strings.Contains(string(serialized), "127.0.0.1") || strings.Contains(string(serialized), "token=secret") || strings.Contains(string(serialized), mediaRoot) {
		t.Fatalf("failure leaked source or local path: %s", serialized)
	}
}

func TestPlatformReadHandlerSanitizesProviderVideoStorageFailure(t *testing.T) {
	mediaRoot := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(mediaRoot, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:       mediaRoot,
		Providers: map[string]bool{"toutiao": true},
	}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/video"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolToutiaoVideoRead, []string{"8.8.8.8"}, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{
			Platform: "toutiao", ContentType: "video", SourceURL: in.URL,
			Media: []iplatform.MediaItem{{Type: "video", URL: "https://cdn.example.test/video.mp4?token=secret"}},
		}, nil
	}, cfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: ToolToutiaoVideoRead, Input: input})
	if err == nil || err.Error() != "provider video download failed: local_storage_failed" {
		t.Fatalf("retention error=%v", err)
	}
	meta := out["platform_metadata"].(map[string]any)
	if meta["video_download_status"] != "failed" || meta["video_download_count"] != 0 || meta["video_download_attempted_count"] != 0 || meta["video_download_failure_reason"] != "local_storage_failed" {
		t.Fatalf("retention metadata=%+v", meta)
	}
	serialized, _ := json.Marshal(out)
	if strings.Contains(string(serialized), mediaRoot) || strings.Contains(string(serialized), "token=secret") {
		t.Fatalf("storage failure leaked local path or source: %s", serialized)
	}
}

func TestPlatformReadHandlerDoesNotRetainDisabledProviderVideo(t *testing.T) {
	mediaRoot := t.TempDir()
	cfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:       mediaRoot,
		Providers: map[string]bool{"toutiao": false},
	}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/video"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolToutiaoVideoRead, []string{"8.8.8.8"}, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		if in.IncludeMedia {
			t.Fatal("disabled provider retention must not broaden the read request")
		}
		return &iplatform.Content{Platform: "toutiao", ContentType: "video", SourceURL: in.URL}, nil
	}, cfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: ToolToutiaoVideoRead, Input: input})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := out["platform_metadata"]; ok {
		t.Fatalf("disabled provider must not report retention: %+v", out)
	}
	entries, err := os.ReadDir(mediaRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("disabled provider created files: %+v", entries)
	}
}

func TestPlatformReadHandlerReportsUnavailableOptedInProviderVideo(t *testing.T) {
	mediaRoot := t.TempDir()
	cfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:       mediaRoot,
		Providers: map[string]bool{"toutiao": true},
	}}
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/video"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolToutiaoVideoRead, []string{"8.8.8.8"}, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		if !in.IncludeMedia {
			t.Fatal("provider retention must request media from the reader")
		}
		return &iplatform.Content{Platform: "toutiao", ContentType: "video", SourceURL: in.URL}, nil
	}, cfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, Tool: ToolToutiaoVideoRead, Input: input})
	if err != nil {
		t.Fatal(err)
	}
	meta, ok := out["platform_metadata"].(map[string]any)
	if !ok || meta["video_download_status"] != "not_available" {
		t.Fatalf("missing unavailable retention status: %+v", out)
	}
	entries, err := os.ReadDir(mediaRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unavailable video created files: %+v", entries)
	}
}

func TestShouldDownloadYouTubeMediaHonorsSkillASROptIn(t *testing.T) {
	oldSkill := config.Skill()
	t.Cleanup(func() { config.SetSkill(oldSkill) })
	config.SetSkill(config.SkillConfig{})
	if shouldDownloadYouTubeMedia(config.Get(), config.Skill(), false, platformReadInput{IncludeASR: true}) {
		t.Fatal("disabled Skill ASR must not trigger YouTube download")
	}
	enabled := true
	config.SetSkill(config.SkillConfig{Media: config.SkillMediaConfig{DownloadMedia: true, Dir: t.TempDir()}, ASR: config.ASRConfig{Enabled: &enabled}})
	if !shouldDownloadYouTubeMedia(config.Get(), config.Skill(), false, platformReadInput{IncludeASR: true}) {
		t.Fatal("enabled Skill ASR must acquire YouTube media")
	}
	if shouldDownloadYouTubeMedia(config.Get(), config.Skill(), false, platformReadInput{IncludeMedia: true}) {
		t.Fatal("include_media alone must not acquire a private MP4")
	}
}

func TestShouldDownloadYouTubeMediaKeepsCollectBehaviorWhenYouTubeIsNotOptedIn(t *testing.T) {
	enabled := true
	cfg := &config.Config{Collect: config.CollectConfig{DownloadMedia: &enabled}, VideoDownload: config.VideoDownloadConfig{
		Providers: map[string]bool{"douyin": true},
	}}
	if !shouldDownloadYouTubeMedia(cfg, config.SkillConfig{}, true, platformReadInput{IncludeMedia: true}) {
		t.Fatal("another provider's retention setting must not disable Collect's YouTube media export")
	}
	cfg.VideoDownload.Providers["youtube"] = true
	if shouldDownloadYouTubeMedia(cfg, config.SkillConfig{}, true, platformReadInput{IncludeMedia: true}) {
		t.Fatal("opted-in YouTube retention must own its Collect video persistence")
	}
}

func TestShouldDownloadYouTubeMediaForExplicitVideoFrameOCR(t *testing.T) {
	oldSkill := config.Skill()
	t.Cleanup(func() { config.SetSkill(oldSkill) })
	enabled := true
	config.SetSkill(config.SkillConfig{
		Media: config.SkillMediaConfig{DownloadMedia: true, Dir: t.TempDir()},
		OCR: config.OCRConfig{
			Enabled: &enabled,
			VideoFrames: config.VideoFrameOCRConfig{
				Enabled: &enabled,
			},
		},
	})
	if !shouldDownloadYouTubeMedia(config.Get(), config.Skill(), false, platformReadInput{IncludeOCR: true}) {
		t.Fatal("explicit video-frame OCR must acquire YouTube media")
	}

	config.SetSkill(config.SkillConfig{OCR: config.OCRConfig{Enabled: &enabled, VideoFrames: config.VideoFrameOCRConfig{Enabled: &enabled}}})
	if shouldDownloadYouTubeMedia(config.Get(), config.Skill(), false, platformReadInput{IncludeOCR: true}) {
		t.Fatal("video-frame OCR without Skill media opt-in must not acquire YouTube media")
	}
}

func TestShouldDownloadYouTubeMediaUsesSkillSummaryEnvValidation(t *testing.T) {
	oldSkill := config.Skill()
	t.Cleanup(func() { config.SetSkill(oldSkill) })
	t.Setenv("DIGCRAWL_TEST_SUMMARY_KEY", "test-key")
	enabled := true
	config.SetSkill(config.SkillConfig{
		Media:   config.SkillMediaConfig{DownloadMedia: true, Dir: t.TempDir()},
		ASR:     config.ASRConfig{Enabled: &enabled},
		Summary: config.SkillSummaryConfig{Enabled: &enabled, LLM: config.LLMSummaryConfig{APIKey: "${DIGCRAWL_TEST_SUMMARY_KEY}"}},
	})
	if !shouldDownloadYouTubeMedia(config.Get(), config.Skill(), false, platformReadInput{IncludeSummary: true}) {
		t.Fatal("environment-backed valid Skill summary must acquire YouTube media")
	}
}

func TestYouTubeVideoFrameOCRUsesCoreLocalVideoWithoutArtifactStore(t *testing.T) {
	enabled := true
	mediaDir := t.TempDir()
	ffmpeg := testutil.FakeFFmpeg(t, mediaDir)
	runtimeCfg := &config.Config{Skill: config.SkillConfig{
		Media: config.SkillMediaConfig{DownloadMedia: true, Dir: mediaDir, MaxBytes: 1024},
		OCR: config.OCRConfig{Enabled: &enabled, Provider: "stub", VideoFrames: config.VideoFrameOCRConfig{
			Enabled: &enabled, IntervalSec: 1, MaxFrames: 1, MaxTotalFrames: 1, FFmpegPath: ffmpeg, TempDir: mediaDir,
		}},
	}}
	videoPath := filepath.Join(mediaDir, "youtube.mp4")
	if err := os.WriteFile(videoPath, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldAcquire := acquireYouTubeVideo
	cleaned := false
	acquireYouTubeVideo = func(_ context.Context, _ string, _ int64, _ bool, _, ffmpegPath string) (string, func(), error) {
		if ffmpegPath != ffmpeg {
			t.Fatalf("download FFmpeg=%q want OCR path %q", ffmpegPath, ffmpeg)
		}
		return videoPath, func() { cleaned = true }, nil
	}
	t.Cleanup(func() { acquireYouTubeVideo = oldAcquire })
	input, err := json.Marshal(platformReadInput{URL: "https://www.youtube.com/watch?v=test", IncludeOCR: true})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolYouTubeVideoRead, youtubeDefaultDomains, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{Platform: "youtube", ContentType: "video", SourceURL: in.URL, Markdown: "body"}, nil
	}, runtimeCfg)
	out, artifacts, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "collect_user_supplied", Tool: ToolYouTubeVideoRead, Input: input})
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 0 || out["media"] != nil {
		t.Fatalf("internal OCR video must not be exported as an artifact: artifacts=%+v out=%+v", artifacts, out)
	}
	meta, ok := out["platform_metadata"].(map[string]any)
	if !ok || meta["ocr_video_frame_count"] != 1 {
		t.Fatalf("video-frame OCR did not use the acquired local video: %+v", out["platform_metadata"])
	}
	serialized, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serialized), videoPath) {
		t.Fatalf("temporary video path leaked to output: %s", serialized)
	}
	if !cleaned {
		t.Fatal("local video cleanup was not called")
	}
}

func TestYouTubeRetentionIsAnExplicitProviderOptIn(t *testing.T) {
	enabled := true
	mediaDir := t.TempDir()
	ffmpeg := testutil.FakeFFmpeg(t, mediaDir)
	runtimeCfg := &config.Config{Skill: config.SkillConfig{
		Media: config.SkillMediaConfig{DownloadMedia: true, RetainDownloadedVideo: true, Dir: mediaDir, MaxBytes: 1024},
		OCR: config.OCRConfig{Enabled: &enabled, Provider: "stub", VideoFrames: config.VideoFrameOCRConfig{
			Enabled: &enabled, IntervalSec: 1, MaxFrames: 1, MaxTotalFrames: 1, FFmpegPath: ffmpeg, TempDir: mediaDir,
		}},
	}}
	videoPath := filepath.Join(mediaDir, "retained.mp4")
	if err := os.WriteFile(videoPath, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldAcquire := acquireYouTubeVideo
	var gotRetain bool
	var gotDir string
	acquireYouTubeVideo = func(_ context.Context, _ string, _ int64, retain bool, retainDir, _ string) (string, func(), error) {
		gotRetain, gotDir = retain, retainDir
		return videoPath, func() {}, nil
	}
	t.Cleanup(func() { acquireYouTubeVideo = oldAcquire })
	input, err := json.Marshal(platformReadInput{URL: "https://www.youtube.com/watch?v=test", IncludeOCR: true})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolYouTubeVideoRead, youtubeDefaultDomains, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{Platform: "youtube", ContentType: "video", SourceURL: in.URL}, nil
	}, runtimeCfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "retain-video", Tool: ToolYouTubeVideoRead, Input: input})
	if err != nil {
		t.Fatal(err)
	}
	if !gotRetain || gotDir != mediaDir {
		t.Fatalf("retention opt-in was not passed to provider: retain=%v dir=%q", gotRetain, gotDir)
	}
	meta := out["platform_metadata"].(map[string]any)
	if meta["downloaded_video_retained"] != true {
		t.Fatalf("retained output must be explicit without exposing its local path: %+v", meta)
	}
	if got, want := meta["retained_media_relative_path"], "retained.mp4"; got != want {
		t.Fatalf("retained output path=%#v want %q", got, want)
	}
	serialized, _ := json.Marshal(out)
	if strings.Contains(string(serialized), videoPath) {
		t.Fatalf("retained local path must not leak through tool output: %s", serialized)
	}
}

func TestYouTubeProviderRetentionUsesVideoDownloadConfig(t *testing.T) {
	mediaDir := t.TempDir()
	videoPath := filepath.Join(mediaDir, "retained.mp4")
	if err := os.WriteFile(videoPath, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtimeCfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:        mediaDir,
		Providers:  map[string]bool{"youtube": true},
		MaxBytes:   2048,
		TimeoutSec: 60,
	}}
	oldAcquire := acquireYouTubeVideo
	var gotRetain bool
	var gotDir string
	var gotMaxBytes int64
	acquireYouTubeVideo = func(_ context.Context, _ string, maxBytes int64, retain bool, retainDir, _ string) (string, func(), error) {
		gotRetain, gotDir, gotMaxBytes = retain, retainDir, maxBytes
		return videoPath, func() {}, nil
	}
	t.Cleanup(func() { acquireYouTubeVideo = oldAcquire })
	input, err := json.Marshal(platformReadInput{URL: "https://www.youtube.com/watch?v=test"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolYouTubeVideoRead, youtubeDefaultDomains, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		if !in.IncludeMedia {
			t.Fatal("provider retention must request YouTube media")
		}
		return &iplatform.Content{Platform: "youtube", ContentType: "video", SourceURL: in.URL}, nil
	}, runtimeCfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "retain-youtube", Tool: ToolYouTubeVideoRead, Input: input})
	if err != nil {
		t.Fatal(err)
	}
	if !gotRetain || gotDir != mediaDir || gotMaxBytes != 2048 {
		t.Fatalf("VideoDownload was not passed to YouTube: retain=%v dir=%q max=%d", gotRetain, gotDir, gotMaxBytes)
	}
	meta := out["platform_metadata"].(map[string]any)
	if meta["video_download_status"] != "saved" || meta["retained_media_relative_path"] != "retained.mp4" {
		t.Fatalf("unexpected YouTube retention metadata: %+v", meta)
	}
}

func TestYouTubeProviderRetentionReturnsFailedStatusWithPartialOutput(t *testing.T) {
	mediaDir := t.TempDir()
	runtimeCfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:       mediaDir,
		Providers: map[string]bool{"youtube": true},
	}}
	oldAcquire := acquireYouTubeVideo
	acquireYouTubeVideo = func(context.Context, string, int64, bool, string, string) (string, func(), error) {
		return "", func() {}, errors.New("yt-dlp unavailable: https://media.example.test/video.mp4?token=secret")
	}
	t.Cleanup(func() { acquireYouTubeVideo = oldAcquire })
	input, err := json.Marshal(platformReadInput{URL: "https://www.youtube.com/watch?v=test"})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolYouTubeVideoRead, youtubeDefaultDomains, nil, nil, func(_ context.Context, _ iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{
			Platform: "youtube", ContentType: "video", SourceURL: "https://www.youtube.com/watch?v=test", Markdown: "page text",
			Media: []iplatform.MediaItem{{Type: "video", URL: "https://media.example.test/signed.mp4?token=secret"}},
		}, nil
	}, runtimeCfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "failed-youtube-retention", Tool: ToolYouTubeVideoRead, Input: input})
	if err == nil || err.Error() != "provider video download failed: download_failed" {
		t.Fatal("failed retention unexpectedly succeeded")
	}
	meta, ok := out["platform_metadata"].(map[string]any)
	if !ok || meta["video_download_status"] != "failed" || meta["video_download_count"] != 0 || meta["video_download_attempted_count"] != 1 || meta["video_download_failure_reason"] != "download_failed" {
		t.Fatalf("failed retention must preserve partial output status: %+v", out)
	}
	if _, ok := out["media"]; ok {
		t.Fatalf("failed retention must not expose media the caller did not request: %+v", out)
	}
}

func TestYouTubeProviderRetentionSanitizesFailureWithExplicitMedia(t *testing.T) {
	mediaDir := t.TempDir()
	runtimeCfg := &config.Config{VideoDownload: config.VideoDownloadConfig{
		Dir:       mediaDir,
		Providers: map[string]bool{"youtube": true},
	}}
	oldAcquire := acquireYouTubeVideo
	acquireYouTubeVideo = func(context.Context, string, int64, bool, string, string) (string, func(), error) {
		return "", func() {}, errors.New("yt-dlp diagnostic https://media.example.test/video.mp4?token=secret")
	}
	t.Cleanup(func() { acquireYouTubeVideo = oldAcquire })
	input, err := json.Marshal(platformReadInput{URL: "https://www.youtube.com/watch?v=test", IncludeMedia: true})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolYouTubeVideoRead, youtubeDefaultDomains, nil, nil, func(_ context.Context, _ iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{
			Platform: "youtube", ContentType: "video", SourceURL: "https://www.youtube.com/watch?v=test",
			Media: []iplatform.MediaItem{{Type: "video", URL: "https://media.example.test/video.mp4?token=explicit"}},
		}, nil
	}, runtimeCfg)
	out, _, err := handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "failed-youtube-explicit-media", Tool: ToolYouTubeVideoRead, Input: input})
	if err == nil || err.Error() != "provider video download failed: download_failed" || strings.Contains(err.Error(), "token=secret") {
		t.Fatalf("retention error=%v", err)
	}
	media, ok := out["media"].([]iplatform.MediaItem)
	if !ok || len(media) != 1 || !strings.Contains(media[0].URL, "token=explicit") {
		t.Fatalf("explicit media response contract changed: %+v", out)
	}
}

func TestRetainedMediaRelativePathRejectsOutsideMediaRoot(t *testing.T) {
	mediaDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "retained.mp4")
	if _, err := retainedMediaRelativePath(mediaDir, outside); err == nil {
		t.Fatal("retained media outside the configured root must not be exposed")
	}
}

func TestYouTubeExplicitMediaKeepsPublicCoverWithoutDownloadingMP4(t *testing.T) {
	oldAcquire := acquireYouTubeVideo
	downloadCalled := false
	acquireYouTubeVideo = func(context.Context, string, int64, bool, string, string) (string, func(), error) {
		downloadCalled = true
		return "", nil, nil
	}
	t.Cleanup(func() { acquireYouTubeVideo = oldAcquire })
	input, err := json.Marshal(platformReadInput{URL: "https://www.youtube.com/watch?v=test", IncludeMedia: true})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolYouTubeVideoRead, youtubeDefaultDomains, nil, nil, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{Platform: "youtube", ContentType: "video", SourceURL: in.URL}, nil
	}, &config.Config{})
	_, _, err = handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "direct_media", Tool: ToolYouTubeVideoRead, Input: input})
	if err != nil {
		t.Fatalf("direct media metadata read should not require an MP4 artifact: %v", err)
	}
	if downloadCalled {
		t.Fatal("include_media alone must not download an MP4")
	}
}

func TestYouTubeCollectExecutionPersistsSeparateExportArtifact(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "video.mp4")
	if err := os.WriteFile(path, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := artifact.NewDiskStore(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	oldAcquire := acquireYouTubeVideo
	acquireYouTubeVideo = func(context.Context, string, int64, bool, string, string) (string, func(), error) {
		return path, func() {}, nil
	}
	t.Cleanup(func() { acquireYouTubeVideo = oldAcquire })
	downloadEnabled := true
	runtimeCfg := &config.Config{Collect: config.CollectConfig{DownloadMedia: &downloadEnabled, MaxMediaBytes: 16, MediaTimeoutSec: 1}}
	input, err := json.Marshal(platformReadInput{URL: "https://www.youtube.com/watch?v=test", IncludeMedia: true})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandlerNamedWithConfig(ToolYouTubeVideoRead, youtubeDefaultDomains, nil, store, func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
		return &iplatform.Content{Platform: "youtube", ContentType: "video", SourceURL: in.URL}, nil
	}, runtimeCfg)
	out, artifacts, err := handler(executor.WithCollectExecution(context.Background()), &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "direct_user_id", Tool: ToolYouTubeVideoRead, Input: input})
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 0 {
		t.Fatalf("Collect handoff must not become an output artifact: %+v", artifacts)
	}
	if out["media"] == nil {
		t.Fatalf("Collect output must retain its internal video reference: %+v", out)
	}
	media := out["media"].([]iplatform.MediaItem)
	item := media[len(media)-1]
	if item.ArtifactID == "" || item.ArtifactID == "direct_user_id_youtube_video" {
		t.Fatalf("Collect artifact must not derive identity from external call ID: %+v", item)
	}
}

func TestPlatformReadHandlerRejectsUnconfiguredSkillOCR(t *testing.T) {
	oldSkill := config.Skill()
	config.SetSkill(config.SkillConfig{})
	defer func() {
		config.SetSkill(oldSkill)
	}()

	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/post", IncludeOCR: true})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandler(
		[]string{"8.8.8.8"}, nil, nil,
		func(_ context.Context, _ iplatform.ReadInput) (*iplatform.Content, error) {
			return &iplatform.Content{Platform: "test", ContentType: "article", SourceURL: "https://8.8.8.8/post", Markdown: "body"}, nil
		},
	)

	_, _, err = handler(context.Background(), &protocol.ToolCall{Type: protocol.TypeToolCall, ID: "skill_ocr_disabled", Tool: "test.read", Input: input})
	if err == nil || !strings.Contains(err.Error(), "Skill.OCR.Enabled") {
		t.Fatalf("err=%v, expected explicit Skill OCR configuration error", err)
	}
}

func TestPlatformReadHandlerFailsWhenScreenshotCannotBePersisted(t *testing.T) {
	input, err := json.Marshal(platformReadInput{URL: "https://8.8.8.8/post", IncludeScreenshot: true})
	if err != nil {
		t.Fatal(err)
	}
	handler := platformReadHandler(
		[]string{"8.8.8.8"}, nil, nil,
		func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
			return &iplatform.Content{SourceURL: in.URL, ScreenshotBase64: "iVBORw0KGgo="}, nil
		},
	)
	out, artifacts, err := handler(context.Background(), &protocol.ToolCall{
		Type: protocol.TypeToolCall, ID: "missing_store", Tool: "test.read", Input: input,
	})
	if err == nil || !strings.Contains(err.Error(), "artifact store is unavailable") {
		t.Fatalf("expected an explicit artifact-store failure, got out=%+v artifacts=%+v err=%v", out, artifacts, err)
	}
	if out["screenshot_artifact_id"] != nil || len(artifacts) != 0 {
		t.Fatalf("handler must not return an unusable artifact id: out=%+v artifacts=%+v", out, artifacts)
	}
}

func TestPlatformScreenshotHonorsGlobalMediaConfiguration(t *testing.T) {
	for _, platform := range []struct {
		name, tool, url string
		domains         []string
	}{
		{"toutiao", ToolToutiaoVideoRead, "https://www.toutiao.com/video/7200000000000000000/", toutiaoDefaultDomains},
		{"wechat_channels", ToolWechatChannelsRead, "https://weixin.qq.com/sph/AauAggqePs", wechatDefaultDomains},
	} {
		for _, settings := range []struct {
			name           string
			frames, retain bool
		}{
			{name: "screenshot"},
			{name: "frame OCR", frames: true},
			{name: "retention", retain: true},
			{name: "frame OCR and retention", frames: true, retain: true},
		} {
			t.Run(platform.name+"/"+settings.name, func(t *testing.T) {
				root := t.TempDir()
				yes := true
				cfg := &config.Config{}
				if settings.frames {
					cfg.Skill.OCR = config.OCRConfig{Enabled: &yes, Provider: "stub",
						VideoFrames: config.VideoFrameOCRConfig{Enabled: &yes}}
				}
				if settings.retain {
					blocked := filepath.Join(root, "blocked")
					if err := os.WriteFile(blocked, nil, 0o600); err != nil {
						t.Fatal(err)
					}
					cfg.VideoDownload = config.VideoDownloadConfig{
						Dir: blocked, Providers: map[string]bool{platform.name: true},
					}
				}
				store, err := artifact.NewDiskStore(filepath.Join(root, "artifacts"), time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				reads := 0
				reader := func(_ context.Context, in iplatform.ReadInput) (*iplatform.Content, error) {
					reads++
					if !in.IncludeScreenshot || in.IncludeMedia != (settings.frames || settings.retain) {
						t.Fatalf("unexpected effective read input: %+v", in)
					}
					return &iplatform.Content{
						Platform: platform.name, ContentType: "video", SourceURL: in.URL,
						ScreenshotBase64: "iVBORw0KGgo=",
						Media:            []iplatform.MediaItem{{Type: "video", URL: "https://example.com/video.mp4"}},
					}, nil
				}
				entry := platformReadEntryWithConfig(platform.tool, "", nil, platform.domains, nil, store, reader, cfg)
				input, err := json.Marshal(platformReadInput{URL: platform.url, IncludeScreenshot: true})
				if err != nil {
					t.Fatal(err)
				}
				out, attachments, err := entry.Handler(t.Context(), &protocol.ToolCall{Tool: platform.tool, Input: input})
				if reads != 1 {
					t.Fatalf("public reader ran %d times", reads)
				}
				switch {
				case settings.retain:
					var retentionErr *providerVideoDownloadError
					if !errors.As(err, &retentionErr) || outputPlatformMetadata(out)["video_download_status"] != "failed" || len(attachments) != 0 {
						t.Fatalf("global retention must apply: out=%v attachments=%v err=%v", out, attachments, err)
					}
				case settings.frames:
					if err == nil || !strings.Contains(err.Error(), "Skill.Media.DownloadMedia must be true") || len(attachments) != 0 {
						t.Fatalf("global frame OCR must enforce its media opt-in: out=%v err=%v", out, err)
					}
				default:
					if err != nil || len(attachments) != 1 || out["screenshot_artifact_id"] != attachments[0].ID {
						t.Fatalf("screenshot delivery: out=%v attachments=%v err=%v", out, attachments, err)
					}
					if _, mime, err := store.Get(t.Context(), attachments[0].ID); err != nil || mime != "image/png" {
						t.Fatalf("screenshot unavailable: mime=%s err=%v", mime, err)
					}
				}
			})
		}
	}
}

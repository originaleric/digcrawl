package asr

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/originaleric/digcrawl/config"
	"github.com/originaleric/digcrawl/internal/testutil"
)

func TestFFmpegEnvironmentPathIsExpandedOnceAcrossASREntryPoints(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "$slot")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ffmpeg := testutil.FakeFFmpeg(t, dir)
	t.Setenv("DIGCRAWL_TEST_ASR_FFMPEG", ffmpeg)
	cfg := config.ASRConfig{Provider: "stub", FFmpegPath: "${DIGCRAWL_TEST_ASR_FFMPEG}"}
	if _, err := CheckReadiness(cfg); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "video.mp4")
	if err := os.WriteFile(input, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := Transcribe(context.Background(), input, cfg, Options{})
	if err != nil || result.Text != "stub ASR transcript" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

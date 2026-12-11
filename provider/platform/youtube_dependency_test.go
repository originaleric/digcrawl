package platformprov

import (
	"github.com/originaleric/digcrawl/config"
	"testing"
)

func TestYouTubeFFmpegPathUsesActiveConfiguration(t *testing.T) {
	enabled := true
	cfg := &config.Config{ASR: config.ASRConfig{Enabled: &enabled, FFmpegPath: "${ROOT_FFMPEG}"}}
	skillCfg := config.SkillConfig{
		ASR: config.ASRConfig{Enabled: &enabled, FFmpegPath: "${SKILL_ASR_FFMPEG}"},
		OCR: config.OCRConfig{Enabled: &enabled, VideoFrames: config.VideoFrameOCRConfig{Enabled: &enabled, FFmpegPath: "${SKILL_OCR_FFMPEG}"}},
	}
	for _, tc := range []struct {
		name    string
		collect bool
		input   platformReadInput
		want    string
	}{
		{"collect_root", true, platformReadInput{}, "${ROOT_FFMPEG}"},
		{"skill_asr", false, platformReadInput{IncludeASR: true}, "${SKILL_ASR_FFMPEG}"},
		{"skill_ocr", false, platformReadInput{IncludeOCR: true}, "${SKILL_OCR_FFMPEG}"},
		{"retention", false, platformReadInput{}, "${SKILL_ASR_FFMPEG}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := youtubeFFmpegPath(cfg, skillCfg, tc.collect, tc.input); got != tc.want {
				t.Fatalf("path=%q want %q", got, tc.want)
			}
		})
	}
}

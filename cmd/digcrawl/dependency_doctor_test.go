package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/originaleric/digcrawl/config"
	"github.com/originaleric/digcrawl/dependency"
)

func TestDependencyDoctorChecksEnabledOCRWithoutASR(t *testing.T) {
	for _, tc := range []struct{ name, content, scope string }{
		{"root_ocr_only", "OCR:\n  Enabled: true\n  VideoFrames:\n    Enabled: true\n    FFmpegPath: /digcrawl-missing-ocr/ffmpeg\n", "auto"},
		{"mixed_root_ocr", "Skill: {}\nOCR:\n  Enabled: true\n  VideoFrames:\n    Enabled: true\n    FFmpegPath: /digcrawl-missing-ocr/ffmpeg\n", "root"},
		{"root_asr_disabled", "ASR:\n  Enabled: false\n  FFmpegPath: /digcrawl-disabled-asr/ffmpeg\nOCR:\n  Enabled: true\n  VideoFrames:\n    Enabled: true\n    FFmpegPath: /digcrawl-missing-ocr/ffmpeg\n", "root"},
		{"skill_ocr", "Skill:\n  ASR:\n    Enabled: false\n  OCR:\n    Enabled: true\n    VideoFrames:\n      Enabled: true\n      FFmpegPath: /digcrawl-missing-ocr/ffmpeg\n", "skill"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(profile, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			checks, err := inspectProcessDependencies(context.Background(), profile, tc.scope)
			if err != nil || len(checks) != 2 {
				t.Fatalf("checks=%+v err=%v", checks, err)
			}
			for _, check := range checks {
				if check.Usage != "ocr" || check.Available || check.Failure == nil || check.Failure.Code != dependency.InvalidConfigured {
					t.Fatalf("check=%+v", check)
				}
			}
		})
	}
}

func TestCheckSkillFFmpegIncludesVideoFrameOCR(t *testing.T) {
	enabled := true
	cfg := &config.Config{Skill: config.SkillConfig{OCR: config.OCRConfig{
		Enabled: &enabled, VideoFrames: config.VideoFrameOCRConfig{Enabled: &enabled, FFmpegPath: filepath.Join(t.TempDir(), "missing")},
	}}}
	if err := checkSkillFFmpeg(cfg); err == nil {
		t.Fatal("enabled OCR dependency was omitted")
	}
}

package asr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/originaleric/digcrawl/config"
	"github.com/originaleric/digcrawl/internal/testutil"
)

func TestCommandExpansionBoundaryAcrossRootAndSkill(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	profileDir := filepath.Join(root, "profile")
	literalDir := filepath.Join(root, "$slot")
	for _, dir := range []string{filepath.Join(work, "bin"), filepath.Join(profileDir, "bin"), literalDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	rootRunner := localASRTestExecutablePath(filepath.Join(work, "bin"), "custom-asr")
	skillRunner := localASRTestExecutablePath(filepath.Join(profileDir, "bin"), "custom-asr")
	literalRunner := localASRTestExecutablePath(literalDir, "custom-asr")
	for _, path := range []string{rootRunner, skillRunner, literalRunner} {
		copyLocalASRTestCommand(t, path)
	}
	ffmpeg := testutil.FakeFFmpeg(t, root)
	input := filepath.Join(root, "video.mp4")
	if err := os.WriteFile(input, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIGCRAWL_TEST_COMMAND_LITERAL", literalRunner)
	t.Setenv("DIGCRAWL_TEST_COMMAND_RELATIVE", "./bin/custom-asr")
	t.Setenv("DIGCRAWL_TEST_LOCAL_ASR_MODE", "transcript")
	t.Chdir(work)
	for _, tc := range []struct{ name, scope, setting, want string }{
		{"root_environment", "root", "${DIGCRAWL_TEST_COMMAND_LITERAL}", literalRunner},
		{"skill_environment", "skill", "${DIGCRAWL_TEST_COMMAND_LITERAL}", literalRunner},
		{"root_relative", "root", "./bin/custom-asr", rootRunner},
		{"skill_relative", "skill", "./bin/custom-asr", skillRunner},
		{"skill_environment_relative", "skill", "${DIGCRAWL_TEST_COMMAND_RELATIVE}", skillRunner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf("ASR:\n  Enabled: true\n  Provider: local\n  LocalCommand: %q\n  FFmpegPath: %q\n  ModelCacheDir: %q\n", tc.setting, ffmpeg, filepath.Join(root, "models"))
			if tc.scope == "skill" {
				body = "Skill:\n" + indentYAML(body)
			}
			profile := filepath.Join(profileDir, tc.name+".yaml")
			if err := os.WriteFile(profile, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Validate(profile)
			if err != nil {
				t.Fatal(err)
			}
			settings, _, err := cfg.SelectASRConfig(config.ASRScope(tc.scope))
			if err != nil {
				t.Fatal(err)
			}
			if settings.LocalCommand != tc.setting {
				t.Fatalf("config rewrote raw command: %q", settings.LocalCommand)
			}
			d := InspectLocalDependency(context.Background(), settings)
			if !d.Available || d.Path != tc.want {
				t.Fatalf("diagnostic=%+v want %q", d, tc.want)
			}
			if _, err := CheckReadiness(settings); err != nil {
				t.Fatal(err)
			}
			result, err := Transcribe(context.Background(), input, settings, Options{})
			if err != nil || result.Text != "local transcript" {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
}

func indentYAML(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n  ") + "\n"
}

func TestCommandExpansionPrecedesManagedDefaultSelection(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "models")
	python := localASRTestRuntimePythonPath(localASRRuntimeDir(cache))
	if err := os.MkdirAll(filepath.Dir(python), 0o700); err != nil {
		t.Fatal(err)
	}
	copyLocalASRTestCommand(t, python)
	t.Setenv("DIGCRAWL_TEST_DEFAULT_ASR_COMMAND", "faster-whisper")
	t.Setenv("DIGCRAWL_TEST_LOCAL_ASR_MODE", "preflight-ok")
	cfg := config.ASRConfig{Provider: "local", LocalCommand: "${DIGCRAWL_TEST_DEFAULT_ASR_COMMAND}", FFmpegPath: localASRTestCommand(t), ModelCacheDir: cache}
	if err := ValidateLocalModelSetup(cfg); err != nil {
		t.Fatal(err)
	}
	ready, err := CheckReadiness(cfg)
	if err != nil || !ready.OfflineModelVerified {
		t.Fatalf("ready=%+v err=%v", ready, err)
	}
	d := InspectLocalDependency(context.Background(), cfg)
	if !d.Available || d.Path != python {
		t.Fatalf("diagnostic=%+v", d)
	}
	input := filepath.Join(root, "audio.wav")
	if err := os.WriteFile(input, []byte("wav"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIGCRAWL_TEST_LOCAL_ASR_MODE", "transcript")
	p, err := newProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	result, err := p.Transcribe(context.Background(), input)
	if err != nil || result.Text != "local transcript" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	t.Setenv("DIGCRAWL_TEST_DEFAULT_ASR_COMMAND", "")
	if _, err := CheckReadiness(cfg); err == nil {
		t.Fatal("empty command variable must not fall back to the prepared runtime")
	}
}

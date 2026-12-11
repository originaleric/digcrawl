package asr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/originaleric/digcrawl/config"
	"github.com/originaleric/digcrawl/dependency"
)

func TestPreparedRuntimeChecksAndExecutesWithMinimalPATH(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "models")
	python := localASRTestRuntimePythonPath(localASRRuntimeDir(cache))
	if err := os.MkdirAll(filepath.Dir(python), 0o700); err != nil {
		t.Fatal(err)
	}
	copyLocalASRTestCommand(t, python)
	ffmpeg := localASRTestCommand(t)
	audio := filepath.Join(dir, "audio.wav")
	if err := os.WriteFile(audio, []byte("wav"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.ASRConfig{Provider: "local", FFmpegPath: ffmpeg, ModelCacheDir: cache}
	for _, env := range []string{os.Getenv("PATH"), "/usr/bin:/bin", ""} {
		t.Setenv("PATH", env)
		t.Setenv("DIGCRAWL_TEST_LOCAL_ASR_MODE", "preflight-ok")
		readiness, err := CheckReadiness(cfg)
		if err != nil || !readiness.OfflineModelVerified {
			t.Fatalf("PATH=%q readiness=%+v err=%v", env, readiness, err)
		}
		d := InspectLocalDependency(context.Background(), cfg)
		if !d.Available || d.Path != python || d.Source != "managed_runtime" || d.Version == "" {
			t.Fatalf("PATH=%q diagnostic=%+v", env, d)
		}
		t.Setenv("DIGCRAWL_TEST_LOCAL_ASR_MODE", "transcript")
		p := &localProvider{command: "faster-whisper", modelCacheDir: cache}
		result, err := p.Transcribe(context.Background(), audio)
		if err != nil || result.Text != "local transcript" || p.command != python {
			t.Fatalf("PATH=%q result=%+v command=%s err=%v", env, result, p.command, err)
		}
	}
}

func TestCustomCommandDoesNotUsePreparedRuntimeFallback(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "models")
	python := localASRTestRuntimePythonPath(localASRRuntimeDir(cache))
	if err := os.MkdirAll(filepath.Dir(python), 0o700); err != nil {
		t.Fatal(err)
	}
	copyLocalASRTestCommand(t, python)
	missing := filepath.Join(t.TempDir(), "custom-asr")
	p := &localProvider{command: missing, modelCacheDir: cache}
	err := p.resolveCommand(context.Background())
	var failure *dependency.Error
	if !errors.As(err, &failure) || failure.Code != dependency.InvalidConfigured {
		t.Fatalf("err=%v", err)
	}
}

func TestInspectDamagedRuntimeDoesNotPrepareRunner(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "models")
	python := localASRTestRuntimePythonPath(localASRRuntimeDir(cache))
	if err := os.MkdirAll(filepath.Dir(python), 0o700); err != nil {
		t.Fatal(err)
	}
	copyLocalASRTestCommand(t, python)
	t.Setenv("DIGCRAWL_TEST_LOCAL_ASR_MODE", "runtime-health-fail")
	d := InspectLocalDependency(context.Background(), config.ASRConfig{Provider: "local", ModelCacheDir: cache})
	if d.Available || d.Failure == nil || d.Failure.Code != dependency.RuntimeUnavailable {
		t.Fatalf("diagnostic=%+v", d)
	}
	if _, err := os.Stat(filepath.Join(cache, "digcrawl-runner")); !os.IsNotExist(err) {
		t.Fatalf("diagnosis prepared a runner: %v", err)
	}
}

func TestRealBootstrapPythonMinimalPATH(t *testing.T) {
	if os.Getenv("DIGCRAWL_TEST_REAL_PYTHON") != "1" {
		t.Skip("set DIGCRAWL_TEST_REAL_PYTHON=1 to check installed Python")
	}
	var baseline dependency.Executable
	for i, env := range []string{os.Getenv("PATH"), "/usr/bin:/bin", ""} {
		t.Setenv("PATH", env)
		got, err := resolveBootstrapPython(context.Background(), "")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			baseline = got
		} else if got != baseline {
			t.Fatalf("PATH changed Python selection: baseline=%+v got=%+v", baseline, got)
		}
		t.Logf("PATH scenario %d: %+v", i, got)
	}
}

package dependency

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("fixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAtPathPreservesLiteralDollarAfterExpansion(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "$slot")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	want := fixture(t, dir, "ffmpeg")
	t.Setenv("DIGCRAWL_TEST_LITERAL_PATH", want)
	e, err := Resolve("ffmpeg", "${DIGCRAWL_TEST_LITERAL_PATH}")
	if err != nil {
		t.Fatal(err)
	}
	got, err := AtPath("ffmpeg", e.Path)
	if err != nil || got.Path != want {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestDiagnosticBoundsInheritedPipes(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIGCRAWL_TEST_VERSION_WRAPPER", "parent")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	started := time.Now()
	d := InspectExecutable(ctx, Executable{Name: "wrapper", Path: path}, "-test.run=^TestVersionPipeHelper$")
	if d.Available || d.Failure == nil || d.Failure.Code != CheckFailed {
		t.Fatalf("diagnostic=%+v", d)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("pipe wait escaped deadline: %s", elapsed)
	}
}

func TestVersionPipeHelper(t *testing.T) {
	mode := os.Getenv("DIGCRAWL_TEST_VERSION_WRAPPER")
	if mode == "" {
		t.Skip("subprocess helper")
	}
	if mode == "child" {
		time.Sleep(2 * time.Second)
		os.Exit(0)
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(path, "-test.run=^TestVersionPipeHelper$")
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "DIGCRAWL_TEST_VERSION_WRAPPER=") {
			child.Env = append(child.Env, entry)
		}
	}
	child.Env = append(child.Env, "DIGCRAWL_TEST_VERSION_WRAPPER=child")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString("fixture version 1\n")
	os.Exit(0)
}

func TestPlatformSelectionSurvivesMinimalPATH(t *testing.T) {
	standard, shell := t.TempDir(), t.TempDir()
	want := fixture(t, standard, "ffmpeg")
	fixture(t, shell, "ffmpeg")
	for _, env := range []string{shell, "", "/usr/bin:/bin"} {
		choices, err := candidates("ffmpeg", "ffmpeg", []string{standard}, env)
		if err != nil || choices[0].Path != want || choices[0].Source != "platform" {
			t.Fatalf("PATH=%q: choices=%+v err=%v", env, choices, err)
		}
	}
}

func TestExpandedDefaultCommandUsesPlatformDiscovery(t *testing.T) {
	dir := t.TempDir()
	want := fixture(t, dir, "ffmpeg")
	t.Setenv("DIGCRAWL_TEST_DEFAULT_COMMAND", "ffmpeg")
	for _, env := range []string{"", "/usr/bin:/bin"} {
		got, err := candidates("ffmpeg", "${DIGCRAWL_TEST_DEFAULT_COMMAND}", []string{dir}, env)
		if err != nil || got[0].Path != want || got[0].Source != "platform" {
			t.Fatalf("choices=%+v err=%v", got, err)
		}
	}
}

func TestExplicitSettingNeverFallsBack(t *testing.T) {
	standard, custom := t.TempDir(), t.TempDir()
	fixture(t, standard, "ffmpeg")
	want := fixture(t, custom, "selected")
	choices, err := candidates("ffmpeg", want, []string{standard}, standard)
	if err != nil || choices[0].Path != want || choices[0].Source != "configured" {
		t.Fatalf("choices=%+v err=%v", choices, err)
	}
	_, err = candidates("ffmpeg", filepath.Join(custom, "missing"), []string{standard}, standard)
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != InvalidConfigured {
		t.Fatalf("err=%v", err)
	}
}

func TestPATHFallbackExcludesWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	want := fixture(t, dir, "tool")
	choices, err := candidates("tool", "", nil, dir)
	if err != nil || choices[0].Path != want || choices[0].Source != "PATH" {
		t.Fatalf("choices=%+v err=%v", choices, err)
	}
	t.Chdir(dir)
	_, err = candidates("tool", "", nil, ".")
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != NotFound {
		t.Fatalf("err=%v", err)
	}
}

func TestConfiguredPathExpandsEnvironmentAndRejectsNonExecutable(t *testing.T) {
	dir := t.TempDir()
	want := fixture(t, dir, "tool")
	t.Setenv("DIGCRAWL_TEST_DEPENDENCY", want)
	e, err := Resolve("tool", "${DIGCRAWL_TEST_DEPENDENCY}")
	if err != nil || e.Path != want {
		t.Fatalf("e=%+v err=%v", e, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Chmod(want, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Resolve("tool", want)
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != NotExecutable {
		t.Fatalf("err=%v", err)
	}
}

func TestUnsetEnvironmentDoesNotChangeExplicitPathMeaning(t *testing.T) {
	t.Setenv("DIGCRAWL_TEST_EMPTY_DEPENDENCY", "")
	for _, path := range []string{"${DIGCRAWL_TEST_EMPTY_DEPENDENCY}", "${DIGCRAWL_TEST_EMPTY_DEPENDENCY}/usr/bin/true"} {
		_, err := Resolve("tool", path)
		var failure *Error
		if !errors.As(err, &failure) || failure.Code != InvalidConfigured {
			t.Fatalf("path=%s err=%v", path, err)
		}
	}
}

func TestDiagnosticReportsCheckFailureAndCancellation(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d := InspectExecutable(ctx, Executable{Name: "test", Path: path, Source: "configured"}, "--version")
	if d.Available || d.Failure == nil || d.Failure.Code != CheckFailed || !errors.Is(d.Failure, context.Canceled) {
		t.Fatalf("diagnostic=%+v", d)
	}
	d = Inspect(context.Background(), "tool", filepath.Join(t.TempDir(), "missing"))
	if d.Available || d.Failure == nil || d.Failure.Code != InvalidConfigured {
		t.Fatalf("diagnostic=%+v", d)
	}
}

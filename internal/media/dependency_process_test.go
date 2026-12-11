package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/originaleric/digcrawl/dependency"
)

func TestMediaRejectsInvalidOverrideBeforeExtraction(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "video.mp4")
	if err := os.WriteFile(input, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing", "ffmpeg")
	_, audioErr := ExtractAudio(context.Background(), input, AudioExtractOptions{FFmpegPath: missing})
	_, framesErr := ExtractVideoFrames(context.Background(), input, VideoFrameExtractOptions{FFmpegPath: missing, IntervalSec: 1, MaxFrames: 1})
	for _, err := range []error{audioErr, framesErr} {
		var failure *dependency.Error
		if !errors.As(err, &failure) || failure.Code != dependency.InvalidConfigured {
			t.Fatalf("err=%v", err)
		}
	}
	_, err := ResolveFFprobe(missing)
	var failure *dependency.Error
	if !errors.As(err, &failure) || failure.Name != "ffprobe" {
		t.Fatalf("missing companion must not fall back: %v", err)
	}
}

func TestFFprobeExpandsConfiguredPathOnlyOnce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "$slot")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "ffprobe"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	want := filepath.Join(dir, name)
	if err := os.WriteFile(want, []byte("fixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIGCRAWL_TEST_MEDIA_BIN", dir)
	got, err := ResolveFFprobe("${DIGCRAWL_TEST_MEDIA_BIN}/ffmpeg")
	if err != nil || got.Path != want {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

type mediaProcessResult struct {
	FFmpeg     dependency.Executable `json:"ffmpeg"`
	FFprobe    dependency.Executable `json:"ffprobe"`
	Duration   time.Duration         `json:"duration"`
	AudioBytes int                   `json:"audio_bytes"`
	Frames     int                   `json:"frames"`
}

// Opt in explicitly so the ordinary suite does not depend on system FFmpeg.
// Both child processes execute the production media cores from a foreign CWD.
func TestRealMediaMinimalPATH(t *testing.T) {
	if os.Getenv("DIGCRAWL_TEST_REAL_FFMPEG") != "1" {
		t.Skip("set DIGCRAWL_TEST_REAL_FFMPEG=1 to exercise installed FFmpeg")
	}
	ffmpeg, err := dependency.Resolve("ffmpeg", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "synthetic.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, ffmpeg.Path, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:s=160x120:r=10", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000", "-t", "1", "-c:v", "mpeg4", "-c:a", "aac", input).CombinedOutput()
	if err != nil {
		t.Fatalf("create media: %v: %s", err, output)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var baseline mediaProcessResult
	for i, pathEnv := range []string{os.Getenv("PATH"), "/usr/bin:/bin", ""} {
		cmd := exec.CommandContext(ctx, executable, "-test.run=^TestMediaProcessHelper$")
		cmd.Dir = t.TempDir()
		for _, entry := range os.Environ() {
			if !strings.HasPrefix(entry, "PATH=") && !strings.HasPrefix(entry, "DIGCRAWL_TEST_MEDIA_INPUT=") {
				cmd.Env = append(cmd.Env, entry)
			}
		}
		cmd.Env = append(cmd.Env, "PATH="+pathEnv, "DIGCRAWL_TEST_MEDIA_INPUT="+input)
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("PATH=%q child: %v: %s", pathEnv, err, data)
		}
		var got mediaProcessResult
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("child JSON: %v: %s", err, data)
		}
		if i == 0 {
			baseline = got
		} else if got != baseline {
			t.Fatalf("PATH changes output: baseline=%+v got=%+v", baseline, got)
		}
		t.Logf("PATH scenario %d: %s", i, data)
	}
}

func TestMediaProcessHelper(t *testing.T) {
	input := os.Getenv("DIGCRAWL_TEST_MEDIA_INPUT")
	if input == "" {
		t.Skip("child helper")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ffmpeg, err := dependency.Resolve("ffmpeg", "")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := ResolveFFprobe("")
	if err != nil {
		t.Fatal(err)
	}
	duration, err := ProbeDuration(ctx, input, "")
	if err != nil || duration < 900*time.Millisecond || duration > 1500*time.Millisecond {
		t.Fatalf("duration=%s err=%v", duration, err)
	}
	audio, err := ExtractAudio(ctx, input, AudioExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer audio.Cleanup()
	wav, err := os.ReadFile(audio.Path)
	if err != nil || len(wav) < 32000 || !bytes.Equal(wav[:4], []byte("RIFF")) {
		t.Fatalf("invalid audio: size=%d err=%v", len(wav), err)
	}
	frames, err := ExtractVideoFrames(ctx, input, VideoFrameExtractOptions{IntervalSec: 1, MaxFrames: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer frames.Cleanup()
	if len(frames.Paths) != 1 {
		t.Fatalf("frames=%d", len(frames.Paths))
	}
	data, err := os.ReadFile(frames.Paths[0])
	if err != nil {
		t.Fatal(err)
	}
	image, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || image.Width != 160 || image.Height != 120 {
		t.Fatalf("invalid frame: %+v err=%v", image, err)
	}
	// Explicitly clean before os.Exit; it prevents the Go test harness from
	// adding PASS text to the child's JSON response.
	audio.Cleanup()
	frames.Cleanup()
	if err := json.NewEncoder(os.Stdout).Encode(mediaProcessResult{ffmpeg, probe, duration, len(wav), len(frames.Paths)}); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

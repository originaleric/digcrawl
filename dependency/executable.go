// Package dependency resolves optional external executables without relying on
// a host application's shell setup. It does not install software or mutate PATH.
package dependency

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Code string

const (
	NotFound           Code = "not_found"
	InvalidConfigured  Code = "invalid_configured_executable"
	NotExecutable      Code = "not_executable"
	CheckFailed        Code = "check_failed"
	RuntimeUnavailable Code = "runtime_unavailable"
)

// Error preserves a machine-readable cause and an actionable recovery hint.
type Error struct {
	Code Code   `json:"code"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
	Hint string `json:"hint"`
	Err  error  `json:"-"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s is not available: %s (%s); %s", e.Name, e.Code, e.Path, e.Hint)
}
func (e *Error) Unwrap() error { return e.Err }

type Executable struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Source string `json:"source"`
}

// Resolve treats an empty setting or the default executable name as automatic
// discovery. Any other setting is authoritative and never silently falls back.
func Resolve(name, configured string) (Executable, error) {
	choices, err := Candidates(name, configured)
	if err != nil {
		return Executable{}, err
	}
	return choices[0], nil
}

// ResolveExpandedFrom resolves a setting whose variables have already been
// expanded. It preserves literal dollar signs, including in command names.
func ResolveExpandedFrom(name, expanded, baseDir string) (Executable, error) {
	choices, err := candidatesExpanded(name, expanded, expanded, standardDirs(), os.Getenv("PATH"), baseDir)
	if err != nil {
		return Executable{}, err
	}
	return choices[0], nil
}

// Candidates returns executable candidates in deterministic order. Callers
// such as Python setup can reject an unsupported version and try the next one.
func Candidates(name, configured string) ([]Executable, error) {
	return candidates(name, configured, standardDirs(), os.Getenv("PATH"))
}

func candidates(name, configured string, dirs []string, pathEnv string) ([]Executable, error) {
	configured = strings.TrimSpace(configured)
	expanded, err := ExpandPath(configured)
	if err != nil {
		return nil, &Error{Code: InvalidConfigured, Name: name, Path: configured, Hint: "set the environment variables referenced by the executable override, or remove the override", Err: err}
	}
	return candidatesExpanded(name, configured, expanded, dirs, pathEnv, "")
}

func candidatesExpanded(name, configured, expanded string, dirs []string, pathEnv, baseDir string) ([]Executable, error) {
	if expanded != "" && expanded != name {
		var paths []string
		if filepath.IsAbs(expanded) || strings.ContainsAny(expanded, `/\`) {
			if !filepath.IsAbs(expanded) && baseDir != "" {
				expanded = filepath.Join(baseDir, expanded)
			}
			paths = []string{expanded}
		} else {
			for _, dir := range filepath.SplitList(pathEnv) {
				if filepath.IsAbs(dir) {
					paths = append(paths, filepath.Join(dir, expanded))
				}
			}
		}
		var cause error
		code := InvalidConfigured
		for _, path := range paths {
			if absolute, err := executablePath(path); err == nil {
				return []Executable{{Name: name, Path: absolute, Source: "configured"}}, nil
			} else {
				cause = err
				if errors.Is(err, os.ErrPermission) {
					code = NotExecutable
				}
			}
		}
		return nil, &Error{Code: code, Name: name, Path: configured, Hint: "fix the configured executable path and permissions, or remove the override to enable automatic discovery", Err: cause}
	}
	var result []Executable
	var rejectedPath string
	var rejectedErr error
	seen := map[string]bool{}
	appendDir := func(dir, source string) {
		// Relative PATH entries make dependency selection depend on the host's
		// working directory and can execute an unintended local program.
		if !filepath.IsAbs(dir) {
			return
		}
		path := filepath.Join(dir, name)
		if absolute, err := executablePath(path); err == nil {
			if !seen[absolute] {
				seen[absolute] = true
				result = append(result, Executable{Name: name, Path: absolute, Source: source})
			}
		} else if errors.Is(err, os.ErrPermission) && rejectedPath == "" {
			rejectedPath, rejectedErr = path, err
		}
	}
	for _, dir := range dirs {
		appendDir(dir, "platform")
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		appendDir(dir, "PATH")
	}
	if len(result) == 0 {
		if rejectedPath != "" {
			return nil, &Error{Code: NotExecutable, Name: name, Path: rejectedPath, Hint: "repair executable permissions or reinstall the dependency", Err: rejectedErr}
		}
		return nil, &Error{Code: NotFound, Name: name, Hint: InstallHint(name)}
	}
	return result, nil
}

// ExpandPath expands explicit settings without filesystem searches. Empty
// variables are errors even if the remaining text happens to name a valid file.
func ExpandPath(configured string) (string, error) {
	validEnv := true
	expanded := os.Expand(strings.TrimSpace(configured), func(key string) string {
		value := os.Getenv(key)
		if value == "" {
			validEnv = false
		}
		return value
	})
	if !validEnv {
		return "", fmt.Errorf("executable path references an empty environment variable")
	}
	if strings.HasPrefix(expanded, "~/") || strings.HasPrefix(expanded, "~\\") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		expanded = filepath.Join(home, expanded[2:])
	}
	return expanded, nil
}

func executablePath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// LookPath handles executable extensions on Windows and executable bits on
	// Unix. An absolute input never searches the calling process's PATH.
	resolved, err := exec.LookPath(absolute)
	if err != nil {
		return "", err
	}
	return resolved, nil
}

// AtPath validates a literal filesystem path without expanding it again. Use
// this for paths already returned by discovery or derived from a resolved path.
func AtPath(name, path string) (Executable, error) {
	absolute, err := executablePath(path)
	if err != nil {
		code := InvalidConfigured
		if errors.Is(err, os.ErrPermission) {
			code = NotExecutable
		}
		return Executable{}, &Error{Code: code, Name: name, Path: path, Hint: "fix the executable path and permissions, or reinstall the dependency", Err: err}
	}
	return Executable{Name: name, Path: absolute, Source: "configured"}, nil
}

func standardDirs() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		dirs := []string{"/opt/homebrew/bin", "/usr/local/bin"}
		if runtime.GOARCH != "arm64" {
			dirs[0], dirs[1] = dirs[1], dirs[0]
		}
		// Versioned Homebrew Python installations can be keg-only. Include
		// supported minor versions rather than selecting a newer unsupported one.
		for _, prefix := range append([]string(nil), dirs...) {
			for _, minor := range []string{"13", "12", "11", "10", "9"} {
				dirs = append(dirs, filepath.Join(filepath.Dir(prefix), "opt", "python@3."+minor, "bin"))
			}
		}
		return append(dirs, "/usr/bin", "/bin", filepath.Join(home, ".local", "bin"))
	case "windows":
		var dirs []string
		if root := os.Getenv("ProgramFiles"); root != "" {
			dirs = append(dirs, filepath.Join(root, "ffmpeg", "bin"))
		}
		if root := os.Getenv("LOCALAPPDATA"); root != "" {
			for _, minor := range []string{"313", "312", "311", "310", "39"} {
				dirs = append(dirs, filepath.Join(root, "Programs", "Python", "Python"+minor))
			}
		}
		return dirs
	default:
		return []string{"/usr/local/bin", "/usr/bin", "/bin", filepath.Join(home, ".local", "bin")}
	}
}

func InstallHint(name string) string {
	if name == "yt-dlp" {
		return "install yt-dlp from its official distribution or with `pipx install yt-dlp`, then rerun the media request"
	}
	if strings.HasPrefix(name, "python") || name == "py" {
		return "install Python 3.9–3.13, then run `digcrawl asr setup`; use --python <absolute-path> for a custom installation"
	}
	if name == "ffmpeg" || name == "ffprobe" {
		switch runtime.GOOS {
		case "darwin":
			return "install FFmpeg with `brew install ffmpeg`, or configure FFmpegPath with an absolute path"
		case "windows":
			return "install FFmpeg with `winget install --id Gyan.FFmpeg -e`, or configure FFmpegPath with an absolute path"
		default:
			return "install FFmpeg using your distribution package manager (Debian/Ubuntu: `sudo apt-get install ffmpeg`), or configure FFmpegPath with an absolute path"
		}
	}
	return "install the command or configure its absolute executable path"
}

type Diagnostic struct {
	Executable
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Failure   *Error `json:"failure,omitempty"`
}

// Inspect reports this process's dependency environment only. Version checks
// are bounded; raw subprocess errors/output are not included in failure text.
func Inspect(ctx context.Context, name, configured string, versionArgs ...string) Diagnostic {
	e, err := Resolve(name, configured)
	if err != nil {
		d := Diagnostic{Executable: Executable{Name: name}}
		errors.As(err, &d.Failure)
		return d
	}
	return InspectExecutable(ctx, e, versionArgs...)
}

func InspectExecutable(ctx context.Context, e Executable, versionArgs ...string) Diagnostic {
	d := Diagnostic{Executable: e, Available: true}
	if len(versionArgs) == 0 {
		return d
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(checkCtx, e.Path, versionArgs...)
	cmd.WaitDelay = 100 * time.Millisecond
	output := &limitedOutput{}
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	if checkCtx.Err() != nil {
		err = checkCtx.Err()
	}
	if err != nil {
		d.Available = false
		d.Failure = &Error{Code: CheckFailed, Name: e.Name, Path: e.Path, Hint: "verify or reinstall this executable, then rerun the dependency check", Err: err}
		return d
	}
	d.Version = strings.TrimSpace(strings.SplitN(output.text, "\n", 2)[0])
	return d
}

type limitedOutput struct{ text string }

func (b *limitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := 1024 - len(b.text); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		b.text += string(p)
	}
	return n, nil
}

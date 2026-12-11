package asr

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/originaleric/digcrawl/config"
	"github.com/originaleric/digcrawl/dependency"
)

// InspectLocalDependency describes the command/interpreter selected by local
// ASR without materializing a runner, downloading a model, or installing Python.
// Model readiness remains the responsibility of CheckReadiness.
func InspectLocalDependency(ctx context.Context, cfg config.ASRConfig) dependency.Diagnostic {
	command, err := expandLocalCommand(cfg.LocalCommand)
	if err != nil {
		d := dependency.Diagnostic{Executable: dependency.Executable{Name: "local ASR command"}}
		errors.As(err, &d.Failure)
		return d
	}
	managedDefault := len(cfg.LocalArgs) == 0 && (command == "faster-whisper" || command == "faster_whisper")
	if !managedDefault {
		e, err := dependency.ResolveExpandedFrom(localExecutableName(command), command, cfg.LocalCommandBaseDir)
		if err != nil {
			d := dependency.Diagnostic{Executable: dependency.Executable{Name: "local ASR command"}}
			errors.As(err, &d.Failure)
			return d
		}
		return dependency.InspectExecutable(ctx, e)
	}
	runtimePython := localASRRuntimePython(localASRRuntimeDir(cfg.ModelCacheDirOrDefault()))
	if runtimePython == "" {
		e, err := dependency.ResolveExpandedFrom("faster-whisper", command, cfg.LocalCommandBaseDir)
		if err == nil {
			return dependency.InspectExecutable(ctx, e)
		}
	}
	python, err := resolvePythonInterpreter(ctx, cfg.ModelCacheDirOrDefault())
	if err != nil {
		failure := &dependency.Error{Code: dependency.RuntimeUnavailable, Name: "ASR Python", Path: runtimePython, Hint: "run `digcrawl asr setup` with the same --config and --scope as transcription", Err: err}
		return dependency.Diagnostic{Executable: dependency.Executable{Name: "ASR Python", Path: runtimePython}, Failure: failure}
	}
	d := dependency.InspectExecutable(ctx, python, "--version")
	return d
}

func expandLocalCommand(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "faster-whisper", nil
	}
	expanded, err := dependency.ExpandPath(raw)
	if err != nil {
		return "", &dependency.Error{Code: dependency.InvalidConfigured, Name: "local ASR command", Path: raw, Hint: "set the command's environment variables or configure ASR.LocalCommand / --local-command explicitly", Err: err}
	}
	return expanded, nil
}

// dependencyFailure preserves errors.As for callers while adding an ASR repair
// entry point to errors from a damaged or missing prepared runtime.
func dependencyFailure(err error) error {
	var failure *dependency.Error
	if err == nil || errors.As(err, &failure) {
		return err
	}
	return fmt.Errorf("%w: %v", &dependency.Error{Code: dependency.RuntimeUnavailable, Name: "local ASR runtime", Hint: "run `digcrawl asr setup` with the same --config and --scope as transcription", Err: err}, err)
}

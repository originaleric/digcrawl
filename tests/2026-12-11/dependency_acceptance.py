#!/usr/bin/env python3
"""Local CLI acceptance using installed FFmpeg; no network/model downloads."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", required=True)
    args = parser.parse_args()
    binary = str(Path(args.binary).resolve())
    scenarios = {"terminal": os.environ.get("PATH", ""), "minimal": "/usr/bin:/bin", "empty": ""}
    evidence = {"scenarios": {}, "negative_checks": {}}
    with tempfile.TemporaryDirectory(prefix="digcrawl-dependency-acceptance-") as tmp:
        cwd = Path(tmp)
        profile = cwd / "root.yaml"
        profile.write_text("ASR:\n  Enabled: true\n  Provider: stub\n  FFmpegPath: ffmpeg\n")
        baseline = None
        media = cwd / "synthetic.mp4"

        def run(argv, env, expected=0):
            result = subprocess.run(argv, cwd=cwd, env=env, text=True, capture_output=True, timeout=30)
            assert result.returncode == expected, (argv, result.returncode, result.stdout, result.stderr)
            return result

        for label, path in scenarios.items():
            env = dict(os.environ, PATH=path)
            report = json.loads(run([binary, "doctor", "--dependencies", "--config", str(profile), "--scope", "root"], env).stdout)
            assert report["scope"] == "current_process" and report["pid"] > 0
            dependencies = report["dependencies"]
            assert all(d["available"] and d["version"] and Path(d["path"]).is_absolute() for d in dependencies)
            if baseline is None:
                baseline = dependencies
                run([dependencies[0]["path"], "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:s=160x120:r=10", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000", "-t", "1", "-c:v", "mpeg4", "-c:a", "aac", str(media)], env)
            assert dependencies == baseline, (label, dependencies, baseline)
            result = json.loads(run([binary, "asr", "transcribe", str(media), "--config", str(profile), "--scope", "root"], env).stdout)
            assert result["provider"] == "stub" and result["text"] == "stub ASR transcript"
            assert result["audio"]["size_bytes"] >= 32000 and result["audio"]["sample_rate"] == 16000
            evidence["scenarios"][label] = {"dependencies": dependencies, "provider": result["provider"], "audio_bytes": result["audio"]["size_bytes"]}

        profile.write_text("ASR:\n  Enabled: true\n  Provider: stub\n  FFmpegPath: '${DIGCRAWL_TEST_VALID_FFMPEG}'\n")
        env = dict(os.environ, PATH="", DIGCRAWL_TEST_VALID_FFMPEG=baseline[0]["path"])
        report = json.loads(run([binary, "doctor", "--dependencies", "--config", str(profile), "--scope", "root"], env).stdout)
        assert report["dependencies"][0]["source"] == "configured" and report["dependencies"][0]["available"]
        run([binary, "asr", "transcribe", str(media), "--config", str(profile), "--scope", "root"], env)
        evidence["valid_env_override"] = "configured_executable_used_with_empty_PATH"

        literal_dir = cwd / "$slot"
        literal_dir.mkdir()
        for dep in baseline:
            (literal_dir / dep["name"]).symlink_to(dep["path"])
        env = dict(os.environ, PATH="", DIGCRAWL_TEST_VALID_FFMPEG=str(literal_dir / "ffmpeg"))
        report = json.loads(run([binary, "doctor", "--dependencies", "--config", str(profile), "--scope", "root"], env).stdout)
        assert all(d["available"] and "$slot" in d["path"] for d in report["dependencies"])
        run([binary, "asr", "transcribe", str(media), "--config", str(profile), "--scope", "root"], env)
        evidence["literal_dollar_path"] = "doctor_and_ASR_succeeded_without_reexpansion"

        ocr_profile = cwd / "ocr.yaml"
        ocr_profile.write_text("ASR:\n  Enabled: false\n  FFmpegPath: " + json.dumps(baseline[0]["path"]) + "\nOCR:\n  Enabled: true\n  Provider: stub\n  VideoFrames:\n    Enabled: true\n    FFmpegPath: " + json.dumps(str(cwd / "missing" / "ffmpeg")) + "\n")
        env = dict(os.environ, PATH="/usr/bin:/bin")
        report = json.loads(run([binary, "doctor", "--dependencies", "--config", str(ocr_profile), "--scope", "root"], env, expected=1).stdout)
        assert report["dependencies"] and all(d["usage"] == "ocr" and not d["available"] for d in report["dependencies"])
        run([binary, "video", str(media), "--config", str(ocr_profile), "--mode", "ocr"], env, expected=1)
        evidence["ocr_dependency"] = "doctor_and_execution_reject_same_invalid_OCR_path"

        ocr_profile.write_text("OCR:\n  Enabled: true\n  Provider: stub\n  VideoFrames:\n    Enabled: true\n    FFmpegPath: " + json.dumps(baseline[0]["path"]) + "\n")
        report = json.loads(run([binary, "doctor", "--dependencies", "--config", str(ocr_profile)], env).stdout)
        assert report["dependencies"] and all(d["usage"] == "ocr" and d["available"] for d in report["dependencies"])
        evidence["ocr_only_profile"] = "supported_without_ASR_section"

        for label, setting in {"invalid_override": str(cwd / "missing" / "ffmpeg"), "empty_env_override": "${DIGCRAWL_TEST_EMPTY_FFMPEG}", "partial_empty_env_override": "${DIGCRAWL_TEST_EMPTY_FFMPEG}/usr/bin/true"}.items():
            profile.write_text("ASR:\n  Enabled: true\n  Provider: stub\n  FFmpegPath: " + json.dumps(setting) + "\n")
            env = dict(os.environ, PATH="/usr/bin:/bin", DIGCRAWL_TEST_EMPTY_FFMPEG="")
            report = json.loads(run([binary, "doctor", "--dependencies", "--config", str(profile), "--scope", "root"], env, expected=1).stdout)
            failure = report["dependencies"][0]
            assert not failure["available"] and failure["failure"]["code"] == "invalid_configured_executable"
            result = run([binary, "asr", "transcribe", str(media), "--config", str(profile), "--scope", "root"], env, expected=1)
            assert "invalid_configured_executable" in result.stderr
            evidence["negative_checks"][label] = "rejected_by_doctor_and_execution"

        # Explicit scope must select Skill settings even when root ASR is broken.
        mixed = cwd / "mixed.yaml"
        mixed.write_text("ASR:\n  Enabled: true\n  Provider: stub\n  FFmpegPath: " + json.dumps(str(cwd / "missing" / "ffmpeg")) + "\nSkill:\n  ASR:\n    Enabled: true\n    Provider: stub\n    FFmpegPath: ffmpeg\n")
        env = dict(os.environ, PATH="/usr/bin:/bin")
        report = json.loads(run([binary, "doctor", "--dependencies", "--config", str(mixed), "--scope", "skill"], env).stdout)
        assert report["dependencies"] == baseline
        result = json.loads(run([binary, "asr", "transcribe", str(media), "--config", str(mixed), "--scope", "skill"], env).stdout)
        assert result["text"] == "stub ASR transcript"
        evidence["scope_check"] = "skill_settings_selected_independently_of_broken_root_ASR"

        # Diagnostics do not create model/running-service state in the CWD.
        assert not (cwd / "storage").exists()
    print(json.dumps(evidence, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()

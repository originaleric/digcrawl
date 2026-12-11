#!/usr/bin/env python3
"""Targeted offline CLI checks for expansion and root/Skill command anchoring."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", required=True)
    parser.add_argument("--runner", required=True)
    args = parser.parse_args()
    binary = str(Path(args.binary).resolve())
    with tempfile.TemporaryDirectory(prefix="digcrawl-path-boundary-") as tmp:
        root = Path(tmp)
        work = root / "work"
        profile_dir = root / "profile"
        literal = root / "$slot"
        for path in [work, profile_dir / "bin", literal]:
            path.mkdir(parents=True)
        for path in [work / "cwd-runner", profile_dir / "bin" / "custom-asr", literal / "custom-asr"]:
            shutil.copy2(args.runner, path)
            path.chmod(0o700)

        def run(argv, env, expected=0):
            r = subprocess.run(argv, env=env, cwd=work, capture_output=True, text=True, timeout=15)
            assert r.returncode == expected, (argv, r.returncode, r.stdout, r.stderr)
            return r

        env = dict(os.environ, DIGCRAWL_TEST_LOCAL_ASR_MODE="transcript", DIGCRAWL_REVIEW_RUNNER=str(literal / "custom-asr"), DIGCRAWL_REVIEW_FFMPEG_NAME="ffmpeg")
        ffmpeg = json.loads(run([binary, "doctor", "--dependencies"], env).stdout)["dependencies"][0]["path"]
        video = work / "video.mp4"
        run([ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:s=160x120:r=10", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000", "-t", "1", "-c:v", "mpeg4", "-c:a", "aac", str(video)], env)
        evidence = []
        for scope, command in [("root", "${DIGCRAWL_REVIEW_RUNNER}"), ("skill", "${DIGCRAWL_REVIEW_RUNNER}"), ("skill", "./bin/custom-asr")]:
            settings = {"Enabled": True, "Provider": "local", "LocalCommand": command, "FFmpegPath": "${DIGCRAWL_REVIEW_FFMPEG_NAME}", "ModelCacheDir": str(root / "models")}
            body = {"ASR": settings} if scope == "root" else {"Skill": {"ASR": settings}}
            profile = profile_dir / "config.yaml"
            profile.write_text(json.dumps(body))  # JSON is valid YAML.
            for label, path_env in [("terminal", os.environ.get("PATH", "")), ("minimal", "/usr/bin:/bin"), ("empty", "")]:
                env["PATH"] = path_env
                report = json.loads(run([binary, "doctor", "--dependencies", "--config", str(profile), "--scope", scope], env).stdout)
                assert all(d["available"] for d in report["dependencies"])
                run([binary, "asr", "check", "--config", str(profile), "--scope", scope], env)
                result = json.loads(run([binary, "asr", "transcribe", str(video), "--config", str(profile), "--scope", scope], env).stdout)
                assert result["text"] == "local transcript" and result["audio"]["size_bytes"] >= 32000
                evidence.append({"scope": scope, "setting": command, "PATH": label, "result": "passed"})
            if scope == "skill":
                run([binary, "asr", "transcribe", str(video), "--config", str(profile), "--scope", scope, "--local-command", "./cwd-runner"], env)
        # An empty variable remains an explicit error in both configuration domains.
        env["DIGCRAWL_REVIEW_RUNNER"] = ""
        for scope in ["root", "skill"]:
            settings["LocalCommand"] = "${DIGCRAWL_REVIEW_RUNNER}"
            profile.write_text(json.dumps({"ASR": settings} if scope == "root" else {"Skill": {"ASR": settings}}))
            run([binary, "asr", "check", "--config", str(profile), "--scope", scope], env, expected=1)
        print(json.dumps({"scenarios": evidence, "CLI_relative_override": "passed", "empty_variable_rejection": "passed"}, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()

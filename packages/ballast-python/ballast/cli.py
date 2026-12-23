from __future__ import annotations

import argparse
import hashlib
import io
import json
import os
import re
import shutil
import subprocess
import sys
import zipfile
from collections.abc import Callable
from dataclasses import dataclass, field
from functools import lru_cache
from importlib import metadata
from pathlib import Path

TARGETS = ["cursor", "claude", "opencode", "codex", "gemini"]
LANGUAGES = ["typescript", "python", "go", "ansible", "terraform", "dart", "docker"]
COMMON_AGENTS = [
    "local-dev",
    "docs",
    "cicd",
    "observability",
    "publishing",
    "git-hooks",
    "tasks",
    "plan-lifecycle",
    "spec-kit",
    "testing-process",
    "sdlc-tools",
    "core",
]
LANGUAGE_AGENTS = ["linting", "logging", "testing"]
AGENTS_BY_LANGUAGE = {
    "typescript": COMMON_AGENTS + LANGUAGE_AGENTS,
    "python": COMMON_AGENTS + LANGUAGE_AGENTS,
    "go": COMMON_AGENTS + LANGUAGE_AGENTS,
    "ansible": COMMON_AGENTS + LANGUAGE_AGENTS,
    "terraform": COMMON_AGENTS + LANGUAGE_AGENTS,
    "dart": COMMON_AGENTS + LANGUAGE_AGENTS,
    "docker": COMMON_AGENTS + LANGUAGE_AGENTS,
}
COMMON_SKILLS = [
    "owasp-security-scan",
    "aws-health-review",
    "aws-live-health-review",
    "aws-weekly-security-review",
    "github-health-check",
    "github-pr-copilot-cycle",
    "github-pr-review-cycle",
    "ballast-audit",
    "agent-performance-audit",
    "ballast-project-maintenance",
    "docker-registry-publish",
    "git-branch-cleanup",
    "speckit-bootstrap",
    "speckit-reverse-engineer",
    "speckit-delivery",
]
SKILLS_BY_LANGUAGE = {
    "typescript": COMMON_SKILLS,
    "python": COMMON_SKILLS,
    "go": COMMON_SKILLS,
    "ansible": COMMON_SKILLS,
    "terraform": COMMON_SKILLS,
    "dart": COMMON_SKILLS,
    "docker": COMMON_SKILLS,
}
GIT_HOOKS_GUIDANCE_TOKEN = "{{BALLAST_GIT_HOOKS_GUIDANCE}}"
GIT_HOOKS_PRE_COMMIT_GLOB_TOKEN = "{{BALLAST_GIT_HOOKS_PRE_COMMIT_GLOB}}"
DEPLOYMENT_MODEL_GUIDANCE_TOKEN = "{{BALLAST_DEPLOYMENT_MODEL_GUIDANCE}}"
TASK_SYSTEM_GUIDANCE_TOKEN = "{{BALLAST_TASK_SYSTEM_GUIDANCE}}"
TASK_SYSTEM_TOKEN = "{{taskSystem}}"
DEFAULT_TASK_SYSTEM = "github"
TASK_SYSTEMS = ["github", "jira", "linear", "none"]
DEPLOYMENT_MODELS = ["none", "kubernetes", "serverless", "server", "docker", "hosted"]
# Built-in code review agents. A repository may also name its own reviewer
# skill as "skill:<skill-name>", so this list is not the whole valid space.
CODE_REVIEWERS = ["copilot", "bosun", "none"]
DEFAULT_CODE_REVIEWER = "copilot"
PR_REVIEW_CYCLE_SKILL_ID = "github-pr-review-cycle"
CUSTOM_CODE_REVIEWER_PATTERN = re.compile(r"^skill:[a-z0-9][a-z0-9-]*$")
PUBLISHING_PROFILE_ALIASES = {
    "app": "apps",
    "library": "libraries",
    "sdk": "sdks",
}
PUBLISHING_PROFILES = ["cli", "apps", "web", "api", "libraries", "sdks", "apt", "brew"]
DEFAULT_LANGUAGE_TOOLS = {
    "python": ["uv", "pyenv"],
    "typescript": ["pnpm", "corepack"],
    "go": ["go", "gofumpt", "golangci-lint"],
    "terraform": ["tfenv", "tflint", "trivy"],
    "ansible": ["ansible-lint", "molecule"],
    "dart": ["flutter", "fvm"],
    "docker": ["docker", "hadolint", "trivy"],
}


def with_implicit_agents(agents: list[str]) -> list[str]:
    resolved = list(agents)
    if "linting" in resolved and "git-hooks" not in resolved:
        resolved.append("git-hooks")
    if "testing" in resolved and "testing-process" not in resolved:
        resolved.append("testing-process")
    # Every Ballast-managed repository gets the SDLC tool guidance.
    if resolved and "sdlc-tools" not in resolved:
        resolved.append("sdlc-tools")
    return resolved


def cli_version() -> str:
    return ballast_version()


@dataclass
class InstallResult:
    installed: list[str] = field(default_factory=list)
    # (agent, suffix, path). The path is recorded at write time rather than
    # recomputed for reporting, so the log cannot name a destination the run
    # did not write.
    installed_rules: list[tuple[str, str, Path]] = field(default_factory=list)
    installed_skills: list[str] = field(default_factory=list)
    installed_support_files: list[str] = field(default_factory=list)
    skipped: list[str] = field(default_factory=list)
    skipped_support_files: list[str] = field(default_factory=list)
    declined_support_files: list[str] = field(default_factory=list)
    errors: list[tuple[str, str]] = field(default_factory=list)


def package_root() -> Path:
    repo_root = os.environ.get("BALLAST_REPO_ROOT")
    if repo_root:
        root = Path(repo_root).resolve()
        if (root / "agents").exists():
            return root
        raise FileNotFoundError(f"BALLAST_REPO_ROOT does not contain agents/: {root}")
    return Path(__file__).resolve().parent


@lru_cache(maxsize=1)
def resolve_agents_root() -> Path:
    root = package_root()
    packaged = root / "agents"
    if packaged.exists():
        return packaged

    legacy_repo_agents = Path(__file__).resolve().parents[3] / "agents"
    if legacy_repo_agents.exists():
        return legacy_repo_agents

    raise FileNotFoundError(
        "Unable to locate Ballast agents content. Reinstall ballast-python or set BALLAST_REPO_ROOT to a ballast repo checkout."
    )


def rulesrc_filename(language: str) -> str:
    return ".rulesrc.json"


def legacy_rulesrc_filename(language: str) -> str:
    if language == "typescript":
        return ".rulesrc.ts.json"
    return f".rulesrc.{language}.json"


def normalize_target_tokens(raw: object | None) -> list[str]:
    if raw is None:
        return []
    if isinstance(raw, str):
        values = [raw]
    elif isinstance(raw, list):
        values = raw
    else:
        return []
    targets: list[str] = []
    for value in values:
        if not isinstance(value, str):
            continue
        for item in value.split(","):
            token = item.strip().lower()
            if token and token not in targets:
                targets.append(token)
    return targets


def has_git_boundary(directory: Path) -> bool:
    git_path = directory / ".git"
    if not git_path.exists():
        return False
    if git_path.is_file():
        return True
    return (git_path / "HEAD").exists() or (git_path / "config").exists()


def has_dockerfile_marker(directory: Path) -> bool:
    try:
        return any(
            entry.is_file()
            and (
                entry.name == "Dockerfile"
                or entry.name == "Containerfile"
                or entry.name.startswith("Dockerfile.")
                or entry.name.startswith("Containerfile.")
            )
            for entry in directory.iterdir()
        )
    except OSError:
        return False


@lru_cache(maxsize=1)
def ballast_version() -> str:
    try:
        return metadata.version("ballast-python")
    except metadata.PackageNotFoundError:
        pyproject = Path(__file__).resolve().parents[1] / "pyproject.toml"
        if pyproject.exists():
            match = re.search(
                r'(?m)^version = "([^"]+)"$', pyproject.read_text(encoding="utf-8")
            )
            if match:
                return match.group(1)
    return "dev"


def agent_dir(agent: str, language: str) -> Path:
    if agent in COMMON_AGENTS:
        return resolve_agents_root() / "common" / agent
    return resolve_agents_root() / language / agent


@lru_cache(maxsize=1)
def resolve_skills_root() -> Path:
    root = package_root()
    packaged = root / "skills"
    if packaged.exists():
        return packaged

    legacy_repo_skills = Path(__file__).resolve().parents[3] / "skills"
    if legacy_repo_skills.exists():
        return legacy_repo_skills

    raise FileNotFoundError(
        "Unable to locate Ballast skills content. Reinstall ballast-python or set BALLAST_REPO_ROOT to a ballast repo checkout."
    )


def skill_dir(skill: str, language: str) -> Path:
    if skill in COMMON_SKILLS:
        return resolve_skills_root() / "common" / skill
    return resolve_skills_root() / language / skill


def resolve_project_root(cwd: Path) -> Path:
    start = cwd.resolve()
    for directory in [start, *start.parents]:
        has_pkg = (directory / "package.json").exists()
        has_go = (directory / "go.mod").exists()
        has_pyproject = (directory / "pyproject.toml").exists()
        has_ansible = any(
            (directory / marker).exists()
            for marker in (
                "ansible.cfg",
                "site.yml",
                "playbook.yml",
                "requirements.yml",
                "requirements.yaml",
            )
        )
        has_terraform = any(
            (directory / marker).exists()
            for marker in (
                ".terraform-version",
                "main.tf",
                "providers.tf",
                "versions.tf",
                "terraform.tf",
            )
        )
        has_dart = any(
            (directory / marker).exists()
            for marker in ("pubspec.yaml", "analysis_options.yaml", ".metadata")
        )
        has_docker = any(
            (directory / marker).exists()
            for marker in (
                "compose.yaml",
                "compose.yml",
                "docker-compose.yaml",
                "docker-compose.yml",
            )
        ) or has_dockerfile_marker(directory)
        has_any_cfg = (
            (directory / ".rulesrc.json").exists()
            or (directory / ".rulesrc.ts.json").exists()
            or any(
                (directory / legacy_rulesrc_filename(lang)).exists()
                for lang in LANGUAGES
            )
        )
        if (
            has_pkg
            or has_go
            or has_pyproject
            or has_ansible
            or has_terraform
            or has_dart
            or has_docker
            or has_any_cfg
        ):
            if directory != start and not has_git_boundary(directory):
                return start
            return directory
        if has_git_boundary(directory):
            return directory
    return start


def is_ci_mode() -> bool:
    return (
        os.environ.get("CI") in {"true", "1"}
        or os.environ.get("TF_BUILD") == "true"
        or os.environ.get("GITHUB_ACTIONS") == "true"
        or os.environ.get("GITLAB_CI") == "true"
    )


def normalize_discovery(raw: object | None) -> dict[str, object] | None:
    if not isinstance(raw, dict):
        return None
    normalized: list[str] = []
    exclude_paths = raw.get("excludePaths")
    if isinstance(exclude_paths, list):
        for item in exclude_paths:
            if not isinstance(item, str):
                continue
            token = item.strip()
            if token and token not in normalized:
                normalized.append(token)
    # Carried through so the wrapper's opt-in survives a backend rewrite of
    # .rulesrc.json. Only the wrapper scans for language profiles.
    include_submodules = raw.get("includeSubmodules") is True
    if not normalized and not include_submodules:
        return None
    discovery: dict[str, object] = {}
    if normalized:
        discovery["excludePaths"] = normalized
    if include_submodules:
        discovery["includeSubmodules"] = True
    return discovery


def normalize_tools(raw: object | None) -> dict[str, list[str]]:
    if not isinstance(raw, dict):
        return {}
    normalized: dict[str, list[str]] = {}
    for key, value in raw.items():
        if not isinstance(key, str) or not isinstance(value, list):
            continue
        language = key.strip().lower()
        if not language:
            continue
        tools: list[str] = []
        for item in value:
            if not isinstance(item, str):
                continue
            token = item.strip().lower()
            if token and token not in tools:
                tools.append(token)
        if tools:
            normalized[language] = tools
    return normalized


def normalize_publishing_profiles(raw: object | None) -> list[str]:
    if not isinstance(raw, list):
        return []
    normalized: list[str] = []
    for item in raw:
        if not isinstance(item, str):
            continue
        token = item.strip().lower()
        profile = PUBLISHING_PROFILE_ALIASES.get(token, token)
        if profile in PUBLISHING_PROFILES and profile not in normalized:
            normalized.append(profile)
    return normalized


def load_config(root: Path, language: str) -> dict[str, object] | None:
    file_path = root / rulesrc_filename(language)
    if not file_path.exists():
        file_path = root / legacy_rulesrc_filename(language)
    if not file_path.exists():
        return None
    try:
        data = json.loads(file_path.read_text(encoding="utf-8"))
        if not isinstance(data, dict):
            return None
        targets = normalize_target_tokens(data.get("targets"))
        legacy_target = data.get("target")
        if not targets and isinstance(legacy_target, str):
            targets = normalize_target_tokens(legacy_target)
        agents = data.get("agents")
        if not targets or not isinstance(agents, list):
            return None
        if not all(isinstance(item, str) for item in agents):
            return None
        ballast_version_value = data.get("ballastVersion")
        skills = data.get("skills")
        task_system = data.get("taskSystem")
        deployment_model = data.get("deploymentModel")
        code_reviewer = data.get("codeReviewer")
        hook_runner = data.get("hookRunner")
        publishing_profiles = data.get("publishingProfiles")
        discovery = normalize_discovery(data.get("discovery"))
        return {
            "targets": targets,
            "agents": agents,
            "skills": skills if isinstance(skills, list) else [],
            "ballastVersion": (
                ballast_version_value
                if isinstance(ballast_version_value, str)
                else None
            ),
            "languages": [
                item for item in data.get("languages", []) if isinstance(item, str)
            ]
            if isinstance(data.get("languages"), list)
            else [],
            "paths": {
                key: value
                for key, value in data.get("paths", {}).items()
                if isinstance(key, str)
                and isinstance(value, list)
                and all(isinstance(item, str) for item in value)
            }
            if isinstance(data.get("paths"), dict)
            else {},
            "tools": normalize_tools(data.get("tools")),
            "discovery": discovery,
            "taskSystem": task_system if isinstance(task_system, str) else None,
            "deploymentModel": (
                deployment_model.strip().lower()
                if isinstance(deployment_model, str)
                else None
            ),
            "codeReviewer": normalize_code_reviewer(code_reviewer) or None,
            "hookRunner": normalize_hook_runner(hook_runner),
            "publishingProfiles": normalize_publishing_profiles(publishing_profiles),
            "ruleProfile": (
                data["ruleProfile"].strip().lower()
                if isinstance(data.get("ruleProfile"), str)
                and data["ruleProfile"].strip().lower() in ("full", "minimal")
                else None
            ),
        }
    except Exception:
        return None


def normalize_code_reviewer(value: object) -> str:
    """Return a valid reviewer, or "" when the value is unusable.

    A "skill:<name>" reference names a skill the user owns, so it is validated
    by shape rather than against Ballast's registry.
    """
    if not isinstance(value, str):
        return ""
    reviewer = value.strip().lower()
    if reviewer in CODE_REVIEWERS or CUSTOM_CODE_REVIEWER_PATTERN.match(reviewer):
        return reviewer
    return ""


def save_config(
    root: Path,
    language: str,
    target: str | list[str],
    agents: list[str],
    skills: list[str] | None = None,
    deployment_model: str | None = None,
    task_system: str | None = None,
    code_reviewer: str | None = None,
) -> None:
    file_path = root / rulesrc_filename(language)
    languages: list[str] = []
    paths: dict[str, list[str]] = {}
    existing_discovery: dict[str, object] | None = None
    existing_task_system: str | None = None
    existing_deployment_model: str | None = None
    existing_code_reviewer: str | None = None
    existing_hook_runner: str | None = None
    existing_rule_profile: str | None = None
    existing_publishing_profiles: list[str] = []
    tools: dict[str, list[str]] = {}
    if file_path.exists():
        try:
            raw = json.loads(file_path.read_text(encoding="utf-8"))
            if isinstance(raw, dict):
                existing_languages = raw.get("languages")
                existing_paths = raw.get("paths")
                if isinstance(existing_languages, list) and all(
                    isinstance(item, str) for item in existing_languages
                ):
                    languages = list(existing_languages)
                if isinstance(existing_paths, dict):
                    for key, value in existing_paths.items():
                        if (
                            isinstance(key, str)
                            and isinstance(value, list)
                            and all(isinstance(item, str) for item in value)
                        ):
                            paths[key] = list(value)
                tools = normalize_tools(raw.get("tools"))
                existing_discovery = normalize_discovery(raw.get("discovery"))
                if isinstance(raw.get("taskSystem"), str):
                    existing_task_system = raw["taskSystem"].strip().lower()
                if isinstance(raw.get("deploymentModel"), str):
                    existing_deployment_model = raw["deploymentModel"].strip().lower()
                existing_code_reviewer = (
                    normalize_code_reviewer(raw.get("codeReviewer")) or None
                )
                existing_hook_runner = normalize_hook_runner(raw.get("hookRunner"))
                if isinstance(raw.get("ruleProfile"), str):
                    existing_rule_profile = raw["ruleProfile"].strip().lower()
                existing_publishing_profiles = normalize_publishing_profiles(
                    raw.get("publishingProfiles")
                )
        except (OSError, json.JSONDecodeError):
            # Invalid/unreadable existing config should fall back to defaults
            # while preserving current save behavior.
            pass

    if language not in languages:
        languages.append(language)
    for item in languages:
        if item not in paths or not paths[item]:
            paths[item] = ["."]
        normalized_language = item.strip().lower()
        if normalized_language and not tools.get(normalized_language):
            default_tools = DEFAULT_LANGUAGE_TOOLS.get(normalized_language, [])
            if default_tools:
                tools[normalized_language] = list(default_tools)

    targets = normalize_target_tokens(target)
    normalized_deployment_model = (
        (deployment_model or existing_deployment_model or "").strip().lower()
    )
    normalized_task_system = normalize_task_system(
        task_system or existing_task_system or ""
    )
    requested_code_reviewer = (code_reviewer or existing_code_reviewer or "").strip()
    normalized_code_reviewer = normalize_code_reviewer(requested_code_reviewer)
    if requested_code_reviewer and not normalized_code_reviewer:
        raise ValueError(
            "invalid codeReviewer "
            f"{requested_code_reviewer!r}; use one of: {', '.join(CODE_REVIEWERS)}, "
            "or skill:<skill-name>"
        )
    if (
        normalized_deployment_model
        and normalized_deployment_model not in DEPLOYMENT_MODELS
    ):
        raise ValueError(
            "invalid deploymentModel "
            f"{normalized_deployment_model!r}; use one of: {', '.join(DEPLOYMENT_MODELS)}"
        )
    if normalized_task_system and normalized_task_system not in TASK_SYSTEMS:
        raise ValueError(
            "invalid taskSystem "
            f"{normalized_task_system!r}; use one of: {', '.join(TASK_SYSTEMS)}"
        )
    payload: dict[str, object] = {
        "targets": targets,
        "agents": agents,
        "skills": skills or [],
        "ballastVersion": ballast_version(),
        "languages": languages,
        "paths": paths,
    }
    if tools:
        payload["tools"] = tools
    if existing_discovery is not None:
        payload["discovery"] = existing_discovery
    if normalized_task_system:
        payload["taskSystem"] = normalized_task_system
    if normalized_deployment_model:
        payload["deploymentModel"] = normalized_deployment_model
    if normalized_code_reviewer:
        payload["codeReviewer"] = normalized_code_reviewer
    # The hook runner is a deliberate choice; rebuilding the config without it
    # would silently migrate a prek repository back to pre-commit guidance.
    if existing_hook_runner:
        payload["hookRunner"] = existing_hook_runner
    if existing_rule_profile in ("full", "minimal"):
        payload["ruleProfile"] = existing_rule_profile
    # publishingProfiles scopes which publishing rules load into every session.
    # Rebuilding the config without it silently restores the full default set.
    if existing_publishing_profiles:
        payload["publishingProfiles"] = existing_publishing_profiles

    file_path.write_text(
        json.dumps(payload, indent=2),
        encoding="utf-8",
    )


def compare_versions(left: str, right: str) -> int:
    if left == right:
        return 0
    try:
        left_parts = [int(part) for part in left.split(".")]
    except ValueError:
        left_parts = []
        left_numeric = False
    else:
        left_numeric = True
    try:
        right_parts = [int(part) for part in right.split(".")]
    except ValueError:
        right_parts = []
        right_numeric = False
    else:
        right_numeric = True
    if left_numeric and not right_numeric:
        return 1
    if not left_numeric and right_numeric:
        return -1
    if not left_numeric or not right_numeric:
        return -1 if left < right else 1
    length = max(len(left_parts), len(right_parts))
    for index in range(length):
        delta = (left_parts[index] if index < len(left_parts) else 0) - (
            right_parts[index] if index < len(right_parts) else 0
        )
        if delta != 0:
            return delta
    return 0


def latest_version(values: list[str | None]) -> str:
    versions = [value for value in values if isinstance(value, str) and value]
    if not versions:
        return ballast_version()
    current = versions[0]
    for value in versions[1:]:
        if compare_versions(value, current) > 0:
            current = value
    return current


def detect_installed_cli(name: str) -> dict[str, str | None]:
    cli_path = shutil.which(name)
    if cli_path is None:
        return {"name": name, "version": None, "path": None}
    result = subprocess.run(
        [name, "--version"], capture_output=True, text=True, check=False
    )
    version = result.stdout.strip() if result.returncode == 0 else None
    return {"name": name, "version": version, "path": cli_path}


def upgrade_command(name: str, version: str) -> str:
    _ = (name, version)
    return "ballast doctor --fix"


def build_doctor_report(
    current_cli: str,
    current_version: str,
    config_path: Path | None,
    config: dict[str, object] | None,
    installed: list[dict[str, str | None]],
) -> str:
    config_version = (
        config.get("ballastVersion")
        if isinstance(config, dict) and isinstance(config.get("ballastVersion"), str)
        else None
    )
    target_version = latest_version(
        [current_version, config_version]
        + [item.get("version") for item in installed if isinstance(item, dict)]
    )
    recommendations: list[str] = []
    needs_cli_fix = False

    for item in installed:
        version = item["version"]
        if version is None:
            needs_cli_fix = True
            continue
        if compare_versions(version, target_version) < 0:
            needs_cli_fix = True

    if needs_cli_fix:
        recommendations.append(
            "Run ballast doctor --fix to install or upgrade local Ballast CLIs."
        )

    if config_path is not None and (
        config_version is None or compare_versions(config_version, target_version) < 0
    ):
        targets = config.get("targets") if isinstance(config, dict) else None
        agents = config.get("agents") if isinstance(config, dict) else None
        if (
            isinstance(targets, list)
            and all(isinstance(target, str) for target in targets)
            and isinstance(agents, list)
            and all(isinstance(agent, str) for agent in agents)
        ):
            recommendations.append(
                f"Refresh {config_path.name} to Ballast {target_version}: "
                "ballast install --refresh-config"
            )
        else:
            recommendations.append(
                f"Refresh {config_path.name} with a current Ballast install command."
            )

    lines = [
        "Ballast doctor",
        f"Current CLI: {current_cli} {current_version}",
        "",
        "Installed CLIs:",
    ]
    for item in installed:
        if item["path"] is None:
            lines.append(f"- {item['name']}: not found")
            continue
        lines.append(
            f"- {item['name']}: {item['version'] or 'unknown'} ({item['path']})"
        )

    lines.extend(["", "Config:"])
    if config_path is None or config is None:
        lines.append("- .rulesrc.json: not found")
    else:
        lines.append(f"- file: {config_path}")
        lines.append(f"- ballastVersion: {config_version or 'missing'}")
        targets = config.get("targets")
        agents = config.get("agents")
        skills = config.get("skills")
        languages = config.get("languages")
        paths = config.get("paths")
        tools = config.get("tools")
        discovery = config.get("discovery")
        task_system = config.get("taskSystem")
        deployment_model = config.get("deploymentModel")
        publishing_profiles = config.get("publishingProfiles")
        if isinstance(targets, list) and all(
            isinstance(target, str) for target in targets
        ):
            lines.append(f"- targets: {', '.join(targets)}")
        if isinstance(agents, list) and all(isinstance(agent, str) for agent in agents):
            lines.append(f"- agents: {', '.join(agents)}")
        if isinstance(skills, list) and all(isinstance(skill, str) for skill in skills):
            lines.append(f"- skills: {', '.join(skills)}")
        if isinstance(languages, list) and all(
            isinstance(language, str) for language in languages
        ):
            lines.append(f"- languages: {', '.join(languages)}")
        if (
            isinstance(languages, list)
            and all(isinstance(language, str) for language in languages)
            and isinstance(paths, dict)
        ):
            formatted_paths = _format_config_paths(
                languages,
                {
                    key: value
                    for key, value in paths.items()
                    if isinstance(key, str)
                    and isinstance(value, list)
                    and all(isinstance(item, str) for item in value)
                },
            )
            if formatted_paths:
                lines.append(f"- paths: {formatted_paths}")
        if (
            isinstance(languages, list)
            and all(isinstance(language, str) for language in languages)
            and isinstance(tools, dict)
        ):
            formatted_tools = _format_config_paths(
                languages,
                {
                    key: value
                    for key, value in tools.items()
                    if isinstance(key, str)
                    and isinstance(value, list)
                    and all(isinstance(item, str) for item in value)
                },
            )
            if formatted_tools:
                lines.append(f"- tools: {formatted_tools}")
        if isinstance(discovery, dict):
            exclude_paths = discovery.get("excludePaths")
            if isinstance(exclude_paths, list) and all(
                isinstance(item, str) for item in exclude_paths
            ):
                lines.append(f"- discovery.excludePaths: {','.join(exclude_paths)}")
        if isinstance(task_system, str) and task_system.strip():
            lines.append(f"- taskSystem: {task_system}")
        code_reviewer = config.get("codeReviewer")
        if isinstance(code_reviewer, str) and code_reviewer.strip():
            lines.append(f"- codeReviewer: {code_reviewer}")
        if isinstance(deployment_model, str) and deployment_model.strip():
            lines.append(f"- deploymentModel: {deployment_model}")
        if (
            isinstance(publishing_profiles, list)
            and publishing_profiles
            and all(isinstance(item, str) for item in publishing_profiles)
        ):
            lines.append(f"- publishingProfiles: {', '.join(publishing_profiles)}")

    lines.extend(["", "Recommendations:"])
    if recommendations:
        lines.extend(f"- {item}" for item in recommendations)
    else:
        lines.append("- No action needed.")
    return "\n".join(lines) + "\n"


def _format_config_paths(
    languages: list[str], paths: dict[str, list[str]]
) -> str | None:
    ordered_keys = [
        *[language for language in languages if language in paths],
        *sorted(key for key in paths if key not in languages),
    ]
    entries = [
        f"{key}={','.join(paths[key])}"
        for key in ordered_keys
        if isinstance(paths.get(key), list) and paths[key]
    ]
    return "; ".join(entries) if entries else None


def run_doctor() -> int:
    root = resolve_project_root(Path.cwd())
    config_path = root / rulesrc_filename("python")
    if not config_path.exists():
        config_path = None
    config = load_config(root, "python")
    installed = [
        detect_installed_cli("ballast-typescript"),
        detect_installed_cli("ballast-python"),
        detect_installed_cli("ballast-go"),
    ]
    print(
        build_doctor_report(
            "ballast-python", ballast_version(), config_path, config, installed
        ),
        end="",
    )
    return 0


def parse_agent_tokens(raw: str | None, all_agents: bool, language: str) -> list[str]:
    if all_agents:
        return list(AGENTS_BY_LANGUAGE[language])
    if not raw:
        return []
    values = [item.strip() for item in raw.split(",") if item.strip()]
    if "all" in values:
        return list(AGENTS_BY_LANGUAGE[language])
    return values


def parse_skill_tokens(raw: str | None, all_skills: bool, language: str) -> list[str]:
    if all_skills:
        return list(SKILLS_BY_LANGUAGE[language])
    if not raw:
        return []
    values = [item.strip() for item in raw.split(",") if item.strip()]
    if "all" in values:
        return list(SKILLS_BY_LANGUAGE[language])
    return values


def is_valid_agent(agent: str, language: str) -> bool:
    return agent in AGENTS_BY_LANGUAGE[language]


def is_valid_skill(skill: str, language: str) -> bool:
    return skill in SKILLS_BY_LANGUAGE[language]


OPT_IN_PUBLISHING_PROFILES = ("apt", "brew")

# Publishing variants whose guidance only applies once the repository owns a
# deployment target. With deploymentModel "none" these rules render an
# "inactive" banner over their full body, so they are excluded from the default
# profile set; an explicit publishingProfiles entry opts them back in.
DEPLOYMENT_PUBLISHING_PROFILES = ("web", "api")


def list_rule_suffixes(
    agent: str,
    language: str,
    publishing_profiles: list[str] | None = None,
    deployment_model: str | None = None,
) -> list[str]:
    directory = agent_dir(agent, language)
    suffixes: list[str] = []
    if (directory / "content.md").exists():
        suffixes.append("")
    for entry in sorted(directory.glob("content-*.md")):
        suffix = entry.stem.removeprefix("content-")
        if suffix:
            suffixes.append(suffix)
    if not suffixes:
        raise FileNotFoundError(f"Agent {agent} has no content files")
    if agent == "publishing":
        if publishing_profiles:
            available = set(suffixes)
            # The shared release-pattern rule (empty suffix) is always emitted
            # alongside the selected variants. An explicit profile list always
            # wins, including over the deployment-model default below, so a
            # repository can deliberately keep the deployment reference text.
            selected = [
                profile for profile in publishing_profiles if profile in available
            ]
            return ([""] if "" in available else []) + selected
        # Opt-in variants are reference-only unless explicitly configured; do
        # not emit them into the always-loaded rule set by default.
        excluded = set(OPT_IN_PUBLISHING_PROFILES)
        if (deployment_model or "").strip().lower() == "none":
            excluded.update(DEPLOYMENT_PUBLISHING_PROFILES)
        return [suffix for suffix in suffixes if suffix not in excluded]
    return suffixes


INCLUDE_SEGMENT_RE = re.compile(r"^[A-Za-z0-9._-]+$")


def _is_valid_include_path(include_path: str) -> bool:
    """Includes must be relative, forward-slash-separated .md paths whose
    segments contain only safe characters -- rejecting absolute paths,
    Windows drive or rooted paths, and traversal on every platform."""
    if not include_path.endswith(".md"):
        return False
    segments = include_path.split("/")
    return all(
        INCLUDE_SEGMENT_RE.match(segment) and segment not in (".", "..")
        for segment in segments
    )


CORE_COMMANDS_TOKEN = "{{BALLAST_CORE_COMMANDS}}"


def render_core_commands(languages: list[str]) -> str:
    """Render per-language command summaries for the core rule from
    agents/<language>/fragments/core-commands.md; languages without a
    fragment are skipped."""
    sections: list[str] = []
    root = resolve_agents_root()
    for language in languages:
        # Language values come from .rulesrc.json; only known language ids may
        # be joined into the agents path (never user-controlled segments).
        if language not in LANGUAGES:
            continue
        fragment = root / language / "fragments" / "core-commands.md"
        if not fragment.exists():
            continue
        title = language[:1].upper() + language[1:]
        sections.append(
            f"## Commands — {title}\n\n" + fragment.read_text(encoding="utf-8").rstrip()
        )
    return "\n\n".join(sections)


def apply_core_commands_guidance(
    content: str, agent: str, language: str, languages: list[str] | None
) -> str:
    if agent != "core" or CORE_COMMANDS_TOKEN not in content:
        return content
    effective = languages if languages else [language]
    return content.replace(CORE_COMMANDS_TOKEN, render_core_commands(effective))


INCLUDE_TOKEN_RE = re.compile(r"\{\{include:([^}]+)\}\}")
MAX_INCLUDE_DEPTH = 10


def resolve_content_includes(
    content: str,
    agents_root: Path | None = None,
    stack: tuple[str, ...] = (),
) -> str:
    """Resolve ``{{include:<path>.md}}`` tokens against the agents content
    root. The fragment body is inserted with trailing whitespace trimmed so
    tokens can sit inline in a content file. Fragments may include other
    fragments; recursion and missing files fail the build with a clear
    error."""
    if "{{include:" not in content:
        return content

    root = agents_root if agents_root is not None else resolve_agents_root()

    def replace(match: re.Match[str]) -> str:
        include_path = match.group(1).strip()
        if not _is_valid_include_path(include_path):
            raise ValueError(
                f"Invalid include path {include_path!r}: "
                "must be a relative, forward-slash .md path under agents/"
            )
        chain = " -> ".join([*stack, include_path])
        if include_path in stack:
            raise ValueError(
                f"Recursive include detected for {include_path!r} (chain: {chain})"
            )
        if len(stack) >= MAX_INCLUDE_DEPTH:
            raise ValueError(
                f"Include depth exceeded (max {MAX_INCLUDE_DEPTH}) "
                f"at {include_path!r} (chain: {chain})"
            )
        file = root / include_path
        if not file.exists():
            raise FileNotFoundError(
                f"Missing include fragment: {include_path} ({file})"
            )
        fragment = file.read_text(encoding="utf-8")
        return resolve_content_includes(fragment, root, (*stack, include_path)).rstrip()

    return INCLUDE_TOKEN_RE.sub(replace, content)


def read_content(agent: str, language: str, suffix: str = "") -> str:
    filename = "content.md" if suffix == "" else f"content-{suffix}.md"
    return resolve_content_includes(
        (agent_dir(agent, language) / filename).read_text(encoding="utf-8")
    )


# Hook runner vocabulary. prek reads the same .pre-commit-config.yaml as
# pre-commit, so the hook policy is identical and only the commands differ; a
# repository already standardized on prek should not be told it is
# noncompliant. The pre-commit entries reproduce the previously hard-coded
# lines exactly, so that path emits no new bytes.
HOOK_RUNNERS = ("pre-commit", "prek")
DEFAULT_HOOK_RUNNER = "pre-commit"


@dataclass(frozen=True)
class HookRunnerVocabulary:
    name: str
    install: list[str]
    config_line: Callable[[str, str], str]
    gitleaks: str
    update: str
    verify: str
    verify_after_changes: str
    extra: list[str]
    nested_configs: str
    nested_config_line: str


_HOOK_RUNNER_VOCABULARY: dict[str, HookRunnerVocabulary] = {
    "pre-commit": HookRunnerVocabulary(
        name="`pre-commit`",
        install=[
            "- Install hooks with `pre-commit install`.",
            "- Install the pre-push hook with `pre-commit install --hook-type pre-push`.",
        ],
        config_line=lambda verb, location: (
            f"- {verb} `.pre-commit-config.yaml` at {location}."
        ),
        gitleaks=(
            "- Add the official `gitleaks` pre-commit hook in "
            "`.pre-commit-config.yaml` for secret detection; do not generate or "
            "call a repo-local no-secrets shell script."
        ),
        update="- Keep the configuration current with `pre-commit autoupdate`.",
        verify="- Verify the hook configuration with `pre-commit run --all-files`.",
        verify_after_changes="- Re-run `pre-commit run --all-files` after hook changes.",
        extra=[],
        nested_configs="with `sub-pre-commit`",
        nested_config_line=(
            "- Use `sub-pre-commit` hooks to invoke nested `.pre-commit-config.yaml` "
            "files in Go subprojects."
        ),
    ),
    "prek": HookRunnerVocabulary(
        name="`prek`",
        # prek installs only the pre-commit shim by default:
        # default_install_hook_types defaults to [pre-commit], and a hook's own
        # `stages: [pre-push]` does not install that shim.
        install=[
            "- Install hooks with `prek install`.",
            "- Install the pre-push hook with `prek install --hook-type pre-push`, "
            "or set `default_install_hook_types: [pre-commit, pre-push]` in the "
            "config so `prek install` covers both.",
        ],
        # prek reads prek.toml in preference to .pre-commit-config.yaml when both
        # exist, so adding YAML beside an existing TOML config produces a file
        # whose hooks never run.
        config_line=lambda verb, location: (
            f"- {verb} the project config at {location}: edit the existing "
            "`prek.toml` or `.pre-commit-config.yaml`, and create "
            "`.pre-commit-config.yaml` only when neither exists. prek uses "
            "`prek.toml` when both are present, so do not add YAML beside it."
        ),
        gitleaks=(
            "- Add the official `gitleaks` hook to that config for secret "
            "detection; do not generate or call a repo-local no-secrets shell "
            "script."
        ),
        update="- Keep pinned hook versions current with `prek update`.",
        verify="- Verify the hook configuration with `prek run --all-files`.",
        verify_after_changes="- Re-run `prek run --all-files` after hook changes.",
        extra=[
            "- prek discovers nested workspace configs, but the root config is "
            "what installs the Git hooks.",
            "- Check the configuration itself with `prek validate-config`.",
        ],
        nested_configs="through its own workspace discovery",
        nested_config_line=(
            "- Let prek discover nested `.pre-commit-config.yaml` files in Go "
            "subprojects; no fan-out helper hook is required."
        ),
    ),
}


def normalize_hook_runner(value: object) -> str | None:
    """Read a saved hook runner, ignoring an unusable value."""
    if not isinstance(value, str):
        return None
    runner = value.strip().lower()
    return runner if runner in HOOK_RUNNERS else None


def hook_runner_vocabulary(runner: str | None) -> HookRunnerVocabulary:
    return _HOOK_RUNNER_VOCABULARY[runner or DEFAULT_HOOK_RUNNER]


def render_git_hooks_guidance(
    language: str, hook_mode: str, hook_runner: str | None = None
) -> str:
    runner = hook_runner_vocabulary(hook_runner)
    gitleaks_hook_guidance = runner.gitleaks
    if language == "typescript":
        if hook_mode == "husky":
            return "\n".join(
                [
                    "- Use Husky for TypeScript-only repositories.",
                    "- Install and initialize Husky.",
                    "- Create `.husky/pre-commit` with the repo's fast lint command, such as `npx lint-staged`.",
                    "- Create `.husky/pre-push` with the repo's unit test command, and for TypeScript repositories run the build before the tests when the test command depends on generated output.",
                    "- Keep the hook file executable with `chmod +x .husky/pre-commit`.",
                    "- Keep `.husky/pre-push` executable with `chmod +x .husky/pre-push`.",
                    "- Keep the hook in sync with the repo's linting workflow whenever the command changes.",
                ]
            )
        return "\n".join(
            [
                f"- Use {runner.name} for this repository layout.",
                runner.config_line("Create", "the repo root"),
                *runner.install,
                "- Configure `.pre-commit-config.yaml` so fast lint and format checks run on `pre-commit` and unit tests run on `pre-push`.",
                gitleaks_hook_guidance,
                *runner.extra,
                runner.update,
                runner.verify,
            ]
        )
    if language == "python":
        return "\n".join(
            [
                f"- Use {runner.name} for Python projects.",
                runner.config_line("Create", "the repo root"),
                *runner.install,
                "- Configure `.pre-commit-config.yaml` so unit tests run on `pre-push`.",
                gitleaks_hook_guidance,
                "- Keep Bandit and `pip-audit` in CI or explicit security-review workflows unless this repository opts into running them from hooks.",
                *runner.extra,
                runner.update,
                runner.verify_after_changes,
            ]
        )
    if language == "go":
        return "\n".join(
            [
                f"- Use {runner.name} for Go projects, and fan out to language-local configs {runner.nested_configs} when needed.",
                runner.config_line("Create or update", "the repo root"),
                runner.nested_config_line,
                *runner.install,
                "- Configure the pre-push stage to run Go unit tests for each module.",
                gitleaks_hook_guidance,
                "- Keep `govulncheck`, fuzzing, and `go test -race` in CI, pre-push, or explicit security-review workflows unless this repository opts into running them at commit time.",
                *runner.extra,
                runner.update,
                runner.verify,
            ]
        )
    if language == "ansible":
        return "\n".join(
            [
                f"- Use {runner.name} for Ansible repositories.",
                runner.config_line("Create or update", "the repo root"),
                *runner.install,
                "- Run `ansible-lint` and `yamllint` from the pre-commit stage.",
                "- Run `ansible-playbook --syntax-check` for representative top-level playbooks from the pre-push stage.",
                gitleaks_hook_guidance,
                "- Prefer `ansible-lint --profile=safety` in CI or explicit security-review workflows when the repository is ready for safety-oriented rules.",
                "- Keep secrets out of logs and commits; prefer Ansible Vault or external secret stores.",
                *runner.extra,
                runner.update,
                runner.verify_after_changes,
            ]
        )
    if language == "terraform":
        return "\n".join(
            [
                f"- Use {runner.name} for Terraform repositories.",
                runner.config_line("Create or update", "the repo root"),
                "- Commit `.terraform-version` and use `tfenv install` plus `tfenv use` before running Terraform commands.",
                *runner.install,
                "- Run `terraform fmt -check -recursive`, `terraform init -backend=false`, `terraform validate`, `tflint --init`, `tflint --recursive`, and `trivy config .` from the hook configuration; keep `tfsec` only for legacy-compatible pipelines.",
                "- Keep `.terraform/`, state files, and plan files out of Git.",
                gitleaks_hook_guidance,
                "- Keep deeper IaC static analysis, policy checks, and cloud/runtime posture scanning in CI or operational review workflows.",
                *runner.extra,
                runner.update,
                runner.verify,
            ]
        )
    if language == "dart":
        return "\n".join(
            [
                f"- Use {runner.name} for Dart and Flutter repositories.",
                runner.config_line(
                    "Create or update", "the Flutter app root or monorepo root"
                ),
                *runner.install,
                "- Run `dart format --set-exit-if-changed .` and `flutter analyze` on `pre-commit`.",
                "- Run `flutter test` on `pre-push`; keep `flutter test integration_test` in CI or device-backed jobs when emulators are required.",
                "- Keep `.dart_tool/`, `build/`, and platform build output out of Git.",
                gitleaks_hook_guidance,
                *runner.extra,
                runner.update,
                runner.verify,
            ]
        )
    if language == "docker":
        return "\n".join(
            [
                f"- Use {runner.name} for Dockerfile and container configuration repositories.",
                runner.config_line("Create or update", "the repo root"),
                *runner.install,
                "- Run `hadolint` for Dockerfiles and `docker compose config` for Compose files from the pre-commit stage.",
                "- Run image build and smoke checks from the pre-push stage only when they are deterministic and do not require registry credentials.",
                gitleaks_hook_guidance,
                "- Keep image vulnerability scans in CI or pre-push when local Docker availability is reliable.",
                *runner.extra,
                runner.update,
                runner.verify,
            ]
        )
    return ""


def resolve_hook_runner(root: Path | None, language: str) -> str:
    """Pick the hook runner.

    An explicit saved choice wins; otherwise a repository already standardized
    on prek is detected from prek.toml, so Ballast does not tell it to migrate
    to pre-commit.
    """
    if root is None:
        return DEFAULT_HOOK_RUNNER
    config = load_config(root, language)
    if config is not None:
        saved = normalize_hook_runner(config.get("hookRunner"))
        if saved:
            return saved
    if (root / "prek.toml").exists():
        return "prek"
    return DEFAULT_HOOK_RUNNER


def resolve_ts_hook_mode(root: Path, language: str) -> str:
    if language != "typescript":
        return "pre-commit"

    config_path = root / ".rulesrc.json"
    if config_path.exists():
        try:
            raw = json.loads(config_path.read_text(encoding="utf-8"))
            languages = raw.get("languages") or []
            if (
                isinstance(languages, list)
                and len({item for item in languages if isinstance(item, str)}) > 1
            ):
                return "pre-commit"
            paths = raw.get("paths") or {}
            if isinstance(paths, dict) and len(paths.keys()) > 1:
                return "pre-commit"
        except Exception:
            pass

    return "husky"


def apply_hook_guidance(
    content: str, agent: str, language: str, root: Path | None
) -> str:
    if agent != "git-hooks" or GIT_HOOKS_GUIDANCE_TOKEN not in content:
        return content
    hook_mode = (
        resolve_ts_hook_mode(root, language) if root is not None else "pre-commit"
    )
    hook_runner = resolve_hook_runner(root, language)
    return content.replace(
        GIT_HOOKS_GUIDANCE_TOKEN,
        render_git_hooks_guidance(language, hook_mode, hook_runner),
    )


def render_git_hooks_pre_commit_glob(
    agent: str, language: str, root: Path | None
) -> str:
    if agent != "git-hooks":
        return ""
    hook_mode = (
        resolve_ts_hook_mode(root, language) if root is not None else "pre-commit"
    )
    if language == "typescript" and hook_mode == "husky":
        return ""
    return "  - '.pre-commit-config.yaml'"


def apply_hook_template_variables(
    content: str, agent: str, language: str, root: Path | None
) -> str:
    if GIT_HOOKS_PRE_COMMIT_GLOB_TOKEN not in content:
        return content
    return content.replace(
        GIT_HOOKS_PRE_COMMIT_GLOB_TOKEN,
        render_git_hooks_pre_commit_glob(agent, language, root),
    )


def normalize_deployment_model(value: object) -> str:
    return str(value or "").strip().lower()


def render_deployment_model_guidance(deployment_model: str | None) -> str:
    match normalize_deployment_model(deployment_model):
        case "kubernetes":
            lines = [
                "Deployment guidance is active (`deploymentModel: kubernetes`). Apply web/API deployment workflow guidance for repositories that own this deployment model.",
                "",
                "Kubernetes deployment model:",
                "- Treat app deployment ownership as Kubernetes-native unless repo docs say otherwise.",
                "- Keep application Helm charts in the app repository under `charts/<app>/` with chart tests and schema validation.",
                "- Keep ArgoCD `Application` or `ApplicationSet` resources, environment values, and promotion state in the configured GitOps repository.",
                "- CI should publish immutable images and charts; GitOps changes should promote those versions by environment.",
            ]
        case "serverless":
            lines = [
                "Deployment guidance is active (`deploymentModel: serverless`). Apply web/API deployment workflow guidance for repositories that own this deployment model.",
                "",
                "Serverless deployment model:",
                "- Treat deployable apps as functions, jobs, queues, event rules, and managed cloud resources.",
                "- Keep infrastructure definitions close to the owning service unless the repo documents a shared infrastructure boundary.",
                "- CI should package immutable artifacts, run provider validation, and promote environment-specific configuration explicitly.",
            ]
        case "server":
            lines = [
                "Deployment guidance is active (`deploymentModel: server`). Apply web/API deployment workflow guidance for repositories that own this deployment model.",
                "",
                "Self-managed server deployment model:",
                "- Treat deployable apps as services on provisioned hosts, VMs, or bare-metal servers.",
                "- Keep systemd, process manager, reverse proxy, secrets, and rollback instructions aligned with the runtime environment.",
                "- CI should build immutable artifacts and deployment automation should perform health checks before traffic cutover.",
            ]
        case "docker":
            lines = [
                "Deployment guidance is active (`deploymentModel: docker`). Apply container image publishing and runtime handoff guidance for repositories that own Docker images.",
                "",
                "Docker deployment model:",
                "- Treat the Docker or OCI image as the primary deployable artifact.",
                "- Build images in CI from release tags or protected branches, publish immutable tags, and capture the digest for deployment handoff.",
                "- Support GHCR and Docker Hub explicitly; choose public or private visibility from repo policy and the image audience.",
                "- Run Dockerfile linting, image build smoke tests, and image vulnerability scans before publishing.",
                "- Do not assume systemd, SSH, Kubernetes, hosted-platform, or serverless rollout ownership unless repo docs explicitly add that layer.",
            ]
        case "hosted":
            lines = [
                "Deployment guidance is active (`deploymentModel: hosted`). Apply web/API deployment workflow guidance for repositories that own this deployment model.",
                "",
                "Hosted platform deployment model:",
                "- Treat deployable apps as hosted-platform workloads such as Vercel, Netlify, Railway, Render, Fly.io, or similar services.",
                "- Keep provider configuration, environment variables, preview environments, and production promotion rules documented with the app.",
                "- CI should validate builds and let the hosted platform own rollout mechanics unless the repo defines a separate release gate.",
            ]
        case _:
            lines = [
                "No app deployment model is configured (`deploymentModel: none`). Deployment guidance is reference-only. Deployment is inactive: keep library, SDK, CLI, and optional container publishing guidance active, but do not create deploy-on-main workflows, deployment-state updates, Kubernetes, serverless, hosted-platform, Docker registry, or self-managed server deployment ownership until the repository sets an active `deploymentModel`.",
            ]
    return "\n".join(lines)


CONDITIONAL_TOKEN_RES = {
    "TASK_SYSTEM": re.compile(
        r"\{\{BALLAST_IF_TASK_SYSTEM:([a-z, -]+)\}\}\r?\n?"
        r"([\s\S]*?)\{\{BALLAST_END_IF_TASK_SYSTEM\}\}\r?\n?"
    ),
    "TARGET": re.compile(
        r"\{\{BALLAST_IF_TARGET:([a-z, -]+)\}\}\r?\n?"
        r"([\s\S]*?)\{\{BALLAST_END_IF_TARGET\}\}\r?\n?"
    ),
}


def apply_conditional_token_blocks(content, kind, matches):
    """Strip {{BALLAST_IF_<kind>:<names>}} blocks whose comma-separated name
    list does not satisfy the matcher."""
    if "{{BALLAST_IF_" + kind + ":" not in content:
        return content

    def replace(match):
        names = [name.strip() for name in match.group(1).split(",") if name.strip()]
        return match.group(2) if any(matches(name) for name in names) else ""

    return CONDITIONAL_TOKEN_RES[kind].sub(replace, content)


DEPLOYMENT_CONDITIONAL_RE = re.compile(
    r"\{\{BALLAST_IF_DEPLOYMENT:([a-z, -]+)\}\}\r?\n?"
    r"([\s\S]*?)\{\{BALLAST_END_IF_DEPLOYMENT\}\}\r?\n?"
)


def apply_deployment_conditional_blocks(
    content: str, deployment_model: str | None
) -> str:
    """Strip {{BALLAST_IF_DEPLOYMENT:<models>}} blocks whose model list does
    not match the configured deployment model. The special name ``active``
    matches any model except ``none``."""
    if "{{BALLAST_IF_DEPLOYMENT:" not in content:
        return content
    model = (deployment_model or "none").strip().lower() or "none"

    def replace(match: re.Match[str]) -> str:
        names = [name.strip() for name in match.group(1).split(",") if name.strip()]
        keep = any(
            name == model or (name == "active" and model != "none") for name in names
        )
        return match.group(2) if keep else ""

    return DEPLOYMENT_CONDITIONAL_RE.sub(replace, content)


def apply_deployment_model_guidance(
    content: str, agent: str, deployment_model: str | None
) -> str:
    content = apply_deployment_conditional_blocks(content, deployment_model)
    if agent != "publishing" or DEPLOYMENT_MODEL_GUIDANCE_TOKEN not in content:
        return content
    return content.replace(
        DEPLOYMENT_MODEL_GUIDANCE_TOKEN,
        render_deployment_model_guidance(deployment_model),
    )


def normalize_task_system(value: object) -> str:
    return str(value or "").strip().lower()


def render_task_system_guidance(task_system: str | None) -> str:
    normalized = normalize_task_system(task_system) or DEFAULT_TASK_SYSTEM
    display_name = task_system_display_name(normalized)
    if normalized == "none":
        return "\n".join(
            [
                "## Activation",
                "",
                "External issue tracking is disabled (`taskSystem: none`). This repository has no external task system configured. Do not require GitHub Issues, Jira, Linear, or MCP-backed ticket creation for routine branch work.",
                "",
                "Use `tasks/todo.md` as the structured branch-local task artifact. If work must survive beyond the current branch, ask the user where they want durable follow-up tracked before creating external issues or tickets.",
                "",
                "## MCP Server Setup",
                "",
                "No task-system MCP server is required while `taskSystem` is `none`. Configure GitHub Issues, Jira, or Linear MCP only after the repository changes its saved `taskSystem` value or the user explicitly asks for that integration.",
                "",
                "## Using Work Items",
                "",
                "- Do not create external issues or tickets by default.",
                "- When preparing a PR, triage `tasks/todo.md` and either resolve items, keep them as branch-local evidence, or ask the user where durable follow-up belongs.",
                "- Keep credentials out of committed files; use environment variables or platform secret stores if a task-system integration is added later.",
            ]
        )
    return "\n".join(
        [
            "## Activation",
            "",
            f"External issue tracking is active (`taskSystem: {normalized}`). This repository uses **{display_name}** as the system of record for all planned work, follow-up tasks, bugs, and feature requests. All durable work items must be created there, not left only in local notes or branch files.",
        ]
    )


def task_system_display_name(task_system: str) -> str:
    return {
        "github": "GitHub",
        "jira": "Jira",
        "linear": "Linear",
    }.get(task_system, task_system)


def apply_task_system_guidance(
    content: str, agent: str, task_system: str | None
) -> str:
    if agent != "tasks":
        return content
    normalized = normalize_task_system(task_system) or DEFAULT_TASK_SYSTEM
    if TASK_SYSTEM_GUIDANCE_TOKEN in content:
        if normalized == "none":
            return content[
                : content.index(TASK_SYSTEM_GUIDANCE_TOKEN)
            ] + render_task_system_guidance(task_system)
        content = content.replace(
            TASK_SYSTEM_GUIDANCE_TOKEN,
            render_task_system_guidance(task_system),
        )
    if TASK_SYSTEM_TOKEN in content:
        content = content.replace(
            TASK_SYSTEM_TOKEN,
            task_system_display_name(normalized),
        )
    return content


def read_template(agent: str, language: str, filename: str, suffix: str = "") -> str:
    base, ext = filename.rsplit(".", 1)
    if suffix:
        candidate = agent_dir(agent, language) / "templates" / f"{base}-{suffix}.{ext}"
        if candidate.exists():
            return candidate.read_text(encoding="utf-8")
    return (agent_dir(agent, language) / "templates" / filename).read_text(
        encoding="utf-8"
    )


def render_gemini_mandates() -> str:
    return "\n".join(
        [
            "## Gemini Mandates",
            "",
            "### Narrative Flow",
            r"Always use the `update_topic` tool at the beginning of a task and when transitioning between major strategic phases. Provide a concise `title` and a detailed `summary` (5-10 sentences) that recaps completed work and outlines the immediate strategic intent.",
            "",
            "### Context Efficiency",
            r"- **Surgical Reads:** Use `start_line` and `end_line` in `read_file` to minimize context usage.",
            "- **Parallelism:** Execute independent searches and reads in parallel whenever possible.",
            r"- **Topic Search:** Use `grep_search` to identify points of interest before reading entire files.",
            "",
            "### Strategic Orchestration",
            r"Delegate complex, repetitive, or high-volume tasks to specialized sub-agents (`codebase_investigator`, `generalist`) to keep the main session history lean and efficient.",
            "",
            "",
        ]
    )


def build_content(
    agent: str,
    target: str,
    language: str,
    suffix: str = "",
    root: Path | None = None,
    deployment_model: str | None = None,
    task_system: str | None = None,
    tools: dict[str, list[str]] | None = None,
    languages: list[str] | None = None,
) -> str:
    body = apply_task_system_guidance(
        apply_deployment_model_guidance(
            apply_hook_guidance(
                read_content(agent, language, suffix), agent, language, root
            ),
            agent,
            deployment_model,
        ),
        agent,
        task_system,
    )
    body = apply_core_commands_guidance(body, agent, language, languages)
    configured_task_system = normalize_task_system(task_system) or DEFAULT_TASK_SYSTEM
    body = apply_conditional_token_blocks(
        body, "TASK_SYSTEM", lambda name: name == configured_task_system
    )
    body = apply_conditional_token_blocks(body, "TARGET", lambda name: name == target)
    if target == "cursor":
        rendered = (
            apply_hook_template_variables(
                read_template(agent, language, "cursor-frontmatter.yaml", suffix),
                agent,
                language,
                root,
            )
            + "\n"
            + body
        )
        return add_rule_marker(
            insert_repository_tool_policy(rendered, tools),
            rule_marker_id(agent, language, suffix),
        )
    if target == "claude":
        rendered = read_template(agent, language, "claude-header.md", suffix) + body
        return add_rule_marker(rendered, rule_marker_id(agent, language, suffix))
    if target == "gemini":
        try:
            header = read_template(agent, language, "gemini-header.md", suffix)
        except FileNotFoundError:
            try:
                header = read_template(agent, language, "claude-header.md", suffix)
            except FileNotFoundError:
                header = read_template(agent, language, "codex-header.md", suffix)
        rendered = header + "\n---\n\n" + render_gemini_mandates() + body
        return add_rule_marker(rendered, rule_marker_id(agent, language, suffix))
    if target == "opencode":
        rendered = (
            read_template(agent, language, "opencode-frontmatter.yaml", suffix)
            + "\n"
            + body
        )
        return add_rule_marker(
            insert_repository_tool_policy(rendered, tools),
            rule_marker_id(agent, language, suffix),
        )
    # Manifest-bearing targets (claude, codex, gemini) get the tool policy once
    # in their manifest's "Installed agent rules" section instead of per rule.
    try:
        header = read_template(agent, language, "codex-header.md", suffix)
    except FileNotFoundError:
        header = read_template(agent, language, "claude-header.md", suffix)
    rendered = header + body
    return add_rule_marker(rendered, rule_marker_id(agent, language, suffix))


def render_repository_tool_policy(tools: dict[str, list[str]] | None) -> str:
    normalized = normalize_tools(tools)
    if not normalized:
        return ""
    entries = sorted(normalized.items())
    formatted = "; ".join(
        f"{language}={','.join(values)}" for language, values in entries
    )
    lines = [
        "## Repository Tool Policy",
        "",
        "- Check `.rulesrc.json` `tools` before adding, installing, or running language tooling.",
        f"- Configured tools: {formatted}.",
    ]
    if "uv" in normalized.get("python", []):
        lines.append(
            " ".join(
                [
                    "- For Python commands, prefer `uv run <command>` and `uv add ...` over bare",
                    "`python`, `pip`, `pytest`, `ruff`, or `mypy` when the command is project-scoped.",
                ]
            )
        )
    if "pnpm" in normalized.get("typescript", []):
        lines.append(
            " ".join(
                [
                    "- For TypeScript commands, prefer `pnpm`/`pnpm exec` over `npm`/`npx`",
                    "when the command is project-scoped.",
                ]
            )
        )
    lines.append("")
    return "\n".join(lines) + "\n"


def insert_repository_tool_policy(
    content: str, tools: dict[str, list[str]] | None
) -> str:
    policy = render_repository_tool_policy(tools)
    if not policy or "## Repository Tool Policy" in content:
        return content

    frontmatter = re.match(r"^---\r?\n[\s\S]*?\r?\n---\r?\n?", content)
    prefix = content[: frontmatter.end()] if frontmatter else ""
    body = content[frontmatter.end() :] if frontmatter else content
    insert_at = body.find("\n## ")
    if insert_at == -1:
        return f"{prefix}{policy}{body}"
    return f"{prefix}{body[:insert_at]}\n\n{policy}{body[insert_at + 1 :]}"


def render_repository_tool_policy_manifest_lines(
    tools: dict[str, list[str]] | None,
) -> list[str]:
    """Render the tool policy as manifest lines nested under the managed
    "Installed agent rules" section (### heading so section patching keeps
    treating it as part of that section)."""
    policy = render_repository_tool_policy(tools)
    if not policy:
        return []
    lines = policy.rstrip("\n").split("\n")
    lines[0] = "### Repository Tool Policy"
    return [*lines, ""]


def rule_marker_id(agent: str, language: str, suffix: str = "") -> str:
    return "/".join(part for part in [language, agent, suffix] if part)


def parse_rule_marker(content: str) -> dict[str, str] | None:
    match = RULE_MARKER_RE.match(content, rule_marker_header_start(content))
    if not match:
        return None
    return {
        "ruleId": match.group(1),
        "version": match.group(2),
        "checksum": match.group(3).lower(),
    }


def strip_rule_marker(content: str) -> str:
    match = RULE_MARKER_RE.match(content, rule_marker_header_start(content))
    if not match:
        return content
    return content[: match.start()] + content[match.end() :]


def rule_marker_header_start(content: str) -> int:
    frontmatter = re.match(r"^---\r?\n[\s\S]*?\r?\n---\r?\n?", content)
    return frontmatter.end() if frontmatter else 0


def calculate_rule_checksum(content: str) -> str:
    return hashlib.sha256(strip_rule_marker(content).encode("utf-8")).hexdigest()


def verify_rule_checksum(content: str) -> bool:
    marker = parse_rule_marker(content)
    return bool(marker and calculate_rule_checksum(content) == marker["checksum"])


def add_rule_marker(content: str, rule_id: str) -> str:
    body = strip_rule_marker(content)
    checksum = calculate_rule_checksum(body)
    marker = (
        f'<!-- ballast:rule id="{rule_id}" version="{ballast_version()}" '
        f'checksum="{checksum}" -->'
    )
    frontmatter = re.match(r"^---\r?\n[\s\S]*?\r?\n---\r?\n?", body)
    if frontmatter:
        return body[: frontmatter.end()] + marker + "\n" + body[frontmatter.end() :]
    return marker + "\n" + body


def read_skill(skill: str, language: str) -> str:
    return (skill_dir(skill, language) / "SKILL.md").read_text(encoding="utf-8")


def split_skill_document(content: str) -> tuple[str | None, str]:
    normalized = normalize_line_endings(content)
    match = re.match(r"^---\n([\s\S]*?)\n---\n?", normalized)
    if not match:
        return None, normalized.lstrip()
    return match.group(0).rstrip(), normalized[match.end() :].lstrip()


def skill_description(skill: str, language: str) -> str:
    frontmatter, _ = split_skill_document(read_skill(skill, language))
    if not frontmatter:
        return f"Skill {skill}"
    description = extract_description_from_frontmatter(frontmatter)
    return description or f"Skill {skill}"


def build_cursor_skill_format(skill: str, language: str) -> str:
    _, body = split_skill_document(read_skill(skill, language))
    description = skill_description(skill, language).replace('"', '\\"')
    return (
        f'---\ndescription: "{description}"\nalwaysApply: false\n---\n\n'
        + f"<!-- {ballast_notice()} -->\n\n"
        + body.rstrip()
        + "\n"
    )


def build_skill_markdown(skill: str, language: str) -> str:
    _, body = split_skill_document(read_skill(skill, language))
    return f"<!-- {ballast_notice()} -->\n\n" + body.rstrip() + "\n"


def build_skill_directory_markdown(skill: str, language: str) -> str:
    frontmatter, body = split_skill_document(read_skill(skill, language))
    if not frontmatter:
        return f"<!-- {ballast_notice()} -->\n\n" + body.rstrip() + "\n"
    return (
        frontmatter + "\n\n" + f"<!-- {ballast_notice()} -->\n\n" + body.rstrip() + "\n"
    )


def copy_skill_resources(skill: str, language: str, destination_dir: Path) -> None:
    source_dir = skill_dir(skill, language)
    managed: set[str] = set()
    for child in source_dir.iterdir():
        if child.name in {"SKILL.md", "claude-settings.json"}:
            continue
        managed.add(child.name)
        destination = destination_dir / child.name
        # Replace rather than merge. Copying into an existing directory leaves
        # files deleted upstream sitting inside it, which a top-level sweep
        # cannot see.
        if destination.is_dir():
            shutil.rmtree(destination)
        elif destination.exists():
            destination.unlink()
        if child.is_dir():
            shutil.copytree(child, destination)
        elif child.is_file():
            shutil.copy2(child, destination)
    # Reconcile, do not just overlay. A skill directory is Ballast-managed
    # output, so a resource deleted upstream must disappear here too; copying
    # alone would leave it behind on every future refresh.
    if not destination_dir.is_dir():
        return
    for child in destination_dir.iterdir():
        if child.name == "SKILL.md" or child.name in managed:
            continue
        if child.is_dir():
            shutil.rmtree(child)
        else:
            child.unlink()


def build_claude_skill(
    skill: str, language: str, skill_content: str | None = None
) -> bytes:
    """Package a skill as a claude.ai Agent Skills zip bundle.

    This is not what Claude Code installs -- it discovers directories, see
    ``skill_destination`` -- and is kept for publishing bundles to claude.ai.
    """
    output = io.BytesIO()
    with zipfile.ZipFile(output, "w", compression=zipfile.ZIP_STORED) as archive:
        archive.writestr("SKILL.md", skill_content or read_skill(skill, language))
        references = skill_dir(skill, language) / "references"
        if references.exists():
            for ref in sorted(references.rglob("*")):
                if ref.is_file():
                    archive.write(
                        ref, f"references/{ref.relative_to(references).as_posix()}"
                    )
    return output.getvalue()


def destination(root: Path, target: str, basename: str) -> Path:
    rule_subdir = os.environ.get("BALLAST_RULE_SUBDIR", "").strip()
    if rule_subdir and not re.fullmatch(r"[A-Za-z0-9_-]+", rule_subdir):
        raise ValueError(
            f"Invalid BALLAST_RULE_SUBDIR value {rule_subdir!r}. Only letters, digits, '-' and '_' are allowed."
        )
    scoped_basename = (
        basename
        if not rule_subdir
        or rule_subdir == "common"
        or basename.startswith(f"{rule_subdir}-")
        else f"{rule_subdir}-{basename}"
    )
    if target == "cursor":
        base = root / ".cursor" / "rules"
        return (
            (base / rule_subdir / f"{scoped_basename}.mdc")
            if rule_subdir
            else (base / f"{scoped_basename}.mdc")
        )
    if target == "claude":
        base = root / ".claude" / "rules"
        return (
            (base / rule_subdir / f"{scoped_basename}.md")
            if rule_subdir
            else (base / f"{scoped_basename}.md")
        )
    if target == "gemini":
        base = root / ".gemini" / "rules"
        return (
            (base / rule_subdir / f"{scoped_basename}.md")
            if rule_subdir
            else (base / f"{scoped_basename}.md")
        )
    if target == "opencode":
        base = root / ".opencode"
        return (
            (base / rule_subdir / f"{scoped_basename}.md")
            if rule_subdir
            else (base / f"{scoped_basename}.md")
        )
    base = root / ".codex" / "rules"
    return (
        (base / rule_subdir / f"{scoped_basename}.md")
        if rule_subdir
        else (base / f"{scoped_basename}.md")
    )


def ensure_gitignore_entry(root: Path, entry: str) -> None:
    normalized = entry.strip()
    if not normalized:
        return
    gitignore = root / ".gitignore"
    if gitignore.is_symlink() or (gitignore.exists() and not gitignore.is_file()):
        raise ValueError(f".gitignore is not a regular file: {gitignore}")
    if not gitignore.exists():
        gitignore.write_text(f"{normalized}\n", encoding="utf-8")
        return
    content = gitignore.read_text(encoding="utf-8")
    if any(line.strip() == normalized for line in content.splitlines()):
        return
    separator = "" if not content or content.endswith("\n") else "\n"
    gitignore.write_text(f"{content}{separator}{normalized}\n", encoding="utf-8")


def skill_destination(root: Path, target: str, skill: str) -> Path:
    if target == "cursor":
        return root / ".cursor" / "rules" / f"{skill}.mdc"
    if target == "claude":
        # Claude Code discovers project skills at .claude/skills/<name>/SKILL.md
        # and exposes each as /<name>; the old <name>.skill zip was never read.
        return root / ".claude" / "skills" / skill / "SKILL.md"
    if target == "gemini":
        return root / ".gemini" / "rules" / f"{skill}.md"
    if target == "opencode":
        return root / ".opencode" / "skills" / f"{skill}.md"
    if target == "codex":
        return root / ".codex" / "skills" / skill / "SKILL.md"
    raise ValueError(f"Unknown target: {target}")


def legacy_codex_skill_destination(root: Path, skill: str) -> Path:
    return root / ".codex" / "rules" / f"{skill}.md"


def legacy_claude_skill_destination(root: Path, skill: str) -> Path:
    """Pre-directory ``.claude/skills/<name>.skill`` zip bundle.

    Claude Code never scanned it. It is removed on install so a skill does not
    appear twice in the directory and is not left behind unprunable.
    """
    return root / ".claude" / "skills" / f"{skill}.skill"


def extract_description_from_frontmatter(frontmatter: str) -> str | None:
    lines = frontmatter.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    for index, line in enumerate(lines):
        stripped = line.strip()
        if not stripped.startswith("description:"):
            continue
        value = stripped.removeprefix("description:").strip()
        if value in {">", "|", ">-", "|-", ">+", "|+"}:
            values: list[str] = []
            for candidate in lines[index + 1 :]:
                if candidate.strip() == "":
                    if values:
                        values.append("")
                    continue
                if len(candidate) - len(candidate.lstrip(" ")) < 2:
                    break
                values.append(candidate.strip())
            if not values:
                return None
            if value.startswith(">"):
                folded = " ".join(item for item in values if item)
                return folded or None
            literal = "\n".join(values).strip()
            return literal or None
        value = value.strip("'\"")
        return value or None
    match = re.search(r"(?m)^description:\s*['\"]?(.+?)['\"]?\s*$", frontmatter)
    if match:
        value = match.group(1).strip().strip("'\"")
        return value or None
    return None


def get_codex_rule_description(
    agent: str, language: str, suffix: str = ""
) -> str | None:
    try:
        frontmatter = read_template(agent, language, "cursor-frontmatter.yaml", suffix)
        return extract_description_from_frontmatter(frontmatter)
    except FileNotFoundError:
        return None


def rule_basename(agent: str, language: str, suffix: str = "") -> str:
    basename = agent if suffix == "" else f"{agent}-{suffix}"
    if agent in COMMON_AGENTS:
        return basename
    return f"{language}-{basename}"


def ballast_notice() -> str:
    return (
        f"Created by [Ballast](https://github.com/everydaydevopsio/ballast) "
        f"v{ballast_version()}. Do not edit this section."
    )


def repository_facts_section() -> list[str]:
    override_path = os.environ.get("BALLAST_REPOSITORY_FACTS_FILE", "").strip()
    if override_path:
        try:
            payload = json.loads(Path(override_path).read_text(encoding="utf-8"))
            lines = payload.get("repositoryFactsSection")
            if (
                isinstance(lines, list)
                and lines
                and all(isinstance(line, str) for line in lines)
            ):
                return lines
        except (OSError, json.JSONDecodeError, UnicodeDecodeError):
            # Invalid/unreadable override payload should fall back to the
            # built-in repository facts scaffold.
            pass
    return [
        "## Repository Facts",
        "",
        "Use this section for durable repo-specific facts that agents repeatedly need. Prefer facts stored here over re-deriving them with shell commands on every task.",
        "",
        "Keep only stable, reviewable metadata here. Do not store secrets, credentials, or ephemeral runtime state.",
        "",
        "Suggested facts to record:",
        "",
        "- Canonical GitHub repo: `<OWNER/REPO>`",
        "- Default branch: `<main>`",
        "- Primary package manager: `<pnpm | npm | yarn | uv | go>`",
        "- Version-file locations agents should check first: `<.nvmrc, packageManager, pyproject.toml, go.mod, etc.>`",
        "- Canonical config files: `<paths agents should read before falling back to discovery>`",
        "- Primary CI workflows: `<workflow filenames>`",
        "- Primary release/publish workflows: `<workflow filenames>`",
        "- Deployment owner and promotion target: `<team, GitOps repository, and environments, or none>`",
        "- Preferred build/test/lint/format/coverage commands: `<commands>`",
        "- Coverage threshold: `<value>`",
        "- Generated or protected paths agents should avoid editing directly: `<paths>`",
        "",
        "Update this section when those facts change. If live runtime state is required, discover it separately instead of treating it as a durable repo fact.",
    ]


def support_rule_reference(target: str, basename: str) -> str:
    rule_subdir = os.environ.get("BALLAST_RULE_SUBDIR", "").strip()
    if rule_subdir and not re.fullmatch(r"[A-Za-z0-9_-]+", rule_subdir):
        raise ValueError(
            f"Invalid BALLAST_RULE_SUBDIR value {rule_subdir!r}. Only letters, digits, '-' and '_' are allowed."
        )
    scoped_basename = (
        basename
        if not rule_subdir
        or rule_subdir == "common"
        or basename.startswith(f"{rule_subdir}-")
        else f"{rule_subdir}-{basename}"
    )
    root = f".{target}/rules"
    if rule_subdir:
        return f"{root}/{rule_subdir}/{scoped_basename}.md"
    return f"{root}/{scoped_basename}.md"


def build_codex_agents_md(
    agents: list[str],
    skills: list[str],
    language: str,
    tools: dict[str, list[str]] | None = None,
    publishing_profiles: list[str] | None = None,
    deployment_model: str | None = None,
) -> str:
    lines = [
        "# AGENTS.md",
        "",
        "This file provides shared repository guidance for agent tools that read AGENTS.md.",
        "",
        *repository_facts_section(),
        "",
        "## Installed agent rules",
        "",
        ballast_notice(),
        "",
        *render_repository_tool_policy_manifest_lines(tools),
        "Read and follow these rule files in `.codex/rules/` when they apply:",
        "",
    ]
    for agent in agents:
        for suffix in list_rule_suffixes(
            agent, language, publishing_profiles, deployment_model
        ):
            basename = rule_basename(agent, language, suffix)
            description = (
                get_codex_rule_description(agent, language, suffix)
                or f"Rules for {basename}"
            )
            lines.append(
                f"- `{support_rule_reference('codex', basename)}` — {description}"
            )
    if skills:
        lines.extend(
            [
                "",
                "## Installed skills",
                "",
                ballast_notice(),
                "",
                "Read and use these skill files in `.codex/skills/` when they are relevant:",
                "",
            ]
        )
        for skill in skills:
            lines.append(
                f"- `.codex/skills/{skill}/SKILL.md` — {skill_description(skill, language)}"
            )
    lines.append("")
    return "\n".join(lines)


def build_claude_md(
    agents: list[str],
    skills: list[str],
    language: str,
    tools: dict[str, list[str]] | None = None,
    publishing_profiles: list[str] | None = None,
    deployment_model: str | None = None,
) -> str:
    lines = [
        "# CLAUDE.md",
        "",
        "This file provides guidance to Claude Code for working in this repository.",
        "",
        *repository_facts_section(),
        "",
        "## Installed agent rules",
        "",
        ballast_notice(),
        "",
        *render_repository_tool_policy_manifest_lines(tools),
        "Read and follow these rule files in `.claude/rules/` when they apply:",
        "",
    ]
    for agent in agents:
        for suffix in list_rule_suffixes(
            agent, language, publishing_profiles, deployment_model
        ):
            basename = rule_basename(agent, language, suffix)
            description = (
                get_codex_rule_description(agent, language, suffix)
                or f"Rules for {basename}"
            )
            lines.append(
                f"- `{support_rule_reference('claude', basename)}` — {description}"
            )
    if skills:
        lines.extend(
            [
                "",
                "## Installed skills",
                "",
                ballast_notice(),
                "",
                "These skills are registered with Claude Code. Invoke one by name (for example `/ballast-audit`) when it is relevant:",
                "",
            ]
        )
        for skill in skills:
            lines.append(f"- `/{skill}` — {skill_description(skill, language)}")
    lines.append("")
    return "\n".join(lines)


def build_gemini_md(
    agents: list[str],
    skills: list[str],
    language: str,
    tools: dict[str, list[str]] | None = None,
    publishing_profiles: list[str] | None = None,
    deployment_model: str | None = None,
) -> str:
    lines = [
        "# GEMINI.md",
        "",
        "This file provides guidance to Gemini CLI for working in this repository.",
        "",
    ]
    lines.extend(repository_facts_section())
    lines.extend(
        [
            "",
            "## Memory Tiering",
            "",
            "Follow these routing rules for persisting long-lived facts and preferences:",
            "",
            "- **Team-shared (Repository)**: Use this `GEMINI.md` file for architecture, workflows, and repo-wide rules.",
            "- **Private (Local Setup)**: Use the private project memory (`MEMORY.md` in the ballast memory folder) for local machine notes or private workflows.",
            "- **Global (Personal)**: Use the global personal memory (`~/.gemini/GEMINI.md`) for cross-project personal coding preferences.",
            "",
            "---",
            "",
            "## Installed agent rules",
            "",
            ballast_notice(),
            "",
            *render_repository_tool_policy_manifest_lines(tools),
            "Read and follow these rule files in `.gemini/rules/` when they apply:",
            "",
        ]
    )
    for agent in agents:
        for suffix in list_rule_suffixes(
            agent, language, publishing_profiles, deployment_model
        ):
            basename = rule_basename(agent, language, suffix)
            description = (
                get_codex_rule_description(agent, language, suffix)
                or f"Rules for {basename}"
            )
            lines.append(
                f"- `{support_rule_reference('gemini', basename)}` — {description}"
            )
    if skills:
        lines.extend(
            [
                "",
                "## Installed skills",
                "",
                ballast_notice(),
                "",
                "Read and use these skill files in `.gemini/rules/` when they are relevant:",
                "",
            ]
        )
        for skill in skills:
            lines.append(
                f"- `.gemini/rules/{skill}.md` — {skill_description(skill, language)}"
            )
    lines.append("")
    return "\n".join(lines)


def normalize_line_endings(content: str) -> str:
    return content.replace("\r\n", "\n").replace("\r", "\n")


def split_frontmatter_document(content: str) -> tuple[str | None, str]:
    normalized = normalize_line_endings(content)
    match = re.match(r"^\s*---\n([\s\S]*?)\n---\n?", normalized)
    if not match:
        return None, normalized.lstrip()
    return match.group(0).rstrip(), normalized[match.end() :].lstrip()


def extract_frontmatter_yaml(frontmatter: str) -> str | None:
    match = re.match(r"^---\n([\s\S]*?)\n---$", frontmatter)
    if not match:
        return None
    return match.group(1)


def parse_top_level_yaml_blocks(yaml_content: str) -> tuple[str, list[tuple[str, str]]]:
    lines = normalize_line_endings(yaml_content).split("\n")
    blocks: list[tuple[str, str]] = []
    preamble_lines: list[str] = []
    current_key: str | None = None
    current_lines: list[str] = []

    def flush_current() -> None:
        nonlocal current_key, current_lines
        if current_key is not None:
            blocks.append((current_key, "\n".join(current_lines).rstrip()))
        current_key = None
        current_lines = []

    for line in lines:
        key_match = re.match(r"^([A-Za-z0-9_-]+):(.*)$", line)
        if key_match:
            flush_current()
            current_key = key_match.group(1)
            current_lines = [line]
            continue
        if current_key is None:
            preamble_lines.append(line)
        else:
            current_lines.append(line)

    flush_current()
    return "\n".join(preamble_lines).strip(), blocks


def split_nested_yaml_block(block: str) -> tuple[str, str, int] | None:
    lines = block.split("\n")
    if len(lines) < 2:
        return None

    body_lines = lines[1:]
    non_empty = [line for line in body_lines if line.strip()]
    if not non_empty:
        return None

    indent = min(len(line) - len(line.lstrip(" ")) for line in non_empty)
    if indent == 0:
        return None

    dedented_lines = []
    for line in body_lines:
        if not line.strip():
            dedented_lines.append("")
            continue
        dedented_lines.append(line[indent:])

    if any(line.startswith("- ") for line in dedented_lines if line):
        return None

    return lines[0], "\n".join(dedented_lines).rstrip(), indent


def merge_yaml_blocks(existing_block: str, canonical_block: str) -> str:
    existing_nested = split_nested_yaml_block(existing_block)
    canonical_nested = split_nested_yaml_block(canonical_block)
    if existing_nested is None or canonical_nested is None:
        return existing_block

    merged_body = merge_yaml_mapping_content(existing_nested[1], canonical_nested[1])
    if merged_body is None:
        return existing_block

    header = existing_nested[0]
    indent = canonical_nested[2]
    lines = [header]
    for line in merged_body.split("\n"):
        lines.append((" " * indent + line) if line else "")
    return "\n".join(lines).rstrip()


# Frontmatter values Ballast once generated whose wording has since changed.
# They are compared on the decoded scalar with whitespace collapsed, so a value
# a YAML writer folded across lines, or wrote as a block scalar, still matches
# and gives way to the canonical value.
SUPERSEDED_FRONTMATTER_VALUES: dict[str, tuple[str, ...]] = {
    "description": (
        "Branch-local TODO tracking - manage tasks/todo.md and triage before PR",
    ),
}


def yaml_scalar_value(block_text: str) -> str:
    """Loosely decode a top-level scalar block for comparison with legacy values."""
    _, found, rest = block_text.partition(":")
    if not found:
        return ""
    lines = rest.split("\n")
    first = lines[0].strip()
    for indicator in (">-", ">+", ">", "|-", "|+", "|"):
        if first == indicator or first.startswith(indicator + " "):
            # Block scalar: the indicator line may carry a comment; the content
            # lines hold no comments ("#" is literal there).
            return " ".join(" ".join(lines[1:]).split())
    value = " ".join(rest.split())
    if value and value[0] in "'\"":
        # Quoted scalar, optionally followed by a comment.
        decoded = decode_yaml_quoted_scalar(value)
        return value if decoded is None else decoded
    # Plain scalar: " #" starts a comment.
    index = value.find(" #")
    return value[:index].strip() if index >= 0 else value


def decode_yaml_quoted_scalar(value: str) -> str | None:
    """Decode a quoted scalar up to its real closing delimiter.

    Honours YAML escapes ('' inside single quotes, a backslash inside double
    quotes) and accepts only a comment after the closing quote, so a quote in a
    trailing comment (such as an apostrophe) is never taken as the delimiter.
    """
    quote = value[0]
    decoded: list[str] = []
    index = 1
    while index < len(value):
        char = value[index]
        if quote == "'" and char == "'" and value[index + 1 : index + 2] == "'":
            decoded.append("'")
            index += 2
            continue
        if quote == '"' and char == "\\" and index + 1 < len(value):
            decoded.append(value[index + 1])
            index += 2
            continue
        if char == quote:
            after = value[index + 1 :].strip()
            if not after or after.startswith("#"):
                return "".join(decoded)
            return None
        decoded.append(char)
        index += 1
    return None


def is_superseded_yaml_block(key: str, block_text: str) -> bool:
    return yaml_scalar_value(block_text) in SUPERSEDED_FRONTMATTER_VALUES.get(key, ())


def merge_yaml_mapping_content(existing_yaml: str, canonical_yaml: str) -> str | None:
    existing_preamble, existing_blocks = parse_top_level_yaml_blocks(existing_yaml)
    canonical_preamble, canonical_blocks = parse_top_level_yaml_blocks(canonical_yaml)
    if not canonical_blocks:
        return None

    existing_by_key = {key: block for key, block in existing_blocks}
    canonical_keys = {key for key, _ in canonical_blocks}
    merged_blocks: list[str] = []

    for key, block in canonical_blocks:
        if key in existing_by_key and not is_superseded_yaml_block(
            key, existing_by_key[key]
        ):
            merged_blocks.append(merge_yaml_blocks(existing_by_key[key], block))
        else:
            merged_blocks.append(block)

    for key, block in existing_blocks:
        if key not in canonical_keys:
            merged_blocks.append(block)

    preamble = canonical_preamble or existing_preamble
    parts = [part for part in [preamble, *merged_blocks] if part]
    return "\n".join(parts).rstrip()


def merge_frontmatter(
    existing_frontmatter: str | None, canonical_frontmatter: str | None
) -> str | None:
    if not canonical_frontmatter:
        return existing_frontmatter
    if not existing_frontmatter:
        return canonical_frontmatter

    existing_yaml = extract_frontmatter_yaml(existing_frontmatter)
    canonical_yaml = extract_frontmatter_yaml(canonical_frontmatter)
    if existing_yaml is None or canonical_yaml is None:
        return existing_frontmatter

    merged_yaml = merge_yaml_mapping_content(existing_yaml, canonical_yaml)
    if merged_yaml is None:
        return existing_frontmatter
    return f"---\n{merged_yaml}\n---"


def parse_markdown_body(content: str) -> tuple[str, list[tuple[str, str]]]:
    normalized = normalize_line_endings(content)
    matches = list(re.finditer(r"^## .*(?:\n|$)", normalized, re.MULTILINE))
    if not matches:
        return normalized.strip(), []

    intro = normalized[: matches[0].start()].strip()
    sections: list[tuple[str, str]] = []
    for index, match in enumerate(matches):
        end = (
            matches[index + 1].start() if index + 1 < len(matches) else len(normalized)
        )
        section_text = normalized[match.start() : end].strip()
        heading = section_text.splitlines()[0]
        sections.append((heading, section_text))
    return intro, sections


# Exact lines Ballast once generated whose policy has since changed. A
# user-edited rule keeps its own text through the merge, so these legacy lines
# (frontmatter included) are rewritten in place; any line the user added is
# left alone.
SUPERSEDED_RULE_LINES: tuple[tuple[str, str], ...] = (
    (
        "Keep `tasks/todo.md` aligned with the structured execution template, and make sure outstanding work is resolved or promoted before a PR is completed.",
        "Keep `tasks/todo.md` aligned with the structured execution template, and consolidate outstanding work into the configured task system during the PR, then delete the file before merge.",
    ),
    (
        "Manage `tasks/todo.md` during branch work. Triage all unchecked items before creating a PR.",
        "Manage `tasks/todo.md` during branch work. Consolidate unchecked items into the task system during the PR, then delete the file before merge.",
    ),
    (
        "- **Branch TODO triage**: track branch work in `tasks/todo.md`; before creating a PR, resolve, promote (to the configured task system), or remove every unchecked item.",
        "- **Branch TODO consolidation**: track branch work in `tasks/todo.md`, one per branch; during the PR, resolve or remove obsolete items, promote still-relevant work to the configured tracker or an approved durable project artifact when no tracker is configured, retain the TODO until recorded, then delete the file before merge.",
    ),
    (
        "**Severity:** <Critical|High|Medium|Low>",
        "**Severity:** <High|Medium|Low>",
    ),
    (
        "- `tasks/todo.md` may merge into `main` as the record of branch work.",
        "- `tasks/todo.md` does not merge into the default branch; the PR description and linked issues are the durable record.",
    ),
    (
        "- Items promoted to tracked issues should include the issue URL before the PR is merged.",
        "- Items promoted to tracked issues must have their issue URLs in the PR description before the PR is merged.",
    ),
    (
        "description: 'Branch-local TODO tracking - manage tasks/todo.md and triage before PR'",
        "description: 'Branch-local TODO tracking - manage tasks/todo.md and consolidate it during the PR'",
    ),
    (
        "description: Branch-local TODO tracking - manage tasks/todo.md and triage before PR",
        "description: Branch-local TODO tracking - manage tasks/todo.md and consolidate it during the PR",
    ),
)

# Ballast-generated sections that canonical output no longer carries.
# "signature" is a line of the generated body, so a user-authored section that
# merely reuses the heading is preserved. "legacy_lines" are stripped and
# whatever a team added moves into "carry_to"; without "legacy_lines" the
# whole section is dropped.
SUPERSEDED_SECTIONS: tuple[dict[str, object], ...] = (
    {
        "heading": "## Repository Tool Policy",
        "signature": "Check `.rulesrc.json` `tools` before adding, installing, or running language tooling.",
    },
    {
        "heading": "## Before Creating a PR",
        "signature": "When preparing a PR, check `tasks/todo.md` for unchecked execution checklist items",
        "legacy_lines": (
            "When preparing a PR, check `tasks/todo.md` for unchecked execution checklist items, unresolved acceptance criteria, missing test evidence, and unfinished outcome notes.",
            "Do not proceed with the PR until each remaining item has been triaged:",
            "1. Resolve it now.",
            "2. Promote it to the configured task system and record the issue link.",
            "3. Remove it only if it is no longer relevant.",
        ),
        "carry_to": "## PR Consolidation and Cleanup",
    },
)


def replace_superseded_lines(text: str) -> str:
    replacements = dict(SUPERSEDED_RULE_LINES)
    return "\n".join(replacements.get(line, line) for line in text.split("\n"))


def superseded_remnant(heading: str, text: str) -> tuple[str, str] | None:
    """Return (team-added remnant, carry target) for a superseded section, else None."""
    for rule in SUPERSEDED_SECTIONS:
        if heading != rule["heading"] or str(rule["signature"]) not in text:
            continue
        legacy_lines = rule.get("legacy_lines")
        if not legacy_lines:
            return "", ""
        legacy = set(legacy_lines)  # type: ignore[arg-type]
        kept = [
            line for line in text.split("\n")[1:] if line.rstrip(" \t") not in legacy
        ]
        remnant = re.sub(r"\n{3,}", "\n\n", "\n".join(kept)).strip()
        return remnant, str(rule.get("carry_to", ""))
    return None


def merge_markdown_bodies(existing: str, canonical: str) -> str:
    if not existing.strip():
        return canonical
    existing = existing.replace("\r\n", "\n")

    existing_intro, existing_sections = parse_markdown_body(existing)
    canonical_intro, canonical_sections = parse_markdown_body(canonical)
    existing_by_heading = {heading: text for heading, text in existing_sections}
    canonical_headings = {heading for heading, _ in canonical_sections}

    # Drop stale Ballast-generated sections instead of preserving them like
    # user-authored ones, but carry any team additions into the replacement.
    carried: dict[str, list[str]] = {}
    trailing: list[str] = []
    for heading, text in existing_sections:
        if heading in canonical_headings:
            continue
        superseded = superseded_remnant(heading, text)
        if superseded is None:
            trailing.append(text)
            continue
        remnant, carry_to = superseded
        if not remnant:
            continue
        if carry_to and carry_to in canonical_headings:
            carried.setdefault(carry_to, []).append(remnant)
        else:
            trailing.append(f"{heading}\n\n{remnant}")

    parts: list[str] = []
    intro = existing_intro or canonical_intro
    if intro:
        parts.append(intro)

    for heading, text in canonical_sections:
        section_text = existing_by_heading.get(heading, text)
        parts.append("\n\n".join([section_text, *carried.get(heading, [])]))

    parts.extend(trailing)
    return "\n\n".join(parts).rstrip() + "\n"


def patch_rule_content(existing: str, canonical: str, target: str) -> str:
    if not existing.strip():
        return canonical

    # A rule whose checksum marker still verifies has never been user-edited;
    # replace it wholesale so removed Ballast-generated sections do not linger
    # as preserved "user" sections. Only edited files get the section merge.
    # Verify against normalized line endings so a CRLF checkout (for example
    # via git autocrlf) still counts as pristine.
    if verify_rule_checksum(normalize_line_endings(existing)):
        return canonical
    existing = replace_superseded_lines(normalize_line_endings(existing))

    if target in {"cursor", "opencode"}:
        existing_frontmatter, existing_body = split_frontmatter_document(existing)
        canonical_frontmatter, canonical_body = split_frontmatter_document(canonical)
        frontmatter = merge_frontmatter(existing_frontmatter, canonical_frontmatter)
        body = merge_markdown_bodies(existing_body, canonical_body)
        if frontmatter:
            return f"{frontmatter}\n\n{body}"
        return body

    return merge_markdown_bodies(existing, canonical)


def find_markdown_section_range(content: str, heading: str) -> tuple[int, int] | None:
    ranges = find_markdown_section_ranges(content, heading)
    return ranges[0] if ranges else None


def find_markdown_section_ranges(content: str, heading: str) -> list[tuple[int, int]]:
    normalized = normalize_line_endings(content)
    lines = normalized.split("\n")
    target = f"## {heading}"
    in_fence = False
    offset = 0
    headings: list[tuple[str, int]] = []

    for line in lines:
        if line.startswith("```"):
            in_fence = not in_fence
        if not in_fence and line.startswith("## "):
            headings.append((line, offset))
        offset += len(line) + 1

    ranges: list[tuple[int, int]] = []
    for index, (line, start) in enumerate(headings):
        if line != target:
            continue
        end = headings[index + 1][1] if index + 1 < len(headings) else len(normalized)
        ranges.append((start, end))
    return ranges


def has_ballast_managed_notice(section: str) -> bool:
    return (
        "Created by [Ballast]" in section or "Created by Ballast." in section
    ) and "Do not edit this section." in section


REPOSITORY_FACT_LINE_RE = re.compile(r"^- ([^:`]+): `([^`]*)`$")


def _is_placeholder_fact_value(value: str) -> bool:
    return value.startswith("<") and value.endswith(">")


def fill_placeholder_repository_facts(existing: str, canonical: str) -> str:
    """Fill still-unfilled ``<placeholder>`` fact lines in the existing
    Repository Facts section with discovered values from the canonical
    section. Lines a user has populated are never touched, and facts
    discovery could not resolve stay as placeholders."""
    existing_range = find_markdown_section_range(existing, "Repository Facts")
    canonical_range = find_markdown_section_range(canonical, "Repository Facts")
    if existing_range is None or canonical_range is None:
        return existing

    discovered: dict[str, str] = {}
    for line in canonical[canonical_range[0] : canonical_range[1]].split("\n"):
        match = REPOSITORY_FACT_LINE_RE.match(line)
        if not match or _is_placeholder_fact_value(match.group(2)):
            continue
        discovered[match.group(1)] = line
    if not discovered:
        return existing

    lines = existing[existing_range[0] : existing_range[1]].split("\n")
    for index, line in enumerate(lines):
        match = REPOSITORY_FACT_LINE_RE.match(line)
        if not match or not _is_placeholder_fact_value(match.group(2)):
            continue
        lines[index] = discovered.get(match.group(1), line)
    return (
        existing[: existing_range[0]] + "\n".join(lines) + existing[existing_range[1] :]
    )


def patch_codex_agents_md(
    existing: str, canonical: str, replace_unmanaged_sections: bool = True
) -> str:
    if not existing.strip():
        return normalize_line_endings(canonical)

    # Normalize up-front so section offsets computed on normalized content are
    # applied to identical strings (matches the TS and Go implementations).
    existing = normalize_line_endings(existing)
    canonical = normalize_line_endings(canonical)
    next_content = fill_placeholder_repository_facts(existing, canonical)
    for heading in ("Installed agent rules", "Installed skills"):
        canonical_range = find_markdown_section_range(canonical, heading)
        if not canonical_range:
            continue
        canonical_section = canonical[canonical_range[0] : canonical_range[1]].rstrip()

        existing_range = next(
            (
                range_
                for range_ in find_markdown_section_ranges(next_content, heading)
                if replace_unmanaged_sections
                or has_ballast_managed_notice(next_content[range_[0] : range_[1]])
            ),
            None,
        )
        if not existing_range:
            next_content = next_content.rstrip() + "\n\n" + canonical_section + "\n"
            continue

        next_content = (
            next_content[: existing_range[0]].rstrip()
            + "\n\n"
            + canonical_section
            + "\n\n"
            + next_content[existing_range[1] :].lstrip()
        ).rstrip() + "\n"

    return next_content


def prompt(question: str) -> str:
    return input(question).strip()


def prompt_yes_no(question: str, default: bool = False) -> bool:
    suffix = " [Y/n]: " if default else " [y/N]: "
    value = prompt(question + suffix).lower()
    if not value:
        return default
    return value in {"y", "yes"}


def is_stdin_interactive() -> bool:
    return sys.stdin.isatty()


def support_file_path(root: Path, target: str) -> Path | None:
    if target == "claude":
        return root / "CLAUDE.md"
    if target == "gemini":
        return root / "GEMINI.md"
    if target == "codex":
        return root / "AGENTS.md"
    return None


def confirm_support_file_overwrite(
    root: Path, target: str, force: bool, yes: bool
) -> tuple[str | None, str | None]:
    if not force:
        return None, None
    if os.environ.get("BALLAST_DISABLE_SUPPORT_FILES") == "1":
        return None, None
    support_file = support_file_path(root, target)
    if support_file is None or not support_file.exists():
        return None, None
    if is_ci_mode() or yes or not is_stdin_interactive():
        return (
            None,
            f"Cannot overwrite existing support file {support_file.name} in non-interactive mode. Re-run from an interactive terminal without --yes to confirm the destructive overwrite.",
        )
    approved = prompt_yes_no(
        "\n"
        f"⚠️  {support_file.name} already exists and may contain your customizations.\n"
        "    --force will replace it with the canonical template.\n"
        "    Your current file will be lost.\n\n"
        "    Continue?"
    )
    return (None, None) if approved else (str(support_file), None)


def prompt_targets() -> list[str]:
    value = prompt(f"AI platform(s) ({', '.join(TARGETS)}, comma-separated): ")
    if value.strip().lower() == "all":
        return list(TARGETS)
    resolved = normalize_target_tokens(value)
    if resolved and all(target in TARGETS for target in resolved):
        return resolved
    print(f"Invalid targets. Choose from: {', '.join(TARGETS)}")
    return prompt_targets()


def prompt_agents(language: str) -> list[str]:
    agent_ids = AGENTS_BY_LANGUAGE[language]
    value = prompt(f'Agents (comma-separated or "all") [{", ".join(agent_ids)}]: ')
    if not value:
        return list(agent_ids)
    tokens = parse_agent_tokens(value, False, language)
    resolved = [t for t in tokens if is_valid_agent(t, language)]
    if resolved:
        return resolved
    print(f"Invalid agents. Use 'all' or comma-separated: {', '.join(agent_ids)}")
    return prompt_agents(language)


def prompt_skills(language: str) -> list[str]:
    skill_ids = SKILLS_BY_LANGUAGE[language]
    if not skill_ids:
        return []
    value = prompt(
        f'Skills (comma-separated, "all", or blank for none) [{", ".join(skill_ids)}]: '
    )
    if not value:
        return []
    tokens = parse_skill_tokens(value, False, language)
    resolved = [t for t in tokens if is_valid_skill(t, language)]
    if resolved:
        return resolved
    print(f"Invalid skills. Use 'all' or comma-separated: {', '.join(skill_ids)}")
    return prompt_skills(language)


def prompt_deployment_model() -> str:
    value = prompt(
        "App deployment model for publishing (use none for CLI/library/SDK-only projects) "
        f"[{', '.join(DEPLOYMENT_MODELS)}] (default: none): "
    )
    normalized = normalize_deployment_model(value)
    if not normalized:
        return "none"
    if normalized in DEPLOYMENT_MODELS:
        return normalized
    print(f"Invalid deployment model. Choose one of: {', '.join(DEPLOYMENT_MODELS)}")
    return prompt_deployment_model()


def prompt_task_system() -> str:
    value = prompt(
        "Task system for tasks "
        f"[{', '.join(TASK_SYSTEMS)}] (default: {DEFAULT_TASK_SYSTEM}): "
    )
    normalized = normalize_task_system(value)
    if not normalized:
        return DEFAULT_TASK_SYSTEM
    if normalized in TASK_SYSTEMS:
        return normalized
    print(f"Invalid task system. Choose one of: {', '.join(TASK_SYSTEMS)}")
    return prompt_task_system()


def resolve_task_system_for_tasks(current: str | None, non_interactive: bool) -> str:
    normalized = normalize_task_system(current)
    if normalized:
        if normalized not in TASK_SYSTEMS:
            raise ValueError(
                f"invalid taskSystem {normalized!r}; use one of: {', '.join(TASK_SYSTEMS)}"
            )
        return normalized
    if non_interactive:
        return DEFAULT_TASK_SYSTEM
    return prompt_task_system()


def resolve_deployment_model_for_publishing(
    current: str | None, non_interactive: bool
) -> str:
    normalized = normalize_deployment_model(current)
    if normalized:
        if normalized not in DEPLOYMENT_MODELS:
            raise ValueError(
                f"invalid deploymentModel {normalized!r}; use one of: {', '.join(DEPLOYMENT_MODELS)}"
            )
        return normalized
    if non_interactive:
        return "none"
    return prompt_deployment_model()


def prompt_code_reviewer() -> str:
    value = prompt(
        "Code review agent for the PR review cycle "
        f"[{', '.join(CODE_REVIEWERS)}, or skill:<skill-name>] "
        f"(default: {DEFAULT_CODE_REVIEWER}): "
    )
    if not value.strip():
        return DEFAULT_CODE_REVIEWER
    normalized = normalize_code_reviewer(value)
    if normalized:
        return normalized
    print(
        "Invalid code reviewer. Choose one of: "
        f"{', '.join(CODE_REVIEWERS)}, or skill:<skill-name>"
    )
    return prompt_code_reviewer()


def resolve_code_reviewer_for_skill(current: object, non_interactive: bool) -> str:
    """Flag or saved value, else prompt, else the default.

    Mirrors the TypeScript and Go backends so the documented interactive flow is
    the same whichever backend runs.
    """
    normalized = normalize_code_reviewer(current)
    if normalized:
        return normalized
    if non_interactive:
        return DEFAULT_CODE_REVIEWER
    return prompt_code_reviewer()


def resolve_requested_targets(raw: object) -> list[str]:
    if raw is None:
        return []
    if isinstance(raw, list):
        return normalize_target_tokens([str(item) for item in raw if item is not None])
    if isinstance(raw, str):
        return normalize_target_tokens(raw)
    return normalize_target_tokens(str(raw))


def resolve_target_and_agents(
    args: argparse.Namespace, root: Path, language: str
) -> tuple[list[str], list[str], list[str], str | None, str | None] | None:
    cfg = load_config(root, language)
    ci = is_ci_mode() or bool(args.yes)

    target_from_flag = resolve_requested_targets(getattr(args, "target", None))
    agents_from_flag = (
        parse_agent_tokens(args.agent, bool(args.all), language)
        if (args.agent or args.all)
        else None
    )
    skills_from_flag = (
        parse_skill_tokens(args.skill, bool(args.all_skills), language)
        if (getattr(args, "skill", None) or bool(getattr(args, "all_skills", False)))
        else None
    )
    deployment_model_from_flag = normalize_deployment_model(
        getattr(args, "deployment_model", "")
    )
    task_system_from_flag = normalize_task_system(getattr(args, "task_system", ""))
    if (
        deployment_model_from_flag
        and deployment_model_from_flag not in DEPLOYMENT_MODELS
    ):
        raise ValueError(
            f"Invalid --deployment-model. Use: {', '.join(DEPLOYMENT_MODELS)}"
        )
    if task_system_from_flag and task_system_from_flag not in TASK_SYSTEMS:
        raise ValueError(f"Invalid --task-system. Use: {', '.join(TASK_SYSTEMS)}")
    raw_code_reviewer = (getattr(args, "code_reviewer", "") or "").strip()
    code_reviewer_from_flag = normalize_code_reviewer(raw_code_reviewer)
    if raw_code_reviewer and not code_reviewer_from_flag:
        raise ValueError(
            f"Invalid --code-reviewer. Use: {', '.join(CODE_REVIEWERS)}, "
            "or skill:<skill-name>"
        )

    if (
        cfg
        and not target_from_flag
        and agents_from_flag is None
        and skills_from_flag is None
    ):
        agents = with_implicit_agents(list(cfg["agents"]))
        deployment_model = normalize_deployment_model(cfg.get("deploymentModel"))
        task_system = normalize_task_system(cfg.get("taskSystem"))
        if "publishing" in agents:
            deployment_model = resolve_deployment_model_for_publishing(
                deployment_model, ci
            )
        if "tasks" in agents:
            task_system = resolve_task_system_for_tasks(task_system, ci)
        return (
            list(cfg["targets"]),
            agents,
            list(cfg.get("skills") or []),
            deployment_model,
            task_system,
        )

    targets = target_from_flag or (list(cfg["targets"]) if cfg else None)
    agents = (
        with_implicit_agents(agents_from_flag)
        if agents_from_flag is not None
        else (with_implicit_agents(list(cfg["agents"])) if cfg else None)
    )
    skills = (
        skills_from_flag
        if skills_from_flag is not None
        else (list(cfg.get("skills") or []) if cfg else [])
    )
    deployment_model = deployment_model_from_flag or (
        normalize_deployment_model(cfg.get("deploymentModel")) if cfg else ""
    )
    task_system = task_system_from_flag or (
        normalize_task_system(cfg.get("taskSystem")) if cfg else ""
    )

    if targets and ((agents and len(agents) > 0) or len(skills) > 0):
        if agents and "publishing" in agents:
            deployment_model = resolve_deployment_model_for_publishing(
                deployment_model, ci
            )
        if agents and "tasks" in agents:
            task_system = resolve_task_system_for_tasks(task_system, ci)
        return targets, agents or [], skills, deployment_model, task_system

    if ci:
        return None

    resolved_targets = targets if targets else prompt_targets()
    resolved_agents = agents if agents and len(agents) > 0 else prompt_agents(language)
    resolved_skills = skills if skills else prompt_skills(language)
    if "publishing" in resolved_agents:
        deployment_model = resolve_deployment_model_for_publishing(deployment_model, ci)
    if "tasks" in resolved_agents:
        task_system = resolve_task_system_for_tasks(task_system, ci)
    return (
        resolved_targets,
        resolved_agents,
        resolved_skills,
        deployment_model,
        task_system,
    )


def install(
    root: Path,
    target: str,
    agents: list[str],
    skills: list[str],
    language: str,
    force: bool,
    patch: bool,
    persist: bool,
    patch_claude_md: bool = False,
    patch_gemini_md: bool = False,
    skip_support_files: set[str] | None = None,
    deployment_model: str | None = None,
    task_system: str | None = None,
    code_reviewer: str | None = None,
    refresh_task_rules: bool = False,
) -> InstallResult:
    result = InstallResult()
    agents = with_implicit_agents(agents)
    processed_agents: list[str] = []
    processed_skills: list[str] = []
    disable_support_files = os.environ.get("BALLAST_DISABLE_SUPPORT_FILES") == "1"
    refresh_managed_skills = os.environ.get("BALLAST_REFRESH_SKILLS") == "1"

    try:
        ensure_gitignore_entry(root, ".ballast/")
    except Exception as err:
        result.errors.append(("gitignore", str(err)))

    if persist:
        save_config(
            root,
            language,
            target,
            agents,
            skills,
            deployment_model,
            task_system,
            code_reviewer,
        )

    config_for_support_files = load_config(root, language)
    rule_tools = (
        config_for_support_files.get("tools")
        if config_for_support_files
        and isinstance(config_for_support_files.get("tools"), dict)
        else None
    )
    rule_publishing_profiles = (
        normalize_publishing_profiles(
            config_for_support_files.get("publishingProfiles")
        )
        if config_for_support_files
        else []
    )
    rule_deployment_model = (
        config_for_support_files.get("deploymentModel")
        if config_for_support_files
        else None
    )
    rule_profile = (
        config_for_support_files.get("ruleProfile")
        if config_for_support_files
        else None
    ) or "full"
    configured_languages = (
        config_for_support_files.get("languages")
        if config_for_support_files
        and isinstance(config_for_support_files.get("languages"), list)
        and config_for_support_files.get("languages")
        else [language]
    )
    support_agents = with_implicit_agents(
        config_for_support_files.get("agents", agents)
        if config_for_support_files
        else agents
    )
    if rule_profile == "minimal":
        support_agents = ["core"]
    support_skills = (
        config_for_support_files.get("skills", skills)
        if config_for_support_files
        else skills
    )
    config_task_system = (
        config_for_support_files.get("taskSystem") if config_for_support_files else None
    )
    task_system = task_system or (
        config_task_system if isinstance(config_task_system, str) else None
    )
    skipped_support_files = skip_support_files or set()

    if target == "codex" and refresh_managed_skills:
        for skill in COMMON_SKILLS:
            legacy = legacy_codex_skill_destination(root, skill)
            if not legacy.exists():
                continue
            if "Created by Ballast" in legacy.read_text(encoding="utf-8"):
                legacy.unlink()

    # Minimal profile: emit only the compiled core rule; the configured agent
    # set stays in .rulesrc.json so switching back to full restores it.
    profile_agents = ["core"] if rule_profile == "minimal" else agents
    for agent in profile_agents:
        if not is_valid_agent(agent, language):
            result.errors.append((agent, "Unknown agent"))
            continue

        agent_installed = False
        agent_skipped = False
        agent_processed = False

        try:
            for suffix in list_rule_suffixes(
                agent, language, rule_publishing_profiles, rule_deployment_model
            ):
                basename = rule_basename(agent, language, suffix)
                dst = destination(root, target, basename)
                content = build_content(
                    agent,
                    target,
                    language,
                    suffix,
                    root,
                    deployment_model,
                    task_system if isinstance(task_system, str) else None,
                    rule_tools,
                    languages=configured_languages,
                )
                if (
                    dst.exists()
                    and not force
                    and not patch
                    and not (refresh_task_rules and agent == "tasks")
                ):
                    agent_skipped = True
                    agent_processed = True
                    continue
                dst.parent.mkdir(parents=True, exist_ok=True)
                next_content = (
                    patch_rule_content(dst.read_text(encoding="utf-8"), content, target)
                    if dst.exists() and not force and patch
                    else content
                )
                dst.write_text(next_content, encoding="utf-8")
                result.installed_rules.append((agent, suffix, dst))
                agent_installed = True
                agent_processed = True
            if agent_processed:
                processed_agents.append(agent)
            if agent_installed:
                result.installed.append(agent)
            if agent_skipped and not agent_installed:
                result.skipped.append(agent)
        except Exception as err:
            result.errors.append((agent, str(err)))

    for skill in skills:
        if not is_valid_skill(skill, language):
            result.errors.append((skill, "Unknown skill"))
            continue
        try:
            dst = skill_destination(root, target, skill)
            file_exists = dst.exists()
            dst.parent.mkdir(parents=True, exist_ok=True)
            # Migrate before the skip guard. A project that already has
            # SKILL.md alongside the old bundle (an interrupted migration, or
            # an older CLI run after a newer one) would otherwise skip the
            # whole skill and keep the archive forever.
            if target == "claude":
                # Only a file at this path is the old bundle. unlink() raises
                # IsADirectoryError on a directory, which would fail the
                # install before SKILL.md is written; the Go and TypeScript
                # backends both leave a directory here alone.
                legacy_archive = legacy_claude_skill_destination(root, skill)
                if legacy_archive.is_file():
                    legacy_archive.unlink()
            # Reconcile resources before the skip guard too. SKILL.md existing
            # does not mean the directory is complete: a run interrupted
            # between writing it and copying resources would never be repaired,
            # and resources deleted upstream would survive.
            if target in ("codex", "claude"):
                copy_skill_resources(skill, language, dst.parent)
            if file_exists and not force and not patch and not refresh_managed_skills:
                continue
            # Skills are entirely Ballast-authored, so every branch replaces
            # the file wholesale. Section-merging a skill (as --patch does for
            # rules, to preserve user-authored sections) keeps stale text for
            # headings that still exist upstream and re-appends sections that
            # upstream deleted.
            if target == "cursor":
                dst.write_text(
                    build_cursor_skill_format(skill, language), encoding="utf-8"
                )
            elif target in ("codex", "claude"):
                # Both targets discover skills as <name>/SKILL.md directories.
                dst.write_text(
                    build_skill_directory_markdown(skill, language), encoding="utf-8"
                )
            else:
                dst.write_text(build_skill_markdown(skill, language), encoding="utf-8")
            result.installed_skills.append(skill)
            processed_skills.append(skill)
        except Exception as err:
            result.errors.append((skill, str(err)))

    if target == "claude" and not disable_support_files:
        claude_md = root / "CLAUDE.md"
        should_patch_claude_md = (
            (claude_md.exists() and not force) or patch or patch_claude_md
        )
        if str(claude_md) in skipped_support_files:
            result.declined_support_files.append(str(claude_md))
        else:
            try:
                content = build_claude_md(
                    support_agents,
                    support_skills,
                    language,
                    tools=rule_tools,
                    publishing_profiles=rule_publishing_profiles,
                    deployment_model=rule_deployment_model,
                )
                next_content = (
                    patch_codex_agents_md(
                        claude_md.read_text(encoding="utf-8"),
                        content,
                        replace_unmanaged_sections=patch or patch_claude_md,
                    )
                    if claude_md.exists() and not force and should_patch_claude_md
                    else content
                )
                claude_md.write_text(next_content, encoding="utf-8")
                result.installed_support_files.append(str(claude_md))
            except Exception as err:
                result.errors.append(("claude", str(err)))

    if target == "gemini" and not disable_support_files:
        gemini_md = root / "GEMINI.md"
        should_patch_gemini_md = (
            (gemini_md.exists() and not force) or patch or patch_gemini_md
        )
        if str(gemini_md) in skipped_support_files:
            result.declined_support_files.append(str(gemini_md))
        else:
            try:
                content = build_gemini_md(
                    support_agents,
                    support_skills,
                    language,
                    tools=rule_tools,
                    publishing_profiles=rule_publishing_profiles,
                    deployment_model=rule_deployment_model,
                )
                next_content = (
                    patch_codex_agents_md(
                        gemini_md.read_text(encoding="utf-8"),
                        content,
                        replace_unmanaged_sections=patch or patch_gemini_md,
                    )
                    if gemini_md.exists() and not force and should_patch_gemini_md
                    else content
                )
                gemini_md.write_text(next_content, encoding="utf-8")
                result.installed_support_files.append(str(gemini_md))
            except Exception as err:
                result.errors.append(("gemini", str(err)))

    if target == "codex" and not disable_support_files:
        agents_md = root / "AGENTS.md"
        if str(agents_md) in skipped_support_files:
            result.declined_support_files.append(str(agents_md))
        else:
            try:
                content = build_codex_agents_md(
                    support_agents,
                    support_skills,
                    language,
                    tools=rule_tools,
                    publishing_profiles=rule_publishing_profiles,
                    deployment_model=rule_deployment_model,
                )
                next_content = (
                    patch_codex_agents_md(
                        agents_md.read_text(encoding="utf-8"),
                        content,
                        replace_unmanaged_sections=patch,
                    )
                    if agents_md.exists() and not force
                    else content
                )
                agents_md.write_text(next_content, encoding="utf-8")
                result.installed_support_files.append(str(agents_md))
            except Exception as err:
                result.errors.append(("codex", str(err)))

    return result


def install_for_targets(
    root: Path,
    targets: list[str],
    agents: list[str],
    skills: list[str],
    language: str,
    force: bool,
    patch: bool,
    persist: bool,
    patch_claude_md: bool = False,
    patch_gemini_md: bool = False,
    deployment_model: str | None = None,
    task_system: str | None = None,
    code_reviewer: str | None = None,
    refresh_task_rules: bool = False,
) -> list[tuple[str, InstallResult]]:
    results: list[tuple[str, InstallResult]] = []
    agents = with_implicit_agents(agents)
    if persist:
        save_config(
            root,
            language,
            targets,
            agents,
            skills,
            deployment_model,
            task_system,
            code_reviewer,
        )

    for target in targets:
        results.append(
            (
                target,
                install(
                    root,
                    target,
                    agents,
                    skills,
                    language,
                    force,
                    patch,
                    False,
                    patch_claude_md,
                    patch_gemini_md,
                    deployment_model=deployment_model,
                    task_system=task_system,
                    code_reviewer=code_reviewer,
                    refresh_task_rules=refresh_task_rules,
                ),
            )
        )
    return results


def print_install_result(
    root: Path, target: str, result: InstallResult, language: str
) -> None:
    if result.errors:
        for agent, error in result.errors:
            print(f"Error installing {agent}: {error}")
        return

    if result.installed_rules:
        print(f"Installed for {target}: {', '.join(result.installed)}")
        for agent, suffix, path in result.installed_rules:
            # Language backends run in sequence and prune rules they do not own,
            # so a later pass can remove what an earlier one wrote. Report the
            # file only if it survived the run: a line naming a path that is not
            # there reads exactly like the destructive case where the files were
            # wrongly deleted.
            if not path.exists():
                continue
            print(f"  {rule_basename(agent, language, suffix)} -> {path}")
    if result.installed_skills:
        print(f"Installed skills for {target}: {', '.join(result.installed_skills)}")
        for skill in result.installed_skills:
            print(f"  {skill} -> {skill_destination(root, target, skill)}")
    if result.installed_support_files:
        for file in result.installed_support_files:
            label = "AGENTS.md"
            if file.endswith("CLAUDE.md"):
                label = "CLAUDE.md"
            elif file.endswith("GEMINI.md"):
                label = "GEMINI.md"
            print(f"  {label} -> {file}")
    if result.skipped:
        print(
            "Skipped (already present; use --force to overwrite): "
            + ", ".join(result.skipped)
        )
    if result.declined_support_files:
        print(
            "Skipped support files (overwrite declined): "
            + ", ".join(result.declined_support_files)
        )


def run_install(args: argparse.Namespace) -> int:
    if getattr(args, "repository_facts_file", None):
        os.environ["BALLAST_REPOSITORY_FACTS_FILE"] = args.repository_facts_file
    language = (args.language or "python").strip().lower()
    if language not in LANGUAGES:
        print(f"Invalid --language. Use: {', '.join(LANGUAGES)}")
        return 1

    root = resolve_project_root(Path.cwd())
    try:
        resolved = resolve_target_and_agents(args, root, language)
    except ValueError as err:
        print(err)
        return 1
    if not resolved:
        print(
            "In CI/non-interactive mode (--yes or CI env), --target and at least one of --agent/--all or --skill/--all-skills are required when config is missing."
        )
        print(
            "Example: ballast-python install --yes --target cursor --agent linting --skill owasp-security-scan"
        )
        return 1

    if len(resolved) == 3:
        targets, agents, skills = resolved
        deployment_model = None
        task_system = None
    elif len(resolved) == 4:
        targets, agents, skills, deployment_model = resolved
        task_system = None
    else:
        targets, agents, skills, deployment_model, task_system = resolved
    if any(target not in TARGETS for target in targets):
        print(f"Invalid --target. Use: {', '.join(TARGETS)}")
        return 1

    support_decisions: dict[str, str | None] = {}
    for target in targets:
        skipped_support_file, support_error = confirm_support_file_overwrite(
            root, target, bool(args.force), bool(args.yes)
        )
        if support_error:
            print(support_error)
            return 1
        support_decisions[target] = skipped_support_file

    per_target_results: list[tuple[str, InstallResult]] = []
    prior_config = load_config(root, language)
    prior_task_system = (
        normalize_task_system(prior_config.get("taskSystem")) if prior_config else ""
    )
    # Already validated in resolve_target_and_agents, which raises on a bad
    # value before this point.
    resolved_code_reviewer = (
        normalize_code_reviewer(getattr(args, "code_reviewer", "")) or None
    )
    if PR_REVIEW_CYCLE_SKILL_ID in (skills or []):
        resolved_code_reviewer = resolve_code_reviewer_for_skill(
            resolved_code_reviewer
            or (prior_config.get("codeReviewer") if prior_config else None),
            is_ci_mode()
            or bool(getattr(args, "yes", False))
            or not is_stdin_interactive(),
        )

    refresh_task_rules = (
        "tasks" in with_implicit_agents(agents)
        and task_system is not None
        and normalize_task_system(task_system)
        != (prior_task_system or DEFAULT_TASK_SYSTEM)
    )

    save_config(
        root,
        language,
        targets,
        with_implicit_agents(agents),
        skills,
        deployment_model,
        task_system,
        resolved_code_reviewer,
    )
    for target in targets:
        skipped_support_file = support_decisions.get(target)
        if skipped_support_file:
            print(
                f"Skipped support file: {Path(skipped_support_file).name} ({skipped_support_file})"
            )
        per_target_results.append(
            (
                target,
                install(
                    root,
                    target,
                    agents,
                    skills,
                    language,
                    bool(args.force),
                    bool(args.patch),
                    False,
                    False,
                    False,
                    {skipped_support_file} if skipped_support_file else None,
                    deployment_model=deployment_model,
                    task_system=task_system,
                    code_reviewer=resolved_code_reviewer,
                    refresh_task_rules=refresh_task_rules,
                ),
            )
        )

    combined = InstallResult()
    for target, result in per_target_results:
        print_install_result(root, target, result, language)
        combined.installed.extend(result.installed)
        combined.installed_rules.extend(result.installed_rules)
        combined.installed_skills.extend(result.installed_skills)
        combined.installed_support_files.extend(result.installed_support_files)
        combined.skipped.extend(result.skipped)
        combined.skipped_support_files.extend(result.skipped_support_files)
        combined.declined_support_files.extend(result.declined_support_files)
        combined.errors.extend(result.errors)

    if combined.errors:
        return 1
    if (
        not combined.installed
        and not combined.installed_skills
        and not combined.skipped
        and not combined.errors
    ):
        print("Nothing to install.")

    return 0


def parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(
        prog="ballast-python",
        description="Install Ballast rules for Python projects",
        epilog=(
            "Examples:\n"
            "  ballast-python install --target cursor --agent linting\n"
            "  ballast-python install --target cursor,claude --agent linting --yes\n"
            "  ballast-python install --target cursor --target codex --all --yes"
        ),
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    p.add_argument("--version", action="version", version=cli_version())
    sub = p.add_subparsers(dest="command")
    install_cmd = sub.add_parser("install", help="Install rule files")
    install_cmd.add_argument(
        "--target",
        "-t",
        action="append",
        help="One or more targets (comma-separated or repeated): cursor, claude, opencode, codex, gemini",
    )
    install_cmd.add_argument("--language", "-l", default="python")
    install_cmd.add_argument("--agent", "-a")
    install_cmd.add_argument("--skill", "-s")
    install_cmd.add_argument("--all", action="store_true")
    install_cmd.add_argument("--all-skills", action="store_true")
    install_cmd.add_argument(
        "--deployment-model",
        choices=DEPLOYMENT_MODELS,
        help="App/service deployment model for publishing; use none for CLI/library/SDK-only projects",
    )
    install_cmd.add_argument(
        "--code-reviewer",
        help=(
            "Code review agent for the PR review cycle: "
            f"{', '.join(CODE_REVIEWERS)}, or skill:<skill-name>"
        ),
    )
    install_cmd.add_argument(
        "--task-system",
        choices=TASK_SYSTEMS,
        help=f"Task system for the tasks agent; default: {DEFAULT_TASK_SYSTEM}",
    )
    install_cmd.add_argument(
        "--force",
        "-f",
        action="store_true",
        help="Overwrite existing rule and skill files; prompt before replacing support files",
    )
    install_cmd.add_argument(
        "--patch",
        "-p",
        action="store_true",
        help="Merge upstream rule and skill updates into existing files",
    )
    install_cmd.add_argument("--yes", "-y", action="store_true")
    install_cmd.add_argument(
        "--repository-facts-file",
        help="Optional path to wrapper-generated repository facts JSON",
    )
    sub.add_parser(
        "doctor", help="Check local Ballast CLI versions and .rulesrc.json metadata"
    )
    return p


def main(argv: list[str] | None = None) -> int:
    p = parser()
    args = p.parse_args(argv)
    command = args.command or "install"
    if command == "doctor":
        return run_doctor()
    if command != "install":
        print(f"Unknown command: {command}")
        return 1
    return run_install(args)


RULE_MARKER_RE = re.compile(
    r'<!--\s*ballast:rule\s+id="([^"]+)"\s+version="([^"]+)"\s+checksum="([a-fA-F0-9]{64})"\s*-->\r?\n?'
)

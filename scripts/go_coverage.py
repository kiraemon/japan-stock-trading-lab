"""Measure statement and gobco branch coverage for maintained Go sources."""

import argparse
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory


ROOT = Path(__file__).resolve().parents[1]
GOBCO_VERSION = "1.3.4"
STATEMENT_FLOOR = 100
BRANCH_FLOOR = 90
BRANCH_SUMMARY = re.compile(r"^Branch coverage: (\d+)/(\d+)$", re.MULTILINE)

# These argument-only checks exercise the compiled command's exit status.
# The failure input always stops during argument parsing, before data or API work.
CLI_ENTRYPOINTS = {
    "jquants-capture": ("-coverage-unknown-option", "flag provided but not defined"),
    "kabu-dashboard": ("-coverage-unknown-option", "起動引数を確認してください"),
    "kabu-inspect": ("-coverage-unknown-option", "flag provided but not defined"),
    "kabu-readonly": ("-coverage-unknown-option", "flag provided but not defined"),
    "kabu-research": ("coverage-unknown-command", "を指定してください"),
}

# These files only reproduce fixed historical studies with archived inputs.
# List exact files so new code enters the measurement by default.
ARCHIVED_RESEARCH = {
    "cmd/kabu-loss-analysis": {"main.go", "math.go", "model.go"},
    "cmd/kabu-research": {
        "round2_periods.go",
        "round2_study.go",
        "round3_final.go",
        "round3_inputs.go",
        "round3_study.go",
        "round4_study.go",
        "s01_inputs.go",
        "study.go",
        "study_final.go",
    },
}


def run(command, cwd, *, env=None):
    result = subprocess.run(command, cwd=cwd, env=env, capture_output=True, encoding="utf-8", errors="replace")
    if result.returncode:
        raise RuntimeError(f"{' '.join(map(str, command))} failed:\n{result.stdout}{result.stderr}")
    return result.stdout


def go_packages():
    # go list emits one JSON object per package, separated by whitespace.
    output = run(("go", "list", "-json", "./..."), ROOT)
    decoder = json.JSONDecoder()
    packages = []
    while output := output.lstrip():
        package, end = decoder.raw_decode(output)
        packages.append(package)
        output = output[end:]
    return packages


def package_path(package):
    return Path(package["Dir"]).relative_to(ROOT).as_posix()


def source_files(package):
    return set(package.get("GoFiles", ())) | set(package.get("CgoFiles", ()))


def statement_exclusions(packages):
    by_path = {package_path(package): package for package in packages}
    excluded = set()
    for path, files in ARCHIVED_RESEARCH.items():
        package = by_path.get(path)
        missing = files - source_files(package or {})
        if missing:
            raise ValueError(f"Coverage exclusions absent from {path}: {', '.join(sorted(missing))}")
        excluded.update(f"{package['ImportPath']}/{filename}" for filename in files)
    return excluded


def copy_for_gobco(destination, packages):
    # gobco type-checks all .go files in the directory, even incompatible OS variants.
    ignored = {
        (Path(package["Dir"]).relative_to(ROOT) / name).as_posix()
        for package in packages
        for name in package.get("IgnoredGoFiles", [])
    }
    # Keep test fixtures and current edits, while leaving ignored data and Git metadata out.
    files = run(("git", "-c", "core.quotepath=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard"), ROOT)
    for name in dict.fromkeys(files.split("\0")):
        if not name or name in ignored:
            continue
        source = ROOT / name
        if source.is_symlink() or not source.resolve().is_relative_to(ROOT):
            raise RuntimeError(f"Unsupported coverage input path: {name}")
        if source.is_file():
            target = destination / name
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(source, target)


def statement_blocks(profile):
    lines = profile.read_text(encoding="utf-8").splitlines()
    if not lines or lines[0] != "mode: atomic":
        raise ValueError("Expected an atomic Go coverage profile.")
    blocks = {}
    for line in lines[1:]:
        span, weight, count = line.rsplit(maxsplit=2)
        weight, count = int(weight), int(count)
        prior_weight, hit = blocks.get(span, (weight, False))
        if weight != prior_weight or weight < 0 or count < 0:
            raise ValueError(f"Invalid Go coverage block: {span}")
        blocks[span] = weight, hit or count > 0
    return blocks


def statement_coverage(profile, excluded, command_profile=None):
    blocks = statement_blocks(profile)
    if command_profile is not None:
        command_blocks = statement_blocks(command_profile)
        if not any(weight and hit for weight, hit in command_blocks.values()):
            raise ValueError("Command profile has no executed statements.")
        for span, (weight, hit) in command_blocks.items():
            if span not in blocks or blocks[span][0] != weight:
                raise ValueError(f"Command coverage does not match the Go test profile: {span}")
            if hit:
                blocks[span] = weight, True
    blocks = {span: result for span, result in blocks.items() if span.rsplit(":", 1)[0] not in excluded}
    return sum(weight for weight, hit in blocks.values() if hit), sum(weight for weight, _ in blocks.values())


def scoped_branches(profile, eligible, excluded, expected):
    rows = json.loads(profile.read_text(encoding="utf-8"))
    if not isinstance(rows, list):
        raise ValueError(f"Expected gobco statistics array: {profile.name}")
    all_covered = included_covered = included_total = 0
    for row in rows:
        if not isinstance(row, dict) or not isinstance(row.get("Start"), str):
            raise ValueError("Missing gobco source position.")
        path, *position = row["Start"].rsplit(":", 2)
        name = Path(path).name
        if len(position) != 2 or any(not value.isdecimal() for value in position) or name not in eligible:
            raise ValueError(f"Unexpected gobco source position: {row['Start']}")
        counts = (row.get("TrueCount"), row.get("FalseCount"))
        if any(type(count) is not int or count < 0 for count in counts):
            raise ValueError(f"Invalid gobco counters for {name}.")
        hits = sum(count > 0 for count in counts)
        all_covered += hits
        if name not in excluded:
            included_covered += hits
            included_total += 2
    if (all_covered, len(rows) * 2) != expected:
        raise ValueError("gobco statistics do not match the package summary.")
    return included_covered, included_total


def branch_coverage(package, gobco, module, profiles):
    relative = package_path(package)
    profile = profiles / relative / "branches.json"
    profile.parent.mkdir(parents=True, exist_ok=True)
    output = run((gobco, "-branch", "-stats", profile, f"./{relative}"), module)
    matches = BRANCH_SUMMARY.findall(output)
    if len(matches) != 1 or not profile.is_file():
        raise RuntimeError(f"Expected statistics and one branch summary for {relative}:\n{output}")
    covered, total = map(int, matches[0])
    if covered > total:
        raise ValueError(f"Invalid branch count for {relative}: {covered}/{total}")
    if excluded := ARCHIVED_RESEARCH.get(relative):
        covered, total = scoped_branches(profile, source_files(package), excluded, (covered, total))
    return relative, covered, total


def print_result(metric, label, covered, total, floor):
    if total <= 0 or covered > total:
        raise ValueError(f"No valid coverage total for {label}.")
    passed = covered * 100 >= total * floor
    status = "PASS" if passed else "BELOW TARGET"
    print(f"{label}: {covered}/{total} ({100 * covered / total:.2f}%), target {floor}% [{status}]", flush=True)
    if output := os.environ.get("GITHUB_OUTPUT"):
        with Path(output).open("a", encoding="utf-8") as stream:
            stream.write(f"{metric}={covered}/{total}/{floor}\n")
    return passed


def run_covered_command(executable, argument, cwd, env, code, marker):
    counters = Path(env["GOCOVERDIR"])
    existing = set(counters.glob("covcounters.*"))
    try:
        result = subprocess.run(
            (executable, argument), cwd=cwd, env=env, input="",
            capture_output=True, encoding="utf-8", errors="replace", timeout=15,
        )
    except subprocess.TimeoutExpired as error:
        raise RuntimeError(f"{executable.stem} {argument} did not finish the CLI check.") from error
    output = result.stdout if code == 0 else result.stderr
    if result.returncode != code or marker not in output:
        raise RuntimeError(f"{executable.stem} {argument} did not return the expected message and exit code {code}.")
    if not set(counters.glob("covcounters.*")) - existing:
        raise RuntimeError(f"No Go coverage counters for {executable.stem} {argument}.")


def verify_paper_demo_record(directory, revision):
    reports = directory / "data" / "research"
    artifacts = []
    for prefix in ("synthetic-ledger-events", "paper-simulation", "research-run"):
        matches = sorted(reports.glob(f"{prefix}-*.json"))
        if len(matches) != 1:
            raise RuntimeError(f"Expected one compiled paper-demo {prefix} artifact.")
        artifacts.append(matches[0])
    source, report, record = artifacts
    manifest = json.loads(record.read_text(encoding="utf-8"))
    expected = {
        "command": "paper-demo",
        "code_revision": revision,
        "input_file": source.name,
        "input_sha256": sha256(source.read_bytes()).hexdigest(),
        "report_file": report.name,
        "report_sha256": sha256(report.read_bytes()).hexdigest(),
    }
    if (not isinstance(manifest, dict)
            or any(manifest.get(key) != value for key, value in expected.items())
            or manifest.get("working_tree_at_build") not in ("true", "false")):
        raise RuntimeError("Compiled paper-demo record does not match the build revision and artifact hashes.")


def measure_command_entrypoints(work):
    binaries, counters, command_cwd = (work / part for part in ("commands", "command-counters", "command-working"))
    for directory in (binaries, counters, command_cwd):
        directory.mkdir()
    packages = tuple(f"./cmd/{command}" for command in CLI_ENTRYPOINTS)
    # Go can discover the enclosing repository when a linked worktree lives
    # inside another checkout. Bind its Git subprocesses to this checkout.
    git_dir = run(("git", "rev-parse", "--absolute-git-dir"), ROOT).strip()
    build_env = {**os.environ, "GIT_DIR": git_dir, "GIT_WORK_TREE": str(ROOT)}
    run(("go", "build", "-buildvcs=true", "-cover", "-covermode=atomic", "-coverpkg=./...",
         "-o", f"{binaries}{os.sep}", *packages), ROOT, env=build_env)
    env = {**os.environ, "GOCOVERDIR": str(counters)}
    suffix = ".exe" if os.name == "nt" else ""
    for command, (bad_argument, error_text) in CLI_ENTRYPOINTS.items():
        executable = binaries / (command + suffix)
        for argument, code, marker in (("-h", 0, command), (bad_argument, 1, error_text)):
            run_covered_command(executable, argument, command_cwd, env, code, marker)
    if any(command_cwd.iterdir()):
        raise RuntimeError("CLI argument checks unexpectedly wrote files.")
    paper_cwd = work / "paper-demo-working"
    paper_cwd.mkdir()
    run_covered_command(binaries / ("kabu-research" + suffix), "paper-demo", paper_cwd, env, 0, "合成台帳:")
    verify_paper_demo_record(paper_cwd, run(("git", "rev-parse", "HEAD"), ROOT).strip())
    profile = work / "command-statements.out"
    run(("go", "tool", "covdata", "textfmt", f"-i={counters}", f"-o={profile}"), ROOT)
    return profile


def measure_statements(work, excluded):
    profile = work / "statements.out"
    print("Measuring Go statements", flush=True)
    run(("go", "test", "-count=1", "-coverpkg=./...", "-covermode=atomic", f"-coverprofile={profile}", "./..."), ROOT)
    count_from_tests, _ = statement_coverage(profile, excluded)
    command_profile = measure_command_entrypoints(work)
    covered, total = statement_coverage(profile, excluded, command_profile)
    print(f"CLI checks: {len(CLI_ENTRYPOINTS)} commands checked for arguments plus synthetic paper-demo, "
          f"{covered - count_from_tests} additional covered statements", flush=True)
    return print_result("c0", "C0 statements", covered, total, STATEMENT_FLOOR)


def measure_branches(work, jobs, packages):
    gobco = shutil.which("gobco")
    if gobco is None or run((gobco, "-version"), ROOT).strip() != GOBCO_VERSION:
        raise RuntimeError(f"Install gobco: go install github.com/rillig/gobco@v{GOBCO_VERSION}")
    module = work / "module"
    copy_for_gobco(module, packages)
    source_packages = [
        package for package in packages
        if source_files(package) - ARCHIVED_RESEARCH.get(package_path(package), set())
    ]
    print(f"Measuring gobco branches in {len(source_packages)} Go packages", flush=True)
    with ThreadPoolExecutor(max_workers=jobs) as executor:
        results = executor.map(lambda package: branch_coverage(package, gobco, module, work / "branches"), source_packages)
        covered_total, branch_total = 0, 0
        for relative, covered, total in results:
            print(f"  {relative}: {covered}/{total}", flush=True)
            covered_total += covered
            branch_total += total
    return print_result("c1", "C1 gobco branches", covered_total, branch_total, BRANCH_FLOOR)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--metric", choices=("all", "c0", "c1"), default="all", help="Coverage metric to measure.")
    parser.add_argument("--report-only", action="store_true", help="Report unmet targets with exit 0. Measurement errors still fail.")
    parser.add_argument("--jobs", type=int, default=2, help="Concurrent gobco packages (default: 2).")
    args = parser.parse_args()
    if args.jobs < 1:
        parser.error("--jobs must be positive")

    try:
        packages = go_packages()
        excluded = statement_exclusions(packages)
        print("Coverage scope: maintained Go sources (fixed historical research excluded)", flush=True)
        outcomes = []
        with TemporaryDirectory(prefix="go-coverage-") as temporary:
            work = Path(temporary)
            if args.metric in ("all", "c0"):
                outcomes.append(measure_statements(work, excluded))
            if args.metric in ("all", "c1"):
                outcomes.append(measure_branches(work, args.jobs, packages))
    except (OSError, RuntimeError, ValueError) as error:
        print(f"Coverage measurement failed: {error}", file=sys.stderr)
        return 2
    return 0 if args.report_only or all(outcomes) else 1


if __name__ == "__main__":
    raise SystemExit(main())

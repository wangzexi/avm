"""Copy licensing materials for the Go modules linked into the release."""
import pathlib
import shutil
import subprocess
import sys

TEMPLATE = "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}"
ROOT = pathlib.Path(__file__).resolve().parents[1]
BUILDS = (
    (["go", "-C", "vm-go"], [".", "./cmd/avm"]),
    ([str(ROOT / "scripts/gateway-go.sh")], ["."]),
)
NAMES = ("LICENSE", "LICENCE", "COPYING", "NOTICE", "UNLICENSE", "COPYRIGHT", "PATENTS")

modules = set()
for command, packages in BUILDS:
    modules.update(subprocess.check_output(
        [*command, "list", "-mod=readonly", "-deps", "-f", TEMPLATE, *packages],
        cwd=ROOT, text=True,
    ).splitlines())

destination = pathlib.Path(sys.argv[1])
destination.mkdir()
index, missing = [], []
for entry in sorted(modules - {""}):
    name, version, module_dir = entry.split("\t")
    files = sorted(p for p in pathlib.Path(module_dir).iterdir()
                   if p.is_file() and p.name.upper().startswith(NAMES) and p.stat().st_size)
    if not version or not files:
        missing.append(f"{name} {version}")
        continue
    folder = destination / name / version
    folder.mkdir(parents=True)
    for path in files:
        shutil.copyfile(path, folder / path.name)
    index.append(f"{name} {version}")
if missing:
    raise SystemExit("missing license evidence for:\n" + "\n".join(missing))
(destination / "INDEX.txt").write_text("\n".join(index) + "\n")

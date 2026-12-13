"""Copy licensing materials for the Go modules linked into the release."""
import pathlib
import shutil
import subprocess
import sys

TEMPLATE = "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}"
GATEWAY_TAGS = pathlib.Path(__file__).with_name("gateway-tags").read_text().strip()
BUILDS = (("vm-go", [".", "./cmd/avm"]), ("gateway", ["-tags", GATEWAY_TAGS, "."]))
NAMES = ("LICENSE", "LICENCE", "COPYING", "NOTICE", "UNLICENSE", "COPYRIGHT", "PATENTS")

modules = set()
for directory, packages in BUILDS:
    modules.update(subprocess.check_output(
        ["go", "list", "-mod=readonly", "-deps", "-f", TEMPLATE, *packages], cwd=directory, text=True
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

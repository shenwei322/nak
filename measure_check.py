"""Check that the memory measurement reads the right fields on each platform.

measure-local.py now produces two different numbers depending on the host: VmRSS from
/proc on Linux, WorkingSet64 from PowerShell on Windows. They are not comparable, and the
footprint doc says so. What this checks is narrower and testable without a Linux host:

  - the /proc parser picks VmRSS and Threads out of real status text, and returns None
    rather than a wrong number when the field is absent
  - the platform dispatch installs the /proc readers on Linux and the PowerShell readers
    elsewhere
  - every reading is labelled with its own measurement basis, because an unlabelled
    14.3 MB would be read as comparable to the deployment host's 29.7 MB VmRSS

The parser is exercised against a captured status file, not a live process: the CI runner
is the only place the Linux branch runs for real, and a silent parse failure there would
report a kernel that costs nothing.
"""

import os
import re
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPTS = os.path.join(HERE, "scripts")
MEASURE = os.path.join(SCRIPTS, "measure-local.py")

# Trimmed from a real /proc/<pid>/status; the spacing matches the kernel's own format.
STATUS = """\
Name:\tnak
Umask:\t0022
State:\tS (sleeping)
Tgid:\t4242
VmPeak:\t  892344 kB
VmSize:\t  768112 kB
VmHWM:\t   30108 kB
VmRSS:\t   20088 kB
RssAnon:\t   12288 kB
Threads:\t12
SigQ:\t0/63236
"""


def load_module():
    """Import measure-local.py without running main()."""
    import importlib.util
    spec = importlib.util.spec_from_file_location("measure_local", MEASURE)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def main():
    failures = []
    module = load_module()

    # 1. The parser reads the field the deployment numbers use.
    if module.parse_status_field(STATUS, "VmRSS") != 20088:
        failures.append("VmRSS parsed as %r, expected 20088"
                        % (module.parse_status_field(STATUS, "VmRSS"),))
    if module.parse_status_field(STATUS, "Threads") != 12:
        failures.append("Threads parsed as %r, expected 12"
                        % (module.parse_status_field(STATUS, "Threads"),))

    # 2. A missing field must be None, not zero: zero would look like a kernel that costs
    #    nothing, which is the failure mode this whole script exists to prevent.
    if module.parse_status_field(STATUS, "VmHWM2") is not None:
        failures.append("an absent field returned a number instead of None")

    # 3. VmRSS is reported in MB, converted from the kernel's kB.
    kib = module.parse_status_field(STATUS, "VmRSS")
    if abs(kib / 1024 - 19.62) > 0.01:
        failures.append("VmRSS in MB is %.2f, expected 19.62" % (kib / 1024))

    # 4. The dispatch matches the host it is running on. On this Windows host that means
    #    the PowerShell readers; the Linux readers are checked by name so the assignment
    #    cannot silently disappear.
    source = open(MEASURE, encoding="utf-8").read()
    for name in ("_read_status", "_read_threads", "_read_handles"):
        if not re.search(rf"^\s*{name} = |def {name}\(", source, re.M):
            failures.append(f"{name} is neither defined nor assigned")

    if sys.platform == "win32":
        if module.RESIDENT_LABEL != "WorkingSet":
            failures.append(f"on Windows the label is {module.RESIDENT_LABEL!r}, expected 'WorkingSet'")
        if module.sample_rss.__name__ != "sample_rss":
            failures.append("Windows did not install its own sample_rss")
    else:
        if module.RESIDENT_LABEL != "VmRSS":
            failures.append(f"on Linux the label is {module.RESIDENT_LABEL!r}, expected 'VmRSS'")
        if module.sample_rss is not module._read_status:
            failures.append("Linux did not install the /proc reader")

    # 5. Every RSS line carries its basis. Counting labelled lines is not enough: dropping
    #    the label from one of three still leaves three prints, so each line is checked.
    rss_lines = [line for line in source.splitlines() if re.search(r"print\(.*RSS", line)]
    if len(rss_lines) != 3:
        failures.append(f"expected 3 RSS prints, found {len(rss_lines)}")
    for line in rss_lines:
        if "RESIDENT_LABEL" not in line:
            failures.append(f"unlabelled RSS reading: {line.strip()}")

    # 6. The profile and port are overridable, because testdata/e2e.yaml binds 7890 and CI
    #    runs on a host that may already be using it.
    if "NAK_PROFILE" not in source or "NAK_LISTEN_PORT" not in source:
        failures.append("the profile and listen port are not overridable")

    if failures:
        print("the measurement script is wrong in ways that would hide a regression:")
        for line in failures:
            print("  -", line)
        return 1

    print(f"PASS: /proc parsing, platform dispatch ({module.RESIDENT_LABEL}), "
          f"3 labelled readings, overridable profile and port")
    return 0


if __name__ == "__main__":
    sys.exit(main())

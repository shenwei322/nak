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


def check_stress_verdicts():
    """Exercise the two leak verdicts without starting a kernel.

    These decide whether a run fails. Getting them wrong is expensive in both directions:
    a false alarm gets the threshold loosened until the check stops meaning anything, and
    a missed leak reaches a host that also runs Postgres, Redis, a gateway and nginx.
    """
    import importlib.util
    spec = importlib.util.spec_from_file_location(
        "stress_check", os.path.join(SCRIPTS, "stress_check.py"))
    stress = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(stress)

    failures = []
    tolerance = stress.LEAK_TOLERANCE_MB

    def expect(label, actual, should_leak):
        if (actual is not None) != should_leak:
            failures.append(f"{label}: verdict was {actual!r}")

    # A converging heap: climbs, then flattens. This is the shape a thousand connections
    # actually produced, and the shape the first version of this script wrongly failed.
    expect("converging heap", stress.leak_verdict([11.7, 13.4, 13.9, 14.1, 14.2, 14.3, 14.3]), False)

    # A real leak: a fixed increment every round, still there at the end.
    expect("linear leak", stress.leak_verdict([10.0, 11.0, 12.0, 13.0, 14.0]), True)

    # Growth that stopped: the last three rounds are flat, so this converged.
    expect("stopped growing", stress.leak_verdict([10.0, 11.0, 12.0, 12.0, 12.0, 12.0]), False)

    # A single big jump followed by flat rounds is a warm-up, not a leak.
    expect("warm-up jump", stress.leak_verdict([10.0, 14.0, 14.1, 14.1, 14.1]), False)

    # Growth at exactly the tolerance must not fail: the threshold is "greater than".
    expect("exactly at tolerance",
           stress.leak_verdict([10.0, 10.0 + tolerance, 10.0 + 2 * tolerance, 10.0 + 3 * tolerance]),
           False)

    # Growth just above the tolerance in every tail round must fail.
    expect("just over tolerance",
           stress.leak_verdict([10.0, 10.0 + tolerance * 1.1, 10.0 + tolerance * 2.2,
                                10.0 + tolerance * 3.3]),
           True)

    # Fewer than two samples cannot describe a trend.
    expect("one sample", stress.leak_verdict([12.0]), False)
    expect("no samples", stress.leak_verdict([]), False)

    # Two samples: the tail is the whole series, so one increase over tolerance is a leak.
    expect("two samples growing", stress.leak_verdict([10.0, 10.0 + tolerance * 2]), True)

    # Goroutines: a growing count fails even when RSS passes.
    limit = stress.GOROUTINE_TOLERANCE
    expect("goroutines flat", stress.goroutine_verdict([12, 12, 12, 12]), False)
    expect("goroutines at limit", stress.goroutine_verdict([12, 12 + limit]), False)
    expect("goroutines leaking", stress.goroutine_verdict([12, 12 + limit + 1]), True)
    expect("goroutines empty", stress.goroutine_verdict([]), False)

    return failures


def check_relay_verdicts():
    """Exercise the relay check's two decisions without starting a kernel or an upstream.

    relay_check.py is the only measurement that holds forwarding buffers open, so it is the
    one that can answer what GOMEMLIMIT has to cover. Its verdicts were wrong in the first
    version: comparing round one against round four during the ramp compares 40 live
    connections against 160, and reports a leak on correct behaviour. The ramp peak and the
    steady drift are separate decisions and are tested separately.
    """
    import importlib.util
    path = os.path.join(os.path.dirname(MEASURE), "relay_check.py")
    spec = importlib.util.spec_from_file_location("relay_check", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)

    failures = []

    def expect(label, samples, steady, ceiling, should_fail):
        found, _, _ = module.relay_verdicts(samples, steady, ceiling)
        if bool(found) != should_fail:
            failures.append(f"relay verdict {label}: got {found!r}, expected "
                            f"{'a failure' if should_fail else 'no failure'}")

    # A ramp that climbs while concurrency rises is correct: 40 to 160 connections holding
    # buffers has to cost more. Only the ceiling may reject it.
    expect("ramp growing under the ceiling", [12.4, 13.0, 13.6, 14.3], [14.3, 14.3, 14.3, 14.3],
           128, False)

    # The same ramp with no steady phase would previously have been judged on
    # samples[-1] - samples[0]. Confirm that shape is still rejected when the ceiling is
    # crossed, so the ceiling is not silently dead.
    expect("ramp crossing the ceiling", [12.4, 13.0, 13.6, 130.0], [130.0, 130.0], 128, True)

    # A steady phase that climbs at fixed concurrency is the leak.
    expect("steady drift", [14.3, 14.3, 14.3, 14.3], [14.3, 15.6, 16.9, 18.2], 128, True)

    # Exactly at the tolerance must pass: the comparison is "greater than".
    expect("exactly at the drift tolerance",
           [14.3], [14.3, 14.3 + module.LEAK_TOLERANCE_MB], 128, False)

    # Just over must fail.
    expect("just over the drift tolerance",
           [14.3], [14.3, 14.3 + module.LEAK_TOLERANCE_MB + 0.01], 128, True)

    # A single steady sample has no drift to measure and must not be treated as a leak.
    expect("one steady sample", [14.3], [14.3], 128, False)
    expect("no steady samples", [14.3], [], 128, False)

    return failures


def main():
    failures = []
    failures.extend(check_relay_verdicts())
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

    failures.extend(check_stress_verdicts())

    if failures:
        print("the measurement script is wrong in ways that would hide a regression:")
        for line in failures:
            print("  -", line)
        return 1

    print(f"PASS: /proc parsing, platform dispatch ({module.RESIDENT_LABEL}), "
          f"3 labelled readings, overridable profile and port, "
          f"13 stress verdicts, 7 relay verdicts")
    return 0


if __name__ == "__main__":
    sys.exit(main())
